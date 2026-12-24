package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"apps/backend/mail-gateway/templates"
)

// One Postgres and one Mailpit serve the package; each test empties them first.
var (
	startDatabase sync.Once
	databasePool  *pgxpool.Pool
	databaseErr   error
	startMail     sync.Once
	mailSMTP      string
	mailAPI       string
	mailErr       error
	terminate     []testcontainers.Container
)

func TestMain(m *testing.M) {
	code := m.Run()
	for _, container := range terminate {
		if err := testcontainers.TerminateContainer(container); err != nil {
			log.Printf("terminate container: %v", err)
		}
	}
	os.Exit(code)
}

func newOutbox(t *testing.T) *Outbox {
	t.Helper()
	if testing.Short() {
		t.Skip("needs Docker for a Postgres container")
	}
	ctx := context.Background()
	startDatabase.Do(func() {
		container, err := postgres.Run(ctx, "postgres:18-alpine",
			testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).WithStartupTimeout(2*time.Minute)))
		if err != nil {
			databaseErr = err
			return
		}
		terminate = append(terminate, container)
		dsn, err := container.ConnectionString(ctx, "sslmode=disable")
		if err != nil {
			databaseErr = err
			return
		}
		databasePool, databaseErr = pgxpool.New(ctx, dsn)
	})
	if databaseErr != nil {
		t.Fatalf("start postgres: %v", databaseErr)
	}
	if _, err := databasePool.Exec(ctx, "DROP SCHEMA IF EXISTS mail CASCADE"); err != nil {
		t.Fatal(err)
	}
	outbox := &Outbox{pool: databasePool}
	if err := outbox.ApplySchema(ctx); err != nil {
		t.Fatal(err)
	}
	return outbox
}

func startMailpit(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	startMail.Do(func() {
		container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
			ContainerRequest: testcontainers.ContainerRequest{
				Image:        "axllent/mailpit:v1.35.1",
				ExposedPorts: []string{"1025/tcp", "8025/tcp"},
				WaitingFor:   wait.ForHTTP("/readyz").WithPort("8025/tcp").WithStartupTimeout(time.Minute),
			},
			Started: true,
		})
		if err != nil {
			mailErr = err
			return
		}
		terminate = append(terminate, container)
		mailSMTP, mailErr = container.PortEndpoint(ctx, "1025/tcp", "")
		if mailErr == nil {
			mailAPI, mailErr = container.PortEndpoint(ctx, "8025/tcp", "http")
		}
	})
	if mailErr != nil {
		t.Fatalf("start mailpit: %v", mailErr)
	}
	request, _ := http.NewRequest(http.MethodDelete, mailAPI+"/api/v1/messages", nil)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
}

