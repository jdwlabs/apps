package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const limiterAddress = "someone@jdw.com"

type fakeClock struct{ elapsed atomic.Int64 }

func (c *fakeClock) now() time.Time {
	return time.Unix(1_800_000_000, 0).Add(time.Duration(c.elapsed.Load()))
}

func (c *fakeClock) pass(d time.Duration) { c.elapsed.Add(int64(d)) }

func enforcing(clock *fakeClock) *passwordLimiter {
	return newPasswordLimiter(limitEnforce, clock.now, 1, 1_000_000)
}

func admitted(t *testing.T, check *passwordCheck, wait int) *passwordCheck {
	t.Helper()
	if wait != 0 {
		t.Fatalf("refused for %d seconds, want admitted", wait)
	}
	return check
}

func failSignIn(t *testing.T, l *passwordLimiter, address string, times int) {
	t.Helper()
	for range times {
		check, wait := l.signIn(address)
		admitted(t, check, wait).wrong()
	}
}

func succeedSignIn(t *testing.T, l *passwordLimiter, address string) {
	t.Helper()
	check, wait := l.signIn(address)
	admitted(t, check, wait).right()
}

func signInWait(l *passwordLimiter, address string) int {
	check, wait := l.signIn(address)
	if check != nil {
		check.release()
	}
	return wait
}

func TestTheWaitGrowsFromThirtySecondsToFiveMinutes(t *testing.T) {
	clock := &fakeClock{}
	l := enforcing(clock)
	failSignIn(t, l, limiterAddress, freeFailures)
	for _, want := range []int{30, 60, 120, 240, 300, 300} {
		if got := signInWait(l, limiterAddress); got != want {
			t.Fatalf("wait = %d, want %d", got, want)
		}
		clock.pass(time.Duration(want)*time.Second - time.Millisecond)
		// Being refused does not push the wait back.
		if got := signInWait(l, limiterAddress); got != 1 {
			t.Fatalf("wait = %d just before the end, want 1", got)
		}
		clock.pass(time.Millisecond)
		failSignIn(t, l, limiterAddress, 1)
	}
}

func TestTheRightPasswordWaitsTooAndThenClearsTheCount(t *testing.T) {
	clock := &fakeClock{}
	l := enforcing(clock)
	failSignIn(t, l, limiterAddress, 5)
	if signInWait(l, limiterAddress) == 0 {
		t.Fatal("the sixth try was admitted")
	}
	clock.pass(firstWait)
	succeedSignIn(t, l, limiterAddress)
	if got := l.tracked(); got != 0 {
		t.Fatalf("tracked = %d after success, want 0", got)
	}
	failSignIn(t, l, limiterAddress, 5)
}

func TestFailuresAreForgottenAfterThirtyQuietMinutes(t *testing.T) {
	clock := &fakeClock{}
	l := enforcing(clock)
	failSignIn(t, l, limiterAddress, 5)
	clock.pass(forgetAfter)
	failSignIn(t, l, limiterAddress, 5)
	if got := signInWait(l, limiterAddress); got != 30 {
		t.Fatalf("wait = %d, want 30", got)
	}
}

func TestAnotherLetterCaseCannotClearTheCountAndTheSurfacesAreSeparate(t *testing.T) {
	l := enforcing(&fakeClock{})
	failSignIn(t, l, limiterAddress, 4)
	// Accounts differ by letter case, so this may be someone else's to sign in to.
	succeedSignIn(t, l, "SomeOne@JDW.com")
	failSignIn(t, l, limiterAddress, 1)
	if signInWait(l, limiterAddress) == 0 {
		t.Error("another letter case cleared the count")
	}
	check, wait := l.currentPassword(1)
	admitted(t, check, wait).right()
	for range 5 {
		check, wait := l.currentPassword(2)
		admitted(t, check, wait).wrong()
	}
	if _, wait := l.currentPassword(2); wait == 0 {
		t.Error("the current-password check was not limited")
	}
	succeedSignIn(t, l, "another@jdw.com")
}

func TestACheckThatNeverFinishedCountsNothing(t *testing.T) {
	l := enforcing(&fakeClock{})
	for range 50 {
		check, wait := l.signIn(limiterAddress)
		admitted(t, check, wait).release()
	}
	if got := l.tracked(); got != 0 {
		t.Fatalf("tracked = %d, want 0", got)
	}
}

