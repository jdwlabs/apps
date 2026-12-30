package main

import (
	"crypto/sha256"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// The limit usersrole applies, kept in step with it so both answer the same way.
// State is per replica and a restart clears it.
const (
	freeFailures       = 5
	firstWait          = 30 * time.Second
	longestWait        = 300 * time.Second
	forgetAfter        = 30 * time.Minute
	maxTrackedAccounts = 10_000
	// Lower than the JVM's: this service runs on a fraction of the CPU.
	checksPerSecond  = 2
	checkBurst       = 20
	busyRetrySeconds = 1
)

// limitMode says what the limit does. The zero value reports, so an unset mode
// can never refuse anyone.
type limitMode int

const (
	limitReport limitMode = iota
	limitEnforce
	limitOff
)

// parseLimitMode reads anything unrecognised as report, so a typo can neither
// refuse anyone nor go unseen.
func parseLimitMode(value string) limitMode {
	switch value {
	case "off":
		return limitOff
	case "enforce":
		return limitEnforce
	default:
		return limitReport
	}
}

func (m limitMode) String() string {
	switch m {
	case limitOff:
		return "off"
	case limitEnforce:
		return "enforce"
	default:
		return "report"
	}
}

const (
	surfaceSignIn          = "sign_in"
	surfaceCurrentPassword = "current_password"
	reasonWrongPassword    = "wrong_password"
	reasonWaiting          = "waiting"
	reasonBusy             = "busy"
)

type account struct {
	failures int
	pending  int
	// touched is set when the account is first tracked and at each failure.
	touched time.Time
}

type accountKey [sha256.Size]byte

type passwordLimiter struct {
	mode     limitMode
	now      func() time.Time
	rate     float64
	burst    float64
	refusals *prometheus.CounterVec

	mu sync.Mutex
	// Separate tables, so guessing on one surface never delays or evicts the other.
	accounts map[string]map[accountKey]*account
	tokens   float64
	refilled time.Time
}

func newPasswordLimiter(mode limitMode, now func() time.Time, rate, burst int) *passwordLimiter {
	l := &passwordLimiter{
		mode:  mode,
		now:   now,
		rate:  float64(rate),
		burst: float64(burst),
		refusals: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "sign_in_refusals_total",
			Help: "Password checks refused, or that would have been while only reporting.",
		}, []string{"surface", "reason", "mode"}),
		accounts: map[string]map[accountKey]*account{
			surfaceSignIn:          {},
			surfaceCurrentPassword: {},
		},
		tokens:   float64(burst),
		refilled: now(),
	}
	for surface := range l.accounts {
		for _, reason := range []string{reasonWrongPassword, reasonWaiting, reasonBusy} {
			l.refusals.WithLabelValues(surface, reason, mode.String())
		}
	}
	return l
}

// passwordCheck is one admitted check. Released unsettled, as after a storage
// failure, it counts nothing.
type passwordCheck struct {
	limiter  *passwordLimiter
	surface  string
	key      accountKey
	reserved *account
}

func (l *passwordLimiter) signIn(emailAddress string) (*passwordCheck, int) {
	// A digest bounds memory whatever a caller sends, and keeps no address.
	// The address exactly as sent: accounts differ by letter case, so folding it
	// would let the owner of one variant clear the count of another.
	return l.admit(surfaceSignIn, sha256.Sum256([]byte(emailAddress)))
}

func (l *passwordLimiter) currentPassword(userID int64) (*passwordCheck, int) {
	return l.admit(surfaceCurrentPassword, sha256.Sum256([]byte(strconv.FormatInt(userID, 10))))
}

func (l *passwordLimiter) tracked() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	total := 0
	for _, table := range l.accounts {
		total += len(table)
	}
	return total
}

