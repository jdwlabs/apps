package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// maxTrackedFirings bounds the repeat-tracking map. Beyond it, new
// fingerprints are simply not tracked and get a full investigation — the
// memory ceiling matters more than suppressing every possible repeat on a
// 32Mi replica.
const maxTrackedFirings = 1024

type holmesInvestigator interface {
	Investigate(ctx context.Context, a Alert) (Analysis, error)
}
type patcher interface {
	Generate(ctx context.Context, an Analysis) (*Patch, error)
}
type jiraUpserter interface {
	Upsert(ctx context.Context, a Alert, an Analysis) (IssueKey, error)
	Unrecorded(key IssueKey, a Alert) []Alert
	// IsOpen reports whether an issue is still actionable, so a repeat that a
	// human has already closed out is investigated afresh rather than skipped.
	IsOpen(ctx context.Context, key IssueKey) (bool, error)
	// NoteRefire records a repeat that was not investigated. A skipped repeat
	// must stay visible; silent suppression is indistinguishable from a
	// pipeline that has stopped working.
	NoteRefire(ctx context.Context, key IssueKey, count int) error
	// NoteSiblings names on a ticket the instances that joined it. later holds
	// those past the listing bound, unwritable those the ticket could not take;
	// both are offered again.
	NoteSiblings(ctx context.Context, key IssueKey, siblings []Alert) (later, unwritable []Alert, err error)
	// NoteResolved records that Alertmanager reported the alert resolved, so
	// the pending close is on the ticket before it happens.
	NoteResolved(ctx context.Context, key IssueKey, resolvedAt time.Time) error
	// NoteDataLossResolved records that a data-loss alert resolved and that
	// the ticket stays open for a human to confirm the data was restored.
	NoteDataLossResolved(ctx context.Context, key IssueKey, resolvedAt time.Time) error
	// Close transitions the issue to Done, naming the resolve time. A ticket
	// that reached Done but could not be commented on reports
	// ErrClosedWithoutNote, which the caller must not retry.
	Close(ctx context.Context, key IssueKey, resolvedAt time.Time) error
	// Reopen undoes a close that raced a re-fire.
	Reopen(ctx context.Context, key IssueKey) error
	// FindOpenByFingerprint recovers the open ticket already filed for this
	// alert. The relay's own fingerprint tracking does not survive a restart;
	// the ticket does.
	FindOpenByFingerprint(ctx context.Context, a Alert) (IssueKey, error)
	// OpenTickets lists the open tickets this relay filed and may close.
	OpenTickets(ctx context.Context) ([]openTicket, error)
	// AwaitingClose reports whether a ticket's last word is still the relay's
	// own resolve note, with no comment or status change after it.
	AwaitingClose(ctx context.Context, key IssueKey) (resolveNote, bool, error)
}
type prOpener interface {
	OpenPR(ctx context.Context, p Patch, issue IssueKey) (PRLink, error)
}
type discordNotifier interface {
	Notify(ctx context.Context, a Alert, an Analysis, issue IssueKey, pr *PRLink, patch *Patch) error
}

// firing is the last completed investigation for one fingerprint. startsAt
// distinguishes a repeat notification of the same firing episode from the same
// alert firing again after it resolved: Alertmanager fingerprints hash the
// labelset, so the fingerprint alone cannot tell those apart.
type firing struct {
	startsAt string
	issue    IssueKey
	repeats  int
	// resolvedAt is zero while the alert is firing. Once set it is both the
	// pending-close clock and the time named on the ticket; a re-fire clears
	// it again.
	resolvedAt time.Time
	// value is the headline number of the last investigated firing, so a
	// repeat whose value grew is not mistaken for a repeat of the same news.
	value    float64
	hasValue bool
	// failed marks a ticket filed or updated without an analysis, so the next
	// firing is investigated rather than skipped as a repeat.
	failed bool
	// datalossNoted is when a data-loss resolve was recorded on the ticket.
	// It is deliberately not resolvedAt: that is the pending-close clock, and
	// a data-loss ticket never closes itself.
	datalossNoted time.Time
	// unnamed marks an instance that joined the ticket late and still has to
	// be written on it; posted, that Discord has named it meanwhile.
	unnamed, posted bool
	// restored is set on a pending close recovered from the ticket at start-up.
	restored *restoredClose
}

// resolveHandlingTimeout bounds the Jira and Discord work one resolve
// notification does, on a context detached from the per-alert deadline.
const resolveHandlingTimeout = 60 * time.Second

// defaultCloseGrace is how long an alert must stay resolved before the relay
// closes its own ticket. Long enough that a condition which merely went quiet
// — a flapping job, a scrape gap — re-fires and cancels the close first.
const defaultCloseGrace = 6 * time.Hour

type Pipeline struct {
	holmes  holmesInvestigator
	patch   patcher
	jira    jiraUpserter
	github  prOpener
	discord discordNotifier
	log     *slog.Logger

	closeGrace time.Duration
	now        func() time.Time
	dataloss   datalossPolicy

	counters counters
	outage   outage

	mu     sync.Mutex
	active map[string]firing
	// investigating holds the fingerprints whose firing is being handled.
	investigating map[string]*investigation
	// firedSinceStart is kept until the start-up scan succeeds, so that it
	// cannot schedule a close for an alert already seen firing; nil after.
	firedSinceStart map[string]bool
	// started and nextRestored time the closes restored from tickets.
	started, nextRestored time.Time
	restorePause          time.Duration

	// sweepMu keeps two sweeps — the ticker's and the one a resolve
	// notification triggers — from racing onto the same ticket and closing it
	// twice.
	sweepMu sync.Mutex
}