func TestParallelGuessesCannotPassTheThreshold(t *testing.T) {
	for _, alreadyFailed := range []int{0, 3, 5} {
		t.Run(fmt.Sprint(alreadyFailed), func(t *testing.T) {
			clock := &fakeClock{}
			l := enforcing(clock)
			failSignIn(t, l, limiterAddress, alreadyFailed)
			clock.pass(firstWait)
			var count atomic.Int64
			var decided, done sync.WaitGroup
			held := make(chan struct{})
			for range 50 {
				decided.Add(1)
				done.Go(func() {
					check, wait := l.signIn(limiterAddress)
					if wait > 0 {
						decided.Done()
						return
					}
					count.Add(1)
					decided.Done()
					<-held
					check.wrong()
				})
			}
			decided.Wait()
			close(held)
			done.Wait()
			if got, want := count.Load(), int64(max(5-alreadyFailed, 1)); got != want {
				t.Fatalf("admitted %d, want %d", got, want)
			}
		})
	}
}

func TestTheReplicaChecksOnlySoManyPasswords(t *testing.T) {
	clock := &fakeClock{}
	l := newPasswordLimiter(limitEnforce, clock.now, 1, 3)
	for i := range 3 {
		failSignIn(t, l, fmt.Sprintf("a%d@jdw.com", i), 1)
	}
	if got := signInWait(l, limiterAddress); got != 1 {
		t.Errorf("sign-in wait = %d, want 1", got)
	}
	if _, wait := l.currentPassword(1); wait != 1 {
		t.Errorf("current-password wait = %d, want 1", wait)
	}
	clock.pass(time.Second)
	succeedSignIn(t, l, limiterAddress)
}

func TestFillingTheTableDoesNotFreeAGuardedAccount(t *testing.T) {
	clock := &fakeClock{}
	l := enforcing(clock)
	failSignIn(t, l, limiterAddress, 5)
	// One short of guarded, and older than everything that follows.
	failSignIn(t, l, "nearly@jdw.com", 4)
	clock.pass(time.Second)
	for i := range maxTrackedAccounts + 500 {
		failSignIn(t, l, fmt.Sprintf("filler%d@jdw.com", i), 1)
	}
	if got := l.tracked(); got != maxTrackedAccounts {
		t.Errorf("tracked = %d, want %d", got, maxTrackedAccounts)
	}
	if got := signInWait(l, limiterAddress); got != 29 {
		t.Errorf("wait = %d, want 29", got)
	}
	failSignIn(t, l, "nearly@jdw.com", 1)
	if signInWait(l, "nearly@jdw.com") == 0 {
		t.Error("the nearly guarded account lost its count")
	}
}

func TestOnlyTheExactWordsTurnTheLimitOnOrOff(t *testing.T) {
	for value, want := range map[string]limitMode{
		"off": limitOff, "enforce": limitEnforce, "report": limitReport,
		"": limitReport, "ENFORCE": limitReport, "enforced": limitReport,
	} {
		if got := parseLimitMode(value); got != want {
			t.Errorf("parseLimitMode(%q) = %v, want %v", value, got, want)
		}
	}
}

// limitedServer holds one account, selfUserID with fixturePassword.
func limitedServer(t *testing.T, mode limitMode, store Store) (http.Handler, *fakeClock) {
	t.Helper()
	clock := &fakeClock{}
	server, err := NewServer(ServerConfig{
		Store:       store,
		Verifier:    parityVerifier(t),
		Minter:      parityMinter(t),
		CORS:        springShapedCORS(),
		SignInLimit: mode,
		Clock:       clock.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	return server.Handler(), clock
}

type oneAccountStore struct {
	updateStore
	lookups *atomic.Int64
}

func (s oneAccountStore) CredentialByEmailAddress(_ context.Context, address string) (Credential, error) {
	s.lookups.Add(1)
	if address != limiterAddress {
		return Credential{}, ErrUserNotFound
	}
	return Credential{UserID: selfUserID, EmailAddress: address, PasswordHash: fixturePasswordHash}, nil
}

func newOneAccountStore() oneAccountStore {
	return oneAccountStore{
		updateStore: updateStore{hashes: map[int64]string{selfUserID: fixturePasswordHash}, writes: new(int)},
		lookups:     new(atomic.Int64),
	}
}

func signInOver(server http.Handler, address, password, forwardedFor string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/auth/authenticate",
		strings.NewReader(fmt.Sprintf(`{"emailAddress":%q,"password":%q}`, address, password)))
	request.Header.Set("Content-Type", "application/json")
	if forwardedFor != "" {
		request.Header.Set("X-Forwarded-For", forwardedFor)
	}
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	return response
}

func TestTheSixthWrongPasswordIsRefusedUncheckedAlikeForKnownAndUnknownAddresses(t *testing.T) {
	store := newOneAccountStore()
	server, clock := limitedServer(t, limitEnforce, store)

	var answers []string
	for _, address := range []string{limiterAddress, "nobody@jdw.com"} {
		for i := range 5 {
			if got := signInOver(server, address, wrongPassword, fmt.Sprintf("203.0.113.%d", i)).Code; got != 401 {
				t.Fatalf("status = %d, want 401", got)
			}
		}
		// A claimed client address does not open a new count.
		refused := signInOver(server, address, fixturePassword, "198.51.100.7")
		answers = append(answers, fmt.Sprint(refused.Code, refused.Header(), refused.Body.String()))
		if refused.Code != 429 || refused.Body.String() != `{"retryAfterSeconds":30}` ||
			refused.Header().Get("Retry-After") != "30" ||
			refused.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("answer = %d %v %q", refused.Code, refused.Header(), refused.Body.String())
		}
	}
	if answers[0] != answers[1] {
		t.Errorf("known and unknown addresses answer differently:\n%s\n%s", answers[0], answers[1])
	}
	if got := store.lookups.Load(); got != 10 {
		t.Errorf("lookups = %d, want 10: a refused request checks nothing", got)
	}

	clock.pass(firstWait)
	if got := signInOver(server, limiterAddress, fixturePassword, "").Code; got != 200 {
		t.Errorf("status after the wait = %d, want 200", got)
	}
}