// admit reserves a password check. A positive wait, in seconds, means refuse
// without checking; only enforcing returns one.
func (l *passwordLimiter) admit(surface string, key accountKey) (*passwordCheck, int) {
	check := &passwordCheck{limiter: l, surface: surface, key: key}
	if l.mode == limitOff {
		return check, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	table := l.accounts[surface]
	entry := table[key]
	if entry != nil {
		entry.forgetIfStale(now)
		if wait := entry.waitSeconds(now); wait > 0 {
			return l.refuse(check, reasonWaiting, wait)
		}
	}
	if !l.takeToken(now) {
		return l.refuse(check, reasonBusy, busyRetrySeconds)
	}
	if entry == nil {
		if len(table) >= maxTrackedAccounts {
			evictLeastGuarded(table, now)
		}
		entry = &account{touched: now}
		table[key] = entry
	}
	// Counted from here, so a burst of parallel guesses cannot all pass the threshold.
	entry.pending++
	check.reserved = entry
	return check, 0
}

func (l *passwordLimiter) refuse(check *passwordCheck, reason string, wait int) (*passwordCheck, int) {
	l.refusals.WithLabelValues(check.surface, reason, l.mode.String()).Inc()
	if l.mode == limitEnforce {
		return nil, wait
	}
	// Reporting lets the check run but leaves it uncounted, as it would not have happened.
	return check, 0
}

// waitSeconds is zero when the account may try now.
func (a *account) waitSeconds(now time.Time) int {
	counted := a.failures + a.pending
	if counted < freeFailures {
		return 0
	}
	if a.failures >= freeFailures {
		if remaining := waitAfter(a.failures) - now.Sub(a.touched); remaining > 0 {
			return int(math.Ceil(remaining.Seconds()))
		}
		if a.pending == 0 {
			return 0
		}
	}
	// Another check is in flight; assume it fails.
	return int(waitAfter(counted) / time.Second)
}

func waitAfter(failures int) time.Duration {
	doublings := min(max(failures-freeFailures, 0), 10)
	return min(firstWait<<doublings, longestWait)
}

func (a *account) forgetIfStale(now time.Time) {
	if now.Sub(a.touched) >= forgetAfter {
		a.failures = 0
	}
}

// evictLeastGuarded drops the fewest failures first, then the oldest. Dropping
// simply the oldest would let anyone free a guarded account by naming enough
// other addresses.
func evictLeastGuarded(table map[accountKey]*account, now time.Time) {
	var victimKey accountKey
	var victim *account
	for key, candidate := range table {
		candidate.forgetIfStale(now)
		weight := candidate.failures + candidate.pending
		if victim == nil || weight < victim.failures+victim.pending ||
			(weight == victim.failures+victim.pending && candidate.touched.Before(victim.touched)) {
			victimKey, victim = key, candidate
		}
	}
	delete(table, victimKey)
}

func (l *passwordLimiter) takeToken(now time.Time) bool {
	l.tokens = min(l.burst, l.tokens+now.Sub(l.refilled).Seconds()*l.rate)
	l.refilled = now
	if l.tokens < 1 {
		return false
	}
	l.tokens--
	return true
}

func (c *passwordCheck) wrong() {
	l := c.limiter
	l.mu.Lock()
	defer l.mu.Unlock()
	if c.reserved == nil {
		return
	}
	now := l.now()
	c.reserved.forgetIfStale(now)
	c.reserved.pending--
	c.reserved.failures++
	c.reserved.touched = now
	c.reserved = nil
	l.refusals.WithLabelValues(c.surface, reasonWrongPassword, l.mode.String()).Inc()
}

func (c *passwordCheck) right() {
	l := c.limiter
	l.mu.Lock()
	defer l.mu.Unlock()
	table := l.accounts[c.surface]
	entry := table[c.key]
	if entry != nil {
		entry.failures = 0
	}
	c.releaseLocked()
	if entry != nil && entry.pending == 0 {
		delete(table, c.key)
	}
}

func (c *passwordCheck) release() {
	c.limiter.mu.Lock()
	defer c.limiter.mu.Unlock()
	c.releaseLocked()
}

func (c *passwordCheck) releaseLocked() {
	if c.reserved == nil {
		return
	}
	c.reserved.pending--
	table := c.limiter.accounts[c.surface]
	if c.reserved.pending == 0 && c.reserved.failures == 0 && table[c.key] == c.reserved {
		delete(table, c.key)
	}
	c.reserved = nil
}

// writeTooManyAttempts answers as the JVM's handler for the refusal does. The
// wait is in the body because a browser hides Retry-After across origins. It
// logs nothing itself; the request log already writes a line per request.
func writeTooManyAttempts(w http.ResponseWriter, wait int) {
	seconds := strconv.Itoa(wait)
	w.Header().Set("Retry-After", seconds)
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusTooManyRequests)
	if _, err := w.Write([]byte(`{"retryAfterSeconds":` + seconds + `}`)); err != nil {
		slog.Error("could not write the response body", "error", err)
	}
}