func mailpitGet(t *testing.T, path string, into any) {
	t.Helper()
	response, err := http.Get(mailAPI + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(body, into); err != nil {
		t.Fatalf("GET %s: %d %s", path, response.StatusCode, body)
	}
}

func mailpitCount(t *testing.T) int {
	t.Helper()
	var list struct {
		Total int `json:"total"`
	}
	mailpitGet(t, "/api/v1/messages", &list)
	return list.Total
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Set(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
}

// recorder is an adapter that counts hand-offs per message.
type recorder struct {
	mu   sync.Mutex
	sent map[string]int
	send func(ctx context.Context, message Message) error
}

func (r *recorder) Send(ctx context.Context, message Message) (string, error) {
	if r.send != nil {
		if err := r.send(ctx, message); err != nil {
			return "", err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sent == nil {
		r.sent = map[string]int{}
	}
	r.sent[message.ID]++
	return "provider-" + message.ID, nil
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	total := 0
	for _, n := range r.sent {
		total += n
	}
	return total
}

const testLink = "https://app.example.test/verify?token=secret-token-value"

// Noon mid-month, far from both window boundaries, and ahead of the database
// clock that stamps new rows as due.
func testClock() *clock {
	now := time.Now().UTC()
	return &clock{now: time.Date(now.Year()+1, 3, 15, 12, 0, 0, 0, time.UTC)}
}

func newWorker(t *testing.T, outbox *Outbox, adapter Adapter, limits Limits, at *clock) *Worker {
	t.Helper()
	renderer, err := templates.New([]string{"app.example.test"})
	if err != nil {
		t.Fatal(err)
	}
	return &Worker{
		Outbox: outbox, Adapter: adapter, Renderer: renderer,
		Limits: limits, Metrics: NewMetrics(limits), Now: at.Now,
	}
}

var plenty = Limits{Daily: 1000, Monthly: 10000}

// longLived outlasts every retry and a daily budget window.
const longLived = 7 * 24 * 60

// request inserts the way a requester does, inside its own transaction. The row
// is stamped with the test clock, which the link's expiry counts from.
func request(t *testing.T, outbox *Outbox, id string) {
	t.Helper()
	requestExpiring(t, outbox, id, 30, testClock().Now())
}

func requestExpiring(t *testing.T, outbox *Outbox, id string, minutes int, created time.Time) {
	t.Helper()
	_, err := outbox.pool.Exec(context.Background(), `
		INSERT INTO mail.outbox (message_id, recipient, template_id, locale, data, created_at)
		VALUES ($1, $2, 'verify-email', 'en', $3, $4)
		ON CONFLICT (message_id) DO NOTHING`,
		id, id+"@example.test", map[string]any{"link": testLink, "expiresInMinutes": minutes}, created)
	if err != nil {
		t.Fatal(err)
	}
}

func statusOf(t *testing.T, outbox *Outbox, id string) (status string) {
	t.Helper()
	if err := outbox.pool.QueryRow(context.Background(),
		"SELECT status FROM mail.outbox WHERE message_id = $1", id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

func drain(t *testing.T, worker *Worker) {
	t.Helper()
	for {
		worked, err := worker.ProcessOne(context.Background())
		if err != nil {
			t.Error(err)
			return
		}
		if !worked {
			return
		}
	}
}

func dayUsed(t *testing.T, worker *Worker) int {
	t.Helper()
	state, err := worker.Outbox.Snapshot(context.Background(), worker.Now(), worker.Limits)
	if err != nil {
		t.Fatal(err)
	}
	return state.used[windowDay]
}

func TestDuplicateRequestProducesOneMessageInMailpit(t *testing.T) {
	outbox := newOutbox(t)
	startMailpit(t)
	adapter := &SMTPAdapter{Addr: mailSMTP, From: &mail.Address{Name: "jdwlabs", Address: "no-reply@example.test"}, Plaintext: true}
	worker := newWorker(t, outbox, adapter, plenty, testClock())

	request(t, outbox, "signup-1")
	request(t, outbox, "signup-1")
	drain(t, worker)
	request(t, outbox, "signup-1")
	drain(t, worker)

	var list struct {
		Total    int `json:"total"`
		Messages []struct {
			ID        string `json:"ID"`
			MessageID string `json:"MessageID"`
			Subject   string `json:"Subject"`
		} `json:"messages"`
	}
	mailpitGet(t, "/api/v1/messages", &list)
	if list.Total != 1 {
		t.Fatalf("mailpit holds %d messages, want 1", list.Total)
	}
	if got := list.Messages[0]; got.Subject != "Verify your email address" || got.MessageID != "signup-1@example.test" {
		t.Errorf("unexpected message: %+v", got)
	}
	var parts struct{ Text, HTML string }
	mailpitGet(t, "/api/v1/message/"+url.PathEscape(list.Messages[0].ID), &parts)
	if !strings.Contains(parts.Text, testLink) || !strings.Contains(parts.HTML, `href="`+testLink+`"`) {
		t.Errorf("both parts should carry the link:\n%s\n%s", parts.Text, parts.HTML)
	}
	t.Logf("mailpit text part:\n%s", parts.Text)
	t.Logf("mailpit html part:\n%s", parts.HTML)

	var providerID, data string
	if err := outbox.pool.QueryRow(context.Background(),
		"SELECT provider_message_id, data::text FROM mail.outbox").Scan(&providerID, &data); err != nil {
		t.Fatal(err)
	}
	if providerID != "<signup-1@example.test>" || data != "{}" {
		t.Errorf("provider id %q, data %q: want the Message-ID and the link cleared", providerID, data)
	}
}

func TestStartTLSIsRequiredUnlessTurnedOff(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker for a Mailpit container")
	}
	startMailpit(t)
	adapter := &SMTPAdapter{Addr: mailSMTP, From: &mail.Address{Address: "no-reply@example.test"}}
	_, err := adapter.Send(context.Background(), Message{ID: "a", To: "a@example.test", Subject: "s", Text: "t", HTML: "h"})
	if !errors.Is(err, ErrNotAccepted) || mailpitCount(t) != 0 {
		t.Fatalf("got %v with %d messages, want a refusal to send in the clear", err, mailpitCount(t))
	}
}

func TestConsumersAtOnceSendEachMessageOnce(t *testing.T) {
	outbox := newOutbox(t)
	adapter := &recorder{send: func(context.Context, Message) error {
		time.Sleep(2 * time.Millisecond)
		return nil
	}}
	worker := newWorker(t, outbox, adapter, plenty, testClock())
	for i := range 40 {
		request(t, outbox, fmt.Sprintf("m-%d", i))
	}
	var consumers sync.WaitGroup
	for range 4 {
		consumers.Go(func() { drain(t, worker) })
	}
	consumers.Wait()

	if len(adapter.sent) != 40 || adapter.count() != 40 {
		t.Fatalf("%d messages in %d sends, want 40 in 40", len(adapter.sent), adapter.count())
	}
}

// dies hands the message over and then takes its consumer down, before anything
// records that it was sent.
type dies struct{ next Adapter }

func (d dies) Send(ctx context.Context, message Message) (string, error) {
	if _, err := d.next.Send(ctx, message); err != nil {
		return "", err
	}
	panic("consumer died")
}

func TestCrashBetweenSendAndMarkSentDoesNotResend(t *testing.T) {
	outbox := newOutbox(t)
	adapter := &recorder{}
	at := testClock()
	request(t, outbox, "crash")

	func() {
		defer func() { _ = recover() }()
		_, _ = newWorker(t, outbox, dies{adapter}, plenty, at).ProcessOne(context.Background())
	}()
	if got := statusOf(t, outbox, "crash"); got != statusSending {
		t.Fatalf("status %s after the crash, want sending", got)
	}

	successor := newWorker(t, outbox, adapter, plenty, at)
	drain(t, successor)
	if got := statusOf(t, outbox, "crash"); got != statusSending {
		t.Fatalf("status %s while the lease is live, want sending", got)
	}
	at.Set(at.Now().Add(lease + time.Second))
	drain(t, successor)

	if got := statusOf(t, outbox, "crash"); got != statusUnknown {
		t.Errorf("status %s, want unknown", got)
	}
	if adapter.count() != 1 {
		t.Errorf("handed over %d times, want 1", adapter.count())
	}
	if got := testutil.ToFloat64(successor.Metrics.unknown); got != 1 {
		t.Errorf("unknown metric %v, want 1", got)
	}
}

func TestLateSuccessSettlesAParkedMessage(t *testing.T) {
	outbox := newOutbox(t)
	at := testClock()
	request(t, outbox, "slow")
	claim, _, _, err := outbox.Claim(context.Background(), at.Now(), lease, plenty)
	if err != nil || claim == nil {
		t.Fatal(claim, err)
	}
	if _, err := outbox.ParkExpired(context.Background(), at.Now().Add(lease+time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := outbox.MarkSent(context.Background(), claim, "id", at.Now()); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(t, outbox, "slow"); got != statusSent {
		t.Errorf("status %s, want sent", got)
	}
}

func TestUnconfirmedSendIsNotRepeated(t *testing.T) {
	outbox := newOutbox(t)
	attempts := 0
	adapter := &recorder{send: func(context.Context, Message) error {
		attempts++
		return errors.New("no answer")
	}}
	at := testClock()
	worker := newWorker(t, outbox, adapter, plenty, at)
	request(t, outbox, "lost")
	drain(t, worker)
	at.Set(at.Now().Add(24 * time.Hour))
	drain(t, worker)

	if attempts != 1 || statusOf(t, outbox, "lost") != statusUnknown {
		t.Errorf("%d attempts, status %s: want 1 and unknown", attempts, statusOf(t, outbox, "lost"))
	}
}

func TestRefusedAttemptsBackOffThenFailWithoutSpendingBudget(t *testing.T) {
	outbox := newOutbox(t)
	attempts := 0
	adapter := &recorder{send: func(context.Context, Message) error {
		attempts++
		return ErrNotAccepted
	}}
	at := testClock()
	worker := newWorker(t, outbox, adapter, plenty, at)
	requestExpiring(t, outbox, "down", longLived, at.Now())

	drain(t, worker)
	at.Set(at.Now().Add(firstRetry - time.Second))
	drain(t, worker)
	if attempts != 1 {
		t.Fatalf("%d attempts before the backoff elapsed, want 1", attempts)
	}
	for range maxAttempts + 2 {
		at.Set(at.Now().Add(maxRetry))
		drain(t, worker)
	}
	if attempts != maxAttempts || statusOf(t, outbox, "down") != statusFailed {
		t.Errorf("%d attempts, status %s: want %d and failed", attempts, statusOf(t, outbox, "down"), maxAttempts)
	}
	if used := dayUsed(t, worker); used != 0 {
		t.Errorf("budget used %d, want 0", used)
	}
}

func TestPermanentRefusalAndBadRequestsFailAndStay(t *testing.T) {
	outbox := newOutbox(t)
	adapter := &recorder{send: func(context.Context, Message) error { return ErrRejected }}
	worker := newWorker(t, outbox, adapter, plenty, testClock())
	request(t, outbox, "bounced")
	if _, err := outbox.pool.Exec(context.Background(), `
		INSERT INTO mail.outbox (message_id, recipient, template_id, data, created_at) VALUES
		('evil-link', 'a@example.test', 'verify-email', '{"link":"https://evil.test/","expiresInMinutes":5}', $1),
		('not-object', 'a@example.test', 'verify-email', '"secret-token-value"', $1)`, testClock().Now()); err != nil {
		t.Fatal(err)
	}

	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logged, nil)))
	defer slog.SetDefault(previous)
	drain(t, worker)

	for _, id := range []string{"bounced", "evil-link", "not-object"} {
		if got := statusOf(t, outbox, id); got != statusFailed {
			t.Errorf("%s: status %s, want failed", id, got)
		}
	}
	if got := testutil.ToFloat64(worker.Metrics.failed); got != 3 {
		t.Errorf("failed metric %v, want 3", got)
	}
	var stored string
	if err := outbox.pool.QueryRow(context.Background(), "SELECT string_agg(last_error, ' ') FROM mail.outbox").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"secret-token-value", "evil.test", "@example.test"} {
		if strings.Contains(logged.String()+stored, secret) {
			t.Errorf("%q reached the log or last_error:\n%s\n%s", secret, logged.String(), stored)
		}
	}
}

func TestBudgetDefersAndSendsAfterTheWindowResets(t *testing.T) {
	for name, test := range map[string]struct {
		limits Limits
		window string
		day    int
	}{
		"daily": {Limits{Daily: 3, Monthly: 100}, windowDay, 15},
		// The last day of the month, so the links outlive the wait.
		"monthly": {Limits{Daily: 100, Monthly: 3}, windowMonth, 31},
	} {
		t.Run(name, func(t *testing.T) {
			outbox := newOutbox(t)
			adapter := &recorder{}
			at := testClock()
			at.Set(time.Date(at.Now().Year(), time.March, test.day, 12, 0, 0, 0, time.UTC))
			worker := newWorker(t, outbox, adapter, test.limits, at)
			for i := range 5 {
				requestExpiring(t, outbox, fmt.Sprintf("m-%d", i), longLived, at.Now())
			}
			drain(t, worker)
			drain(t, worker)

			state, err := outbox.Snapshot(context.Background(), at.Now(), test.limits)
			if err != nil {
				t.Fatal(err)
			}
			if adapter.count() != 3 || state.byStatus[statusPending] != 2 || state.deferred != 2 {
				t.Fatalf("sent %d, state %+v: want 3 sent and 2 deferred", adapter.count(), state)
			}
			if got := testutil.ToFloat64(worker.Metrics.deferred.WithLabelValues(test.window)); got != 2 {
				t.Errorf("deferred metric %v, want 2", got)
			}

			at.Set(at.Now().AddDate(0, 0, 1))
			drain(t, worker)
			if adapter.count() != 5 || len(adapter.sent) != 5 {
				t.Errorf("sent %d of %d messages, want all 5 once", adapter.count(), len(adapter.sent))
			}
		})
	}
}

func TestExpiredLinkIsNeverSent(t *testing.T) {
	for name, test := range map[string]struct {
		limits Limits
		refuse bool
		wait   time.Duration
	}{
		"while the budget was used up": {Limits{Daily: 1, Monthly: 100}, false, 24 * time.Hour},
		"while the server was down":    {plenty, true, 30 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			outbox := newOutbox(t)
			refuse := test.refuse
			adapter := &recorder{send: func(context.Context, Message) error {
				if refuse {
					return ErrNotAccepted
				}
				return nil
			}}
			at := testClock()
			worker := newWorker(t, outbox, adapter, test.limits, at)
			if !test.refuse {
				requestExpiring(t, outbox, "first", longLived, at.Now().Add(-time.Hour))
				drain(t, worker)
			}
			request(t, outbox, "late")
			drain(t, worker)
			if got := statusOf(t, outbox, "late"); got != statusPending {
				t.Fatalf("status %s before the wait, want pending", got)
			}

			refuse = false
			at.Set(at.Now().Add(test.wait))
			drain(t, worker)

			if adapter.sent["late"] != 0 || statusOf(t, outbox, "late") != statusFailed {
				t.Errorf("sent %d times, status %s: want 0 and failed", adapter.sent["late"], statusOf(t, outbox, "late"))
			}
			if got := testutil.ToFloat64(worker.Metrics.failed); got != 1 {
				t.Errorf("failed metric %v, want 1", got)
			}
			if used := dayUsed(t, worker); used != 0 {
				t.Errorf("budget used %d, want 0", used)
			}
		})
	}
}

func TestDelayedMailStatesTheTimeLeft(t *testing.T) {
	outbox := newOutbox(t)
	var text string
	adapter := &recorder{send: func(_ context.Context, message Message) error {
		text = message.Text
		return nil
	}}
	at := testClock()
	request(t, outbox, "delayed")
	at.Set(at.Now().Add(20 * time.Minute))
	drain(t, newWorker(t, outbox, adapter, plenty, at))

	if !strings.Contains(text, "expires in 10 minutes") {
		t.Errorf("want 10 minutes left:\n%s", text)
	}
}

func TestBudgetHoldsWithConsumersAtOnce(t *testing.T) {
	outbox := newOutbox(t)
	adapter := &recorder{}
	worker := newWorker(t, outbox, adapter, Limits{Daily: 5, Monthly: 100}, testClock())
	for i := range 20 {
		request(t, outbox, fmt.Sprintf("m-%d", i))
	}
	var consumers sync.WaitGroup
	for range 6 {
		consumers.Go(func() { drain(t, worker) })
	}
	consumers.Wait()
	if adapter.count() != 5 || dayUsed(t, worker) != 5 {
		t.Errorf("sent %d, used %d: want 5 and 5", adapter.count(), dayUsed(t, worker))
	}
}

func TestShutdownFinishesTheSendUnderWay(t *testing.T) {
	outbox := newOutbox(t)
	ctx, cancel := context.WithCancel(context.Background())
	adapter := &recorder{send: func(sendCtx context.Context, _ Message) error {
		cancel()
		return sendCtx.Err()
	}}
	worker := newWorker(t, outbox, adapter, plenty, testClock())
	request(t, outbox, "rolling")
	worker.Run(ctx, time.Millisecond)

	if got := statusOf(t, outbox, "rolling"); got != statusSent {
		t.Errorf("status %s, want sent", got)
	}
}

func TestSchemaAppliesRepeatedlyAndAtOnce(t *testing.T) {
	outbox := newOutbox(t)
	var replicas sync.WaitGroup
	for range 4 {
		replicas.Go(func() {
			if err := outbox.ApplySchema(context.Background()); err != nil {
				t.Error(err)
			}
		})
	}
	replicas.Wait()
}