func TestFiftyParallelWrongPasswordsCheckNoMoreThanFive(t *testing.T) {
	store := newOneAccountStore()
	server, _ := limitedServer(t, limitEnforce, store)
	var done sync.WaitGroup
	for range 50 {
		done.Go(func() {
			if got := signInOver(server, limiterAddress, wrongPassword, "").Code; got != 401 && got != 429 {
				t.Errorf("status = %d", got)
			}
		})
	}
	done.Wait()
	if got := store.lookups.Load(); got > 5 {
		t.Errorf("checked %d passwords, want at most 5", got)
	}
}

func TestReportingAndOffAnswerAsThoughThereWereNoLimit(t *testing.T) {
	for _, mode := range []limitMode{limitReport, limitOff} {
		t.Run(mode.String(), func(t *testing.T) {
			server, _ := limitedServer(t, mode, newOneAccountStore())
			// Past both the per-account threshold and the replica's burst.
			for range checkBurst + 5 {
				if got := signInOver(server, limiterAddress, wrongPassword, "").Code; got != 401 {
					t.Fatalf("status = %d, want 401", got)
				}
			}
			if got := signInOver(server, limiterAddress, fixturePassword, "").Code; got != 200 {
				t.Fatalf("status = %d, want 200", got)
			}
		})
	}
}

func TestTheCurrentPasswordCheckIsCountedByItselfAndSignInStaysOpen(t *testing.T) {
	var logged strings.Builder
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	store := newOneAccountStore()
	server, _ := limitedServer(t, limitEnforce, store)
	token := mint(t, self().claims)
	update := func(currentPassword string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/users/%d", selfUserID),
			strings.NewReader(updateBodyWith(&currentPassword)))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		server.ServeHTTP(response, request)
		return response
	}

	for range 5 {
		if got := update(wrongPassword).Code; got != 400 {
			t.Fatalf("status = %d, want 400", got)
		}
	}
	if got := update(fixturePassword); got.Code != 429 || got.Body.String() != `{"retryAfterSeconds":30}` {
		t.Fatalf("answer = %d %q", got.Code, got.Body.String())
	}
	if *store.writes != 0 {
		t.Errorf("writes = %d, want 0", *store.writes)
	}
	if got := signInOver(server, limiterAddress, fixturePassword, "").Code; got != 200 {
		t.Errorf("sign-in status = %d, want 200", got)
	}
	if strings.Count(logged.String(), "a credential change was checked") != 5 {
		t.Errorf("a refused check was logged as checked:\n%s", logged.String())
	}

	scrape := httptest.NewRecorder()
	server.ServeHTTP(scrape, httptest.NewRequest(http.MethodGet, actuatorMetricsPath, nil))
	body, err := io.ReadAll(scrape.Body)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`sign_in_refusals_total{mode="enforce",reason="wrong_password",surface="current_password"} 5`,
		`sign_in_refusals_total{mode="enforce",reason="waiting",surface="current_password"} 1`,
		`sign_in_refusals_total{mode="enforce",reason="busy",surface="sign_in"} 0`,
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("the scrape lacks %s", want)
		}
	}
}