type pipelineOption func(*Pipeline)

func withCloseGrace(d time.Duration) pipelineOption {
	return func(p *Pipeline) { p.closeGrace = d }
}

func withDataloss(d datalossPolicy) pipelineOption {
	return func(p *Pipeline) { p.dataloss = d }
}

func withClock(now func() time.Time) pipelineOption {
	return func(p *Pipeline) { p.now = now }
}

func NewPipeline(h holmesInvestigator, pg patcher, j jiraUpserter, gh prOpener, d discordNotifier, log *slog.Logger, opts ...pipelineOption) *Pipeline {
	p := &Pipeline{
		holmes: h, patch: pg, jira: j, github: gh, discord: d, log: log,
		closeGrace: defaultCloseGrace,
		now:        time.Now,
		dataloss:   defaultDatalossPolicy(),
		active:     map[string]firing{},

		investigating:   map[string]*investigation{},
		firedSinceStart: map[string]bool{},
		restorePause:    defaultRestorePause,
	}
	for _, opt := range opts {
		opt(p)
	}
	p.started = p.now()
	return p
}

// Counters exposes the pipeline's own operational signal for the metrics
// endpoint.
func (p *Pipeline) Counters() *counters { return &p.counters }

// repeatOf returns the open issue recorded for this exact firing episode, if
// this process has already investigated it.
func (p *Pipeline) repeatOf(a Alert) (firing, bool) {
	if a.Fingerprint == "" {
		return firing{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	f, ok := p.active[a.Fingerprint]
	if !ok || f.startsAt != a.StartsAt || f.issue == "" {
		return firing{}, false
	}
	return f, true
}

// countRepeat increments and returns the repeat count for a skipped refire.
// It reports false when the fingerprint is no longer tracked — a sweep can
// forget one between the repeat check and here — because writing the entry
// back would insert one with no issue key, unusable and holding a slot a real
// alert then cannot have.
// grewSince reports whether a data-loss alert's value grew materially over the
// one recorded at the last investigation.
func (p *Pipeline) grewSince(a Alert, f firing) bool {
	if !f.hasValue || !p.dataloss.isDataLoss(a) {
		return false
	}
	next, ok := p.dataloss.value(a)
	return ok && p.dataloss.grew(f.value, next)
}

func (p *Pipeline) countRepeat(a Alert) (int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f, ok := p.active[a.Fingerprint]
	if !ok {
		return 0, false
	}
	f.repeats++
	p.active[a.Fingerprint] = f
	return f.repeats, true
}

// remember records the ticket for a finished investigation. It merges into any
// existing entry rather than replacing it: a resolve can land while the
// investigation is still running — the dispatcher tracks firing and resolved
// as separate in-flight keys precisely so it can — and overwriting would drop
// the pending close it started, silently, after the ticket had already been
// commented and announced as resolving.
//
// keepValue preserves a data-loss value already recorded for this episode.
// Refreshing it without an investigation would hide growth nobody looked at.
func (p *Pipeline) remember(a Alert, issue IssueKey, keepValue bool) {
	if a.Fingerprint == "" || issue == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rememberLocked(a, issue, keepValue)
}

// rememberLocked is remember for callers that hold p.mu.
func (p *Pipeline) rememberLocked(a Alert, issue IssueKey, keepValue bool) {
	f, known := p.active[a.Fingerprint]
	if !known {
		if len(p.active) >= maxTrackedFirings {
			p.counters.fingerprintsUntracked.Add(1)
			p.log.Warn("fingerprint tracking is full; this alert gets no repeat suppression and no auto-close",
				"fingerprint", a.Fingerprint, "alert", a.Name(), "issue", issue, "tracked", len(p.active))
			return
		}
		p.active[a.Fingerprint] = p.withValue(firing{startsAt: a.StartsAt, issue: issue}, a)
		return
	}
	next := p.withValue(firing{startsAt: a.StartsAt, issue: issue, resolvedAt: f.resolvedAt, datalossNoted: f.datalossNoted}, a)
	// An instance is named once per ticket, so what says whether it has been
	// outlives the firing episode.
	if f.issue == issue {
		next.unnamed, next.posted = f.unnamed, f.posted
	}
	// Repeat numbering belongs to one firing episode; a new episode starts
	// again at one.
	if f.startsAt == a.StartsAt {
		next.repeats = f.repeats
		if keepValue && f.hasValue {
			next.value, next.hasValue = f.value, true
		}
	}
	p.active[a.Fingerprint] = next
}

// withValue records the alert's headline value, for data-loss alerts only.
func (p *Pipeline) withValue(f firing, a Alert) firing {
	if p.dataloss.isDataLoss(a) {
		f.value, f.hasValue = p.dataloss.value(a)
	}
	return f
}

// trackSiblings ties every alert collapsed into a to the same ticket, so its
// own resolve finds the ticket and the ticket is not closed while it fires.
func (p *Pipeline) trackSiblings(a Alert, issue IssueKey, keepValue bool) {
	for _, s := range a.Siblings {
		p.remember(s, issue, keepValue)
	}
}

// claimInstances tracks the instances new to the ticket and returns those it has
// yet to name. Deciding and tracking under one lock keeps two batches carrying
// the same instance from both writing it.
func (p *Pipeline) claimInstances(alerts []Alert, issue IssueKey) []Alert {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.claimInstancesLocked(alerts, issue)
}

// claimInstancesLocked is claimInstances for callers that hold p.mu.
func (p *Pipeline) claimInstancesLocked(alerts []Alert, issue IssueKey) []Alert {
	var pending []Alert
	for _, one := range alerts {
		if one.Fingerprint == "" {
			continue
		}
		f, ok := p.active[one.Fingerprint]
		onTicket := ok && f.issue == issue
		if onTicket && !f.unnamed {
			continue
		}
		// An entry already there keeps its state, a failed investigation included.
		if !onTicket || f.startsAt != one.StartsAt {
			p.rememberLocked(one, issue, true)
		}
		pending = append(pending, one)
		p.updateTracked(one, issue, func(f *firing) { f.unnamed = false })
	}
	return pending
}

// updateTracked applies change to the entry still tracking this instance on
// issue, if there is one. Callers hold p.mu.
func (p *Pipeline) updateTracked(a Alert, issue IssueKey, change func(*firing)) {
	f, ok := p.active[a.Fingerprint]
	if !ok || f.issue != issue || f.startsAt != a.StartsAt {
		return
	}
	change(&f)
	p.active[a.Fingerprint] = f
}

// tracksTicket reports whether any alert is already tracked on issue.
func (p *Pipeline) tracksTicket(issue IssueKey) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, f := range p.active {
		if f.issue == issue {
			return true
		}
	}
	return false
}

// trackedTicket returns the ticket already tracking a or one of its siblings,
// preferring one that tracks a current firing over a leftover of an earlier one.
// Callers hold p.mu.
func (p *Pipeline) trackedTicket(a Alert) (IssueKey, bool) {
	for _, current := range []bool{true, false} {
		for _, one := range instances(a) {
			f, ok := p.active[one.Fingerprint]
			if ok && f.issue != "" && (!current || f.startsAt == one.StartsAt) {
				return f.issue, true
			}
		}
	}
	return "", false
}

// joining is the instances that may be news to issue. closed is the ticket a was
// on until it was closed, which a is no news to.
func joining(a Alert, issue, closed IssueKey) []Alert {
	if issue == closed {
		return a.Siblings
	}
	return instances(a)
}

// recordUnfiled names the instances that joined a tracked ticket when the
// analysis itself could not be written to Jira. a was analysed but its ticket
// does not say so, so if it was not tracked before it must not become a repeat.
func (p *Pipeline) recordUnfiled(ctx context.Context, log *slog.Logger, a Alert, closed IssueKey) {
	issue, pending := p.claimUnfiled(a, closed)
	p.nameInstances(ctx, log, a, pending, issue)
}

// claimUnfiled picks the ticket for recordUnfiled and claims the instances new to
// it. A failed write says nothing about which ticket owns an instance, so one
// tracked on another ticket stays there; checking that and claiming under one
// lock keeps a batch that moves it meanwhile from being undone.
func (p *Pipeline) claimUnfiled(a Alert, closed IssueKey) (IssueKey, []Alert) {
	p.mu.Lock()
	defer p.mu.Unlock()
	issue, ok := p.trackedTicket(a)
	if !ok {
		return "", nil
	}
	f, known := p.active[a.Fingerprint]
	var unowned []Alert
	for _, one := range joining(a, issue, closed) {
		if other, ok := p.active[one.Fingerprint]; !ok || other.issue == issue {
			unowned = append(unowned, one)
		}
	}
	pending := p.claimInstancesLocked(unowned, issue)
	if !known || f.issue != issue || f.startsAt != a.StartsAt {
		p.updateTracked(a, issue, func(f *firing) { f.failed = true })
	}
	return issue, pending
}

// recordInstances names on the ticket the instances new to it.
func (p *Pipeline) recordInstances(ctx context.Context, log *slog.Logger, a Alert, alerts []Alert, issue IssueKey) {
	p.nameInstances(ctx, log, a, p.claimInstances(alerts, issue), issue)
}

// nameInstances names claimed instances on the ticket, or once in Discord when
// the ticket cannot take them.
func (p *Pipeline) nameInstances(ctx context.Context, log *slog.Logger, a Alert, pending []Alert, issue IssueKey) {
	if len(pending) == 0 {
		return
	}
	later, unwritable, err := p.jira.NoteSiblings(ctx, issue, pending)
	if err != nil {
		p.counters.jiraUpsertFailures.Add(1)
		log.Error("recording new instances failed", "issue", issue, "err", err)
	}

	// An untracked instance is left out of the post: nothing would remember
	// that it had been named, so every repeat would name it again.
	var post []Alert
	p.mu.Lock()
	for _, one := range later {
		p.updateTracked(one, issue, func(f *firing) { f.unnamed = true })
	}
	for _, one := range unwritable {
		p.updateTracked(one, issue, func(f *firing) {
			f.unnamed = true
			if !f.posted && len(post) < maxNoticeInstances {
				f.posted = true
				post = append(post, one)
			}
		})
	}
	p.mu.Unlock()
	if len(post) == 0 {
		return
	}

	nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), failureNoticeTimeout)
	defer cancel()
	text := fmt.Sprintf("⚠️ %s could not record new instances of this alert, so this message is the only record.\n\nAffected instances:\n%s",
		issue, instanceList(post, maxNoticeInstances, discordText))
	if derr := p.discord.Notify(nctx, a, Analysis{RootCause: text}, issue, nil, nil); derr != nil {
		log.Error("discord new instance notice failed", "issue", issue, "err", derr)
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, one := range post {
			p.updateTracked(one, issue, func(f *firing) { f.posted = false })
		}
	}
}

// listedRecord marks an instance as named on a ticket, apart from the record of
// a failed investigation: being listed must not withhold its own failure report.
func listedRecord(a Alert) Alert {
	a.StartsAt = "listed"
	return a
}

// NoteSiblings lists the instances the ticket does not name yet, under the same
// bound and comment ceiling as a failed investigation's.
func (j *JiraClient) NoteSiblings(ctx context.Context, key IssueKey, siblings []Alert) (later, unwritable []Alert, err error) {
	if len(siblings) == 0 {
		return nil, nil, nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	group := siblings[0]
	group.Siblings = siblings[1:]
	var missing []Alert
	for _, one := range j.unrecorded(key, group) {
		if _, ok := j.failureRecords[failureRecordKey(key, listedRecord(one))]; !ok {
			missing = append(missing, one)
		}
	}
	if len(missing) == 0 {
		return nil, nil, nil
	}
	st := j.noisy[key]
	if st.count >= maxNoisyCommentsPerTicket {
		_, err = j.withhold(key, "ticket comment ceiling reached", st.count)
		return nil, missing, err
	}
	if _, err := j.commentOn(ctx, key, "➕ More instances of this alert are firing.\n\nAlso affected:\n"+
		instanceList(missing, maxListedInstances, oneLine)); err != nil {
		return nil, missing, err
	}
	st.count++
	j.track(key, st)
	named := min(len(missing), maxListedInstances)
	records := make([]Alert, named)
	for i, one := range missing[:named] {
		records[i] = listedRecord(one)
	}
	j.rememberFailures(key, records)
	return missing[named:], nil, nil
}

// othersFiring reports whether another tracked fingerprint on the same ticket
// has not resolved. Closing then would shut a ticket whose incident is still
// live, and nothing would reopen it until the next re-fire.
func (p *Pipeline) othersFiring(due pendingClose) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for fp, f := range p.active {
		if fp != due.fingerprint && f.issue == due.issue && f.resolvedAt.IsZero() {
			return true
		}
	}
	return false
}

func (p *Pipeline) forget(a Alert) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.active, a.Fingerprint)
}

// resolveTime is when the condition cleared: the alert's own end time when it
// carries a usable one, so a delayed or redelivered notification does not
// restart the grace window.
func (p *Pipeline) resolveTime(a Alert) time.Time {
	now := p.now()
	ends, err := time.Parse(time.RFC3339, a.EndsAt)
	if err != nil || ends.After(now) {
		return now
	}
	return ends
}

// markResolved starts the pending close for a fingerprint the relay already
// tracks. The bool reports whether this notification is the one that started
// it, so repeated resolve notifications do not re-comment or push the close
// further out.
func (p *Pipeline) markResolved(a Alert) (IssueKey, time.Time, bool) {
	if a.Fingerprint == "" {
		return "", time.Time{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	f, ok := p.active[a.Fingerprint]
	if !ok || f.issue == "" {
		return "", time.Time{}, false
	}
	return p.startCloseLocked(a, f)
}

// adoptResolved starts the pending close for a ticket recovered from Jira
// rather than from this process's own memory. It reports an empty key when the
// tracking table is full, which is the one case where the close cannot be
// scheduled at all.
func (p *Pipeline) adoptResolved(a Alert, issue IssueKey) (IssueKey, time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f, known := p.active[a.Fingerprint]
	if !known {
		if len(p.active) >= maxTrackedFirings {
			return "", time.Time{}, false
		}
		f = firing{startsAt: a.StartsAt, issue: issue}
	}
	return p.startCloseLocked(a, f)
}

// startCloseLocked stamps the resolve time on a tracked firing. A restored
// close gives way to a later resolve: the alert fired again in between without
// this process seeing it. Callers hold p.mu.
func (p *Pipeline) startCloseLocked(a Alert, f firing) (IssueKey, time.Time, bool) {
	if !f.resolvedAt.IsZero() && (f.restored == nil || !p.resolveTime(a).After(f.resolvedAt.Add(time.Second))) {
		return f.issue, f.resolvedAt, false
	}
	f.restored = nil
	f.resolvedAt = p.resolveTime(a)
	p.active[a.Fingerprint] = f
	return f.issue, f.resolvedAt, true
}

// cancelPendingClose withdraws a scheduled close because the alert is firing
// again. It reports whether there was one to withdraw.
func (p *Pipeline) cancelPendingClose(a Alert) (IssueKey, bool) {
	if a.Fingerprint == "" {
		return "", false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	f, ok := p.active[a.Fingerprint]
	if ok && !f.datalossNoted.IsZero() {
		f.datalossNoted = time.Time{}
		p.active[a.Fingerprint] = f
	}
	if !ok || f.resolvedAt.IsZero() {
		return "", false
	}
	f.resolvedAt, f.restored = time.Time{}, nil
	p.active[a.Fingerprint] = f
	return f.issue, true
}

// pendingClose is one ticket whose grace window has elapsed.
type pendingClose struct {
	fingerprint string
	issue       IssueKey
	resolvedAt  time.Time
	restored    *restoredClose
}

// elapsed reports whether a tracked firing's close is due.
func (p *Pipeline) elapsed(f firing, now time.Time) bool {
	if f.issue == "" || f.resolvedAt.IsZero() || now.Sub(f.resolvedAt) < p.closeGrace {
		return false
	}
	return f.restored == nil || !now.Before(f.restored.notBefore)
}

// dueCloses snapshots the tickets whose grace window has elapsed. The Jira
// calls that follow run outside the lock, so a webhook arriving mid-sweep is
// never blocked behind them.
func (p *Pipeline) dueCloses() []pendingClose {
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	var due []pendingClose
	for fp, f := range p.active {
		if !p.elapsed(f, now) {
			continue
		}
		due = append(due, pendingClose{fingerprint: fp, issue: f.issue, resolvedAt: f.resolvedAt, restored: f.restored})
	}
	return due
}

// stillPending reports whether the pending close a sweep snapshotted is still
// the current one. Read immediately before the close goes out, it shrinks the
// window in which a re-fire cannot stop it to the duration of the Jira call
// itself.
func (p *Pipeline) stillPending(fingerprint string, resolvedAt time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	f, ok := p.active[fingerprint]
	return ok && f.resolvedAt.Equal(resolvedAt)
}

// clearPendingClose drops the tracked firing after its close landed. It
// reports false when the entry no longer carries that resolve time — a re-fire
// beat the close — in which case the ticket is Done while its alert is firing
// and has to be put back. An entry that is simply gone reports true: another
// sweep already finished the job.
func (p *Pipeline) clearPendingClose(fingerprint string, resolvedAt time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	f, ok := p.active[fingerprint]
	if !ok {
		return true
	}
	if !f.resolvedAt.Equal(resolvedAt) {
		return false
	}
	delete(p.active, fingerprint)
	return true
}

// dueClose returns one fingerprint's elapsed pending close, if it has one.
func (p *Pipeline) dueClose(fingerprint string) (pendingClose, bool) {
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	f, ok := p.active[fingerprint]
	if !ok || !p.elapsed(f, now) {
		return pendingClose{}, false
	}
	return pendingClose{fingerprint: fingerprint, issue: f.issue, resolvedAt: f.resolvedAt, restored: f.restored}, true
}

// SweepResolved closes every ticket whose alert has stayed resolved for the
// grace period. It is driven by a periodic sweep rather than by per-ticket
// timers, so a pending close is judged against the state at the time it is due.
func (p *Pipeline) SweepResolved(ctx context.Context) {
	p.sweepMu.Lock()
	defer p.sweepMu.Unlock()
	for _, due := range p.dueCloses() {
		// Each ticket costs at least one Jira round-trip; without this a
		// shutdown or an expired deadline still walks the whole table.
		if err := ctx.Err(); err != nil {
			p.log.Info("sweep stopped before finishing", "err", err)
			return
		}
		p.closeIfStillDue(ctx, due)
	}
}

// sweepOne evaluates a single fingerprint's pending close, for the resolve
// notification that may have just made it due. It gives up rather than waiting
// on a sweep already in progress: this runs on a dispatcher worker, of which
// there are four, and blocking them behind a slow Jira is what turns a Jira
// outage into refused alerts. Anything skipped here is picked up by the ticker.
func (p *Pipeline) sweepOne(ctx context.Context, fingerprint string) {
	if !p.sweepMu.TryLock() {
		return
	}
	defer p.sweepMu.Unlock()
	if due, ok := p.dueClose(fingerprint); ok {
		p.closeIfStillDue(ctx, due)
	}
}

// closeIfStillDue commits one pending close. Callers hold sweepMu.
func (p *Pipeline) closeIfStillDue(ctx context.Context, due pendingClose) {
	log := p.log.With("fingerprint", due.fingerprint, "issue", due.issue, "resolved_at", due.resolvedAt)
	open, err := p.jira.IsOpen(ctx, due.issue)
	switch {
	case err != nil:
		// Leave the pending close in place: the next sweep retries it.
		log.Error("pending close: ticket state unreadable", "err", err)
		return
	case !open:
		log.Info("pending close dropped: ticket is already closed")
		p.clearPendingClose(due.fingerprint, due.resolvedAt)
		return
	}
	if p.othersFiring(due) {
		// Each fingerprint's own resolve schedules its own close, so the last
		// one to clear is the one that closes the ticket.
		log.Info("pending close deferred: other alerts on this ticket are still firing")
		return
	}
	if due.restored != nil && !p.restoredStillWanted(ctx, log, due) {
		return
	}
	// Re-read after the status round-trip: a re-fire during it has cancelled
	// this close, and the snapshot is the only thing still claiming the alert
	// is resolved.
	if !p.stillPending(due.fingerprint, due.resolvedAt) {
		log.Info("pending close abandoned: the alert re-fired while it was being closed")
		return
	}

	cerr := p.jira.Close(ctx, due.issue, due.resolvedAt)
	switch {
	case cerr == nil:
	case errors.Is(cerr, ErrClosedWithoutNote):
		// The transition landed and only the explanation did not. Retrying
		// would re-transition a Done ticket, so this counts as closed — but
		// the ticket now says nothing about why, which needs a human.
		log.Error("ticket closed but its closing comment did not post", "err", cerr)
	default:
		log.Error("pending close failed; will retry", "err", cerr)
		return
	}
	if !p.clearPendingClose(due.fingerprint, due.resolvedAt) {
		// The alert re-fired while the close was in flight. The ticket is Done
		// for a firing alert; nothing else will notice, because the re-fire's
		// own path already ran. This is not an auto-close — the ticket ends up
		// open again — so it is counted as a reopen instead.
		log.Info("close raced a re-fire; reopening the ticket")
		if rerr := p.jira.Reopen(ctx, due.issue); rerr != nil {
			p.counters.ticketReopensFailed.Add(1)
			log.Error("reopening a ticket closed against a firing alert failed", "err", rerr)
			return
		}
		p.counters.ticketReopens.Add(1)
		return
	}
	p.counters.ticketsAutoClosed.Add(1)
	log.Info("alert stayed resolved for the grace period; ticket closed", "grace", p.closeGrace.String())
}

// handleResolved records the resolve on the ticket and schedules its close.
//
// The per-alert context is often already spent by the time an alert reaches
// the pipeline, and a dropped resolve is invisible: the ticket simply never
// closes. So the Jira work here runs on a detached, bounded context, the same
// way the Holmes failure notice does.
func (p *Pipeline) handleResolved(ctx context.Context, a Alert) error {
	log := p.log.With("fingerprint", a.Fingerprint, "alert", a.Name())
	p.outage.untold(unfiledSubject(a))
	if p.holdResolve(a) {
		log.Info("alert resolved while being investigated; applying it when the investigation ends")
		return nil
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), resolveHandlingTimeout)
	defer cancel()

	if p.dataloss.isDataLoss(a) {
		return p.handleDatalossResolved(rctx, a)
	}

	issue, at, first := p.markResolved(a)
	if issue == "" {
		// Nothing tracked here: either this process never filed the ticket, or
		// it restarted since. The ticket outlives the process, so ask Jira.
		found, err := p.jira.FindOpenByFingerprint(rctx, a)
		switch {
		case err != nil:
			log.Error("resolve: fingerprint lookup failed; ticket left open", "err", err)
			return nil
		case found == "":
			log.Info("resolve notification for an alert with no open ticket; nothing to close")
			return nil
		}
		if issue, at, first = p.adoptResolved(a, found); issue == "" {
			p.counters.fingerprintsUntracked.Add(1)
			log.Warn("resolve: fingerprint tracking is full; ticket left open", "issue", found)
			return nil
		}
		log.Info("resolve: adopted an existing ticket for an untracked fingerprint", "issue", issue)
	}

	if first {
		if err := p.jira.NoteResolved(rctx, issue, at); err != nil {
			log.Error("resolve note failed", "issue", issue, "err", err)
		}
		// The investigation was announced in Discord; its resolution is the
		// other half of that story and nothing else tells it.
		if derr := p.discord.Notify(rctx, a, Analysis{RootCause: resolveNotice(issue, at, p.closeGrace), Post: &Post{AllClear: true, At: at}}, issue, nil, nil); derr != nil {
			log.Error("discord resolve notice failed", "issue", issue, "err", derr)
		}
		log.Info("alert resolved; ticket close pending",
			"issue", issue, "resolved_at", at, "grace", p.closeGrace.String())
	}
	p.sweepOne(rctx, a.Fingerprint)
	return nil
}

// handleDatalossResolved records the resolve and leaves the ticket open. The
// alert clearing means its evidence window has passed, not that the data is
// back, so no close is ever scheduled.
func (p *Pipeline) handleDatalossResolved(ctx context.Context, a Alert) error {
	log := p.log.With("fingerprint", a.Fingerprint, "alert", a.Name())
	issue, at, first := p.noteDatalossResolve(a)
	if issue == "" {
		found, err := p.jira.FindOpenByFingerprint(ctx, a)
		switch {
		case err != nil:
			log.Error("data-loss resolve: fingerprint lookup failed; ticket left open", "err", err)
			return nil
		case found == "":
			log.Info("data-loss resolve for an alert with no open ticket; nothing to note")
			return nil
		}
		issue, at, first = found, p.resolveTime(a), true
		p.adoptDatalossResolve(a, found, at)
	}
	if !first {
		return nil
	}
	if err := p.jira.NoteDataLossResolved(ctx, issue, at); err != nil {
		log.Error("data-loss resolve note failed", "issue", issue, "err", err)
	}
	if derr := p.discord.Notify(ctx, a, Analysis{RootCause: datalossResolveNotice(issue, stamp(at)), Post: &Post{DataLoss: true, At: at}}, issue, nil, nil); derr != nil {
		log.Error("discord data-loss resolve notice failed", "issue", issue, "err", derr)
	}
	p.counters.datalossKeptOpen.Add(1)
	log.Warn("data-loss alert resolved; ticket kept open for human confirmation", "issue", issue, "resolved_at", at)
	return nil
}

// noteDatalossResolve stamps the resolve on a tracked firing and reports
// whether this notification is the first for it.
func (p *Pipeline) noteDatalossResolve(a Alert) (IssueKey, time.Time, bool) {
	if a.Fingerprint == "" {
		return "", time.Time{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	f, ok := p.active[a.Fingerprint]
	if !ok || f.issue == "" {
		return "", time.Time{}, false
	}
	if !f.datalossNoted.IsZero() {
		return f.issue, f.datalossNoted, false
	}
	f.datalossNoted = p.resolveTime(a)
	p.active[a.Fingerprint] = f
	return f.issue, f.datalossNoted, true
}

func (p *Pipeline) adoptDatalossResolve(a Alert, issue IssueKey, at time.Time) {
	if a.Fingerprint == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, known := p.active[a.Fingerprint]; !known && len(p.active) >= maxTrackedFirings {
		return
	}
	p.active[a.Fingerprint] = firing{startsAt: a.StartsAt, issue: issue, datalossNoted: at}
}

func resolveNotice(issue IssueKey, at time.Time, grace time.Duration) string {
	return fmt.Sprintf("✅ Resolved at %s. %s closes automatically after %s unless the alert fires again.",
		at.UTC().Format(time.RFC3339), issue, grace.String())
}

// Handle runs one alert through the pipeline. Each output is independent: a
// failure is logged with the fingerprint and never suppresses later outputs.
func (p *Pipeline) Handle(ctx context.Context, a Alert) error {
	if a.Status == statusResolved {
		return p.handleResolved(ctx, a)
	}
	log := p.log.With("fingerprint", a.Fingerprint, "alert", a.Name())
	defer p.beginInvestigation(a)(ctx)

	// A condition that fires again inside the grace window was never fixed.
	// The withdrawal happens before the investigation, not after it: an
	// investigation runs for minutes and a sweep in the middle of one would
	// otherwise close the ticket it is about to write to.
	if issue, cancelled := p.cancelPendingClose(a); cancelled {
		log.Info("alert re-fired inside the close grace period; pending close cancelled", "issue", issue)
	}
	for _, s := range a.Siblings {
		p.cancelPendingClose(s)
	}

	// Alertmanager re-notifies a still-firing alert every repeat_interval.
	// Re-running the investigation produces the same analysis at full LLM
	// cost, so a repeat of a firing episode this process already investigated
	// is recorded on the existing ticket instead.
	var growth string
	// closed is the ticket found closed under a's repeat.
	var closed IssueKey
	switch f, ok := p.repeatOf(a); {
	case !ok:
	case f.failed:
		// Never investigated successfully, so not a repeat of anything.
		if p.grewSince(a, f) {
			next, _ := p.dataloss.value(a)
			growth = growthNote(f.value, next)
			p.counters.datalossGrowth.Add(1)
		}
	default:
		open, err := p.jira.IsOpen(ctx, f.issue)
		switch {
		case err != nil:
			// Unknown ticket state is not a reason to skip work.
			log.Error("refire ticket check failed; investigating", "issue", f.issue, "err", err)
		case open && p.grewSince(a, f):
			// A data-loss value that grew is a new fact, not a repeat. Fall
			// through to a full investigation; the note rides on its output.
			next, _ := p.dataloss.value(a)
			growth = growthNote(f.value, next)
			p.counters.datalossGrowth.Add(1)
			log.Warn("data-loss value grew; re-investigating", "issue", f.issue, "from", f.value, "to", next)
		case open:
			n, tracked := p.countRepeat(a)
			if !tracked {
				// A sweep forgot this fingerprint between the check above and
				// here, so nothing is left to hang the skip on: treat it as
				// new work rather than record a repeat of nothing.
				log.Info("refire lost its tracked ticket mid-check; investigating", "issue", f.issue)
				break
			}
			if nerr := p.jira.NoteRefire(ctx, f.issue, n); nerr != nil {
				log.Error("refire note failed", "issue", f.issue, "err", nerr)
			}
			p.recordInstances(ctx, log, a, instances(a), f.issue)
			p.trackSiblings(a, f.issue, true)
			p.counters.repeatsSkipped.Add(1)
			log.Info("alert still firing with an open ticket; skipping investigation",
				"issue", f.issue, "repeat", n)
			return nil
		default:
			// Closed since we filed it: a refire is new work again.
			p.forget(a)
			closed = f.issue
		}
	}
	p.counters.investigationsRun.Add(1)

	an, err := p.holmes.Investigate(ctx, a)
	if err != nil {
		p.counters.investigationsFailed.Add(1)
		log.Error("holmes investigation failed", "err", err)
		p.handleFailure(ctx, a, growth, err)
		return err
	}
	p.counters.investigationsOK.Add(1)
	p.announceRecovery(ctx)

	// Structured patch is best-effort; nil is the common case.
	evidence := an
	if growth != "" {
		evidence.RootCause = growth + "\n\n" + evidence.RootCause
	}
	var patch *Patch
	if pt, perr := p.patch.Generate(ctx, evidence); perr != nil {
		log.Error("patch generation failed", "err", perr)
	} else {
		patch = pt
	}
	// Added after the patch step, which reads the investigator's findings only.
	if note := actionNote(a); note != "" {
		an.RootCause = note + "\n\n" + an.RootCause
	}
	if growth != "" {
		an.RootCause = growth + "\n\n" + an.RootCause
	}

	// failed is a ticket that is there but did not take the report. Only the
	// post names it: tracking it would turn the next notification into a repeat.
	var issue, failed IssueKey
	var unsaved bool
	if k, jerr := p.jira.Upsert(ctx, a, an); jerr != nil {
		p.counters.jiraUpsertFailures.Add(1)
		log.Error("jira upsert failed", "err", jerr)
		// The log is now the report's only copy.
		failed, unsaved = k, k != ""
		log.Warn("report not saved to Jira; full report follows", "report", an.RootCause)
		p.recordUnfiled(ctx, log, a, closed)
	} else {
		issue = k
		p.outage.analysed(k)
		if c, ok := p.jira.(interface{ ReportUnsaved(IssueKey) bool }); ok && c.ReportUnsaved(k) {
			unsaved = true
			log.Warn("report not saved to Jira; full report follows", "issue", k, "report", an.RootCause)
		}
		p.outage.untold(unfiledSubject(a))
		// A new ticket describes its alert; one already tracked has to be told
		// which instances are new to it.
		if p.tracksTicket(issue) {
			p.recordInstances(ctx, log, a, joining(a, issue, closed), issue)
		}
		p.remember(a, issue, false)
		p.trackSiblings(a, issue, false)
	}

	var prLink *PRLink
	var existing PRLink
	var exists bool
	if patch != nil {
		switch link, gerr := p.github.OpenPR(ctx, *patch, issue); {
		case gerr == nil:
			prLink = &link
		case errors.Is(gerr, ErrRepoNotAllowed):
			// Not a transport hiccup: a complete remediation was produced and
			// then thrown away because it addressed the wrong repository. It
			// gets its own message and the proposed repo as a field so a run of
			// them is greppable and countable, rather than reading as one more
			// flaky GitHub call.
			p.counters.reposRejected.Add(1)
			log.Error("remediation discarded: proposed repository is not allowlisted",
				"proposed_repo", patch.Repo, "file_path", patch.FilePath, "issue", issue, "err", gerr)
		case errors.Is(gerr, ErrPathNotAllowed), errors.Is(gerr, ErrPathDenied):
			// Same shape as the repo refusal: a complete patch aimed at a
			// file the GitOps controller does not read, does not exist, or is
			// a known exception to the allowlist (a dormant release that an
			// allow glob matches anyway). Counted together — both mean the
			// same thing to an operator, a proposal that could never take
			// effect — separately from repo rejections and flaky GitHub
			// calls, so a model that keeps inventing layouts shows up as a
			// trend.
			p.counters.pathsRejected.Add(1)
			log.Error("remediation discarded: proposed file is not a watched, existing manifest",
				"proposed_repo", patch.Repo, "file_path", patch.FilePath, "issue", issue, "err", gerr)
		case errors.Is(gerr, ErrContentRefused):
			// The file was the right kind of place and the change itself was
			// the defect: a Secret manifest or a placeholder credential. No
			// better path exists for it, so it is counted apart from path
			// refusals — a nonzero rate means the model is still reaching for
			// committed secrets and the prompt has drifted.
			p.counters.contentRejected.Add(1)
			log.Error("remediation discarded: patch content is refused outright",
				"proposed_repo", patch.Repo, "file_path", patch.FilePath, "issue", issue, "err", gerr)
		case errors.Is(gerr, ErrUnverified):
			// A proposal that could not quote a live read showing the defect.
			// Counted on its own because it is the signal that separates a
			// quiet arm from one fixing conditions it never observed.
			p.counters.unverifiedRejected.Add(1)
			log.Error("remediation discarded: asserted defect has no live-state verification",
				"proposed_repo", patch.Repo, "file_path", patch.FilePath, "issue", issue,
				"live_reads", len(patch.Evidence), "err", gerr)
		case errors.Is(gerr, ErrBranchExists):
			// A PR for this ticket already carries an earlier proposal; this
			// one is dropped rather than pushed onto it. Not an error state:
			// the ticket is already in review.
			existing, exists = link, true
			p.counters.branchesSkipped.Add(1)
			log.Info("remediation skipped: a PR branch for this ticket already exists",
				"proposed_repo", patch.Repo, "file_path", patch.FilePath, "issue", issue)
		case errors.Is(gerr, ErrBranchOrphaned):
			// The branch exists but no PR was ever opened from it: an earlier
			// run's commit, if the PUT got that far, is sitting on a branch
			// nobody has been asked to review. This is not the quiet "already
			// in review" skip above — it needs a human to go look, so it gets
			// its own counter rather than branchesSkipped, which is expected
			// to tick on ordinary refires and would hide this.
			p.counters.branchesOrphaned.Add(1)
			log.Error("remediation branch exists with no pull request; a previous run likely failed after creating it",
				"proposed_repo", patch.Repo, "file_path", patch.FilePath, "issue", issue, "err", gerr)
		default:
			log.Error("github pr failed", "err", gerr)
		}
		if prLink == nil {
			p.keepProposal(ctx, log, issue, unsaved, patch, existing, exists)
		}
	}

	msg := an
	msg.Post = &Post{Short: an.Short, Growth: growth, Ended: p.endedMeanwhile(a), Lost: p.dataloss.isDataLoss(a), Unsaved: unsaved, HasReport: true}
	if derr := p.discord.Notify(ctx, a, msg, cmp.Or(issue, failed), prLink, patch); derr != nil {
		log.Error("discord notify failed", "err", derr)
	}
	return nil
}

// keepProposal puts a patch that did not become a pull request where a person
// can still read it: the ticket, or the log when there is none. When the ticket
// already has a pull request, the ticket names that one instead.
func (p *Pipeline) keepProposal(ctx context.Context, log *slog.Logger, issue IssueKey, unsaved bool, patch *Patch, existing PRLink, exists bool) {
	text := fmt.Sprintf("A proposed fix was not opened as a pull request.\nRationale: %s\nConfidence: %.2f", patch.Rationale, patch.Confidence)
	if exists {
		// The same words every time, so that the comment is written once.
		text = "A pull request was already opened for this ticket"
		if existing != "" {
			text += ": " + string(existing)
		} else {
			text += "."
		}
		text += "\nThe new proposal was not added to it."
		log.Info("proposal not added to the existing pull request", "issue", issue, "rationale", patch.Rationale, "confidence", patch.Confidence)
	}
	if issue != "" && !unsaved {
		if n, ok := p.jira.(interface {
			NoteProposal(context.Context, IssueKey, string) error
		}); ok {
			if err := n.NoteProposal(ctx, issue, text); err != nil {
				log.Error("proposal not saved to Jira", "issue", issue, "err", err)
				log.Warn("proposal not saved to Jira", "rationale", patch.Rationale, "confidence", patch.Confidence)
			}
			return
		}
	}
	log.Warn("proposal not opened as a pull request", "rationale", patch.Rationale, "confidence", patch.Confidence)
}
