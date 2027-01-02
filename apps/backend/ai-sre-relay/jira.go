package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// maxTrackedDedupKeys bounds known the same way pipeline.go's maxTrackedFirings
// bounds active. Beyond it, new dedup keys are simply not remembered
// in-process and fall back to the label search below on the next Upsert —
// the memory ceiling matters more than caching every possible dedup key.
const maxTrackedDedupKeys = 1024

// Repeat and regroup comments restate what the ticket already says, yet one
// ticket receives one per fingerprint per notification: a 15-alert group
// re-notified every repeat_interval posted 15 comments each time until Jira
// refused further ones at its per-issue limit. Boilerplate notes are therefore
// rate limited and every comment counts toward a per-ticket ceiling, while an
// analysis that differs from the last one posted is always worth posting.
// Lifecycle comments (resolved, closed, reopened) are not limited.
const (
	// noisyCommentInterval is the minimum gap between two boilerplate notes
	// ("still firing", regroup) on one ticket.
	noisyCommentInterval = 6 * time.Hour
	// maxNoisyCommentsPerTicket is a ceiling far under Jira's 5000-comment
	// limit, leaving room for lifecycle comments and human discussion.
	maxNoisyCommentsPerTicket = 200
)

// noisyState is what the relay remembers of the repeat/regroup comments it
// has posted on one ticket.
type noisyState struct {
	lastNote time.Time // last boilerplate note
	analysis [sha256.Size]byte
	hasAn    bool
	count    int
	// failed is set while the ticket already says its investigation failed.
	failed bool
	// proposal is the last note about a proposed fix.
	proposal [sha256.Size]byte
	// unsaved is set while the ceiling keeps the latest analysis off the ticket.
	unsaved bool
	// used orders eviction when the table is full.
	used time.Time
}

// defaultDoneStatus is the status name a close aims for before falling back to
// any Done-category transition.
const defaultDoneStatus = "Done"

type JiraClient struct {
	baseURL    string
	email      string
	token      string
	projectKey string
	issueType  string
	// doneStatus names the status a close aims for. Workflows commonly expose
	// several Done-category transitions — Done, Won't Do, Duplicate — and
	// picking whichever comes first mislabels why the work ended.
	doneStatus string
	hc         *http.Client

	// mu serializes upserts and guards known. Jira offers no unique-constraint
	// primitive and its JQL index is eventually consistent — a search issued
	// right after a create can miss the fresh issue — so the correctness of
	// the search-then-create sequence depends on upserts running one at a time
	// with their results remembered in-process.
	mu    sync.Mutex
	known map[string]IssueKey // dedup label -> issue key created or matched by this process

	// noisy bounds repeat/regroup comments per ticket; guarded by mu. State is
	// in-process, so a restart resets it, but the interval still caps the rate.
	noisy      map[IssueKey]noisyState
	dataloss   datalossPolicy
	tenants    tenantLookup          // nil files tickets unmarked
	escalated  map[IssueKey]struct{} // tickets already raised to data-loss priority; guarded by mu
	now        func() time.Time
	suppressed *atomic.Int64

	failureRecords map[string]time.Time
}

type jiraOption func(*JiraClient)

func withDoneStatus(name string) jiraOption {
	return func(j *JiraClient) {
		if name != "" {
			j.doneStatus = name
		}
	}
}

// withDatalossPolicy sets which alerts are data-loss alerts, whose tickets are
// raised to High and labelled for a human.
func withDatalossPolicy(p datalossPolicy) jiraOption {
	return func(j *JiraClient) { j.dataloss = p }
}

// withJiraTenants marks each new ticket with its alert's tenant.
func withJiraTenants(t tenantLookup) jiraOption {
	return func(j *JiraClient) { j.tenants = t }
}

// countSuppressedWith routes the count of withheld comments to a metric.
func (j *JiraClient) countSuppressedWith(c *atomic.Int64) { j.suppressed = c }

func NewJiraClient(baseURL, email, token, projectKey, issueType string, hc *http.Client, opts ...jiraOption) *JiraClient {
	if hc == nil {
		hc = http.DefaultClient
	}
	j := &JiraClient{
		baseURL: baseURL, email: email, token: token,
		projectKey: projectKey, issueType: issueType, doneStatus: defaultDoneStatus, hc: hc,
		known: map[string]IssueKey{},
		noisy: map[IssueKey]noisyState{},
		now:   time.Now,

		dataloss:  defaultDatalossPolicy(),
		escalated: map[IssueKey]struct{}{},
	}
	for _, opt := range opts {
		opt(j)
	}
	return j
}

func (j *JiraClient) label(a Alert) string { return "amfp-" + a.Fingerprint }

// rememberKnown records a dedup key -> issue mapping, bounded like
// Pipeline.remember: once the cap is hit, new keys are simply not tracked.
// Callers always hold mu already (Upsert holds it for its whole body), so
// this does not lock itself.
func (j *JiraClient) rememberKnown(key string, issue IssueKey) {
	if _, known := j.known[key]; !known && len(j.known) >= maxTrackedDedupKeys {
		return
	}
	j.known[key] = issue
}

// alertLabel keys dedup at alert-name granularity. Alertmanager fingerprints
// hash the full labelset, so one incident commonly fans out into several
// fingerprints of the same alertname (e.g. TargetDown once per job); a
// fingerprint-only key then files a sibling ticket per labelset. An open
// ticket for the same alertname absorbs those refires as comments instead.
func (j *JiraClient) alertLabel(a Alert) string {
	name := strings.ToLower(strings.TrimSpace(a.Name()))
	if name == "" {
		return ""
	}
	return "amalert-" + strings.ReplaceAll(name, " ", "-")
}

func (j *JiraClient) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var r *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	} else {
		r = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, j.baseURL+path, r)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(j.email, j.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return j.hc.Do(req)
}

// Upsert routes the alert to exactly one issue, in strength order:
//
//  1. an issue already known for this fingerprint (in-process memory first,
//     then a label search) — commented on, reopened first if Done;
//  2. an open issue for the same alertname under a different fingerprint —
//     commented on, so one incident fanning out across labelsets stays on one
//     ticket. Done issues are excluded here: a re-fire under a new labelset
//     after the incident was closed is new work;
//  3. otherwise a fresh issue carrying both dedup labels.
//
// Alertmanager fingerprints are stable per labelset, so the same underlying
// condition re-firing after a human closed the ticket means "resolved for
// now", not "never contact again": a Done fingerprint match is reopened
// rather than duplicated.
//
// An error comes with the key when the alert's ticket is known and only the
// read or write on it failed. Only a message to a person may use that key.
func (j *JiraClient) Upsert(ctx context.Context, a Alert, an Analysis) (IssueKey, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	key, err := j.upsertLocked(ctx, a, an)
	if err == nil && key != "" && j.dataloss.isDataLoss(a) {
		j.escalateDataLoss(ctx, key)
	}
	return key, err
}

func (j *JiraClient) upsertLocked(ctx context.Context, a Alert, an Analysis) (IssueKey, error) {

	if key, ok := j.known[j.label(a)]; ok {
		done, err := j.isDone(ctx, key)
		if err != nil {
			return key, err
		}
		return j.updateIssue(ctx, key, a, an, done)
	}
	hit, err := j.fingerprintHit(ctx, a)
	if err != nil {
		return "", err
	}
	if hit != nil {
		key := IssueKey(hit.Key)
		j.rememberKnown(j.label(a), key)
		return j.updateIssue(ctx, key, a, an, hit.done())
	}

	if al := j.alertLabel(a); al != "" {
		if key, ok := j.known[al]; ok {
			done, err := j.isDone(ctx, key)
			if err != nil {
				return "", err
			}
			if !done {
				return j.groupInto(ctx, key, a, an)
			}
			// Closed since it was cached; forget it so this path converges
			// with the open-only remote search below.
			delete(j.known, al)
		}
		hit, err := j.searchOne(ctx, fmt.Sprintf(`project = %s AND labels = %q AND statusCategory != Done ORDER BY created DESC`, j.projectKey, al))
		if err != nil {
			return "", err
		}
		if hit != nil {
			key := IssueKey(hit.Key)
			j.rememberKnown(al, key)
			return j.groupInto(ctx, key, a, an)
		}
	}

	key, err := j.create(ctx, a, an)
	if err != nil {
		return "", err
	}
	j.rememberKnown(j.label(a), key)
	if al := j.alertLabel(a); al != "" {
		j.rememberKnown(al, key)
	}
	j.track(key, noisyState{failed: an.Failed})
	if an.Failed {
		j.rememberFailures(key, listed(a))
	}
	return key, nil
}

type searchHit struct {
	Key            string
	StatusCategory string
}

func (h *searchHit) done() bool { return h.StatusCategory == "done" }

// searchOne returns the most recent matching issue, or nil when none match.
func (j *JiraClient) searchOne(ctx context.Context, jql string) (*searchHit, error) {
	// /rest/api/3/search was removed by Atlassian in 2025; its /search/jql
	// replacement returns bare issue IDs unless fields are requested. status
	// is requested too so we can tell a Done match from an open one without
	// a second round-trip; ORDER BY pins the answer to the most recently
	// created issue. Two are fetched to use one: a second match means the
	// dedup label is on more than one ticket, which is worth saying out loud
	// because from then on the choice between them is just ordering.
	resp, err := j.do(ctx, http.MethodGet, "/rest/api/3/search/jql?fields=key,status&maxResults=2&jql="+url.QueryEscape(jql), nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	// A non-2xx search response (auth failure, rate-limit, server error) returns
	// a JSON error body that decodes fine with Issues == nil, which would
	// incorrectly pass the dedup check and create a duplicate issue. Fail-safe:
	// surface the error instead.
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("jira search: status %d", resp.StatusCode)
	}
	var search struct {
		Issues []struct {
			Key    string `json:"key"`
			Fields struct {
				Status struct {
					StatusCategory struct {
						Key string `json:"key"`
					} `json:"statusCategory"`
				} `json:"status"`
			} `json:"fields"`
		} `json:"issues"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&search); err != nil {
		return nil, err
	}
	if len(search.Issues) == 0 {
		return nil, nil
	}
	if len(search.Issues) > 1 {
		slog.Warn("jira search matched more than one issue; using the most recent",
			"jql", jql, "using", search.Issues[0].Key, "also", search.Issues[1].Key)
	}
	return &searchHit{Key: search.Issues[0].Key, StatusCategory: search.Issues[0].Fields.Status.StatusCategory.Key}, nil
}

// isDone reads the issue status directly by key — unlike a JQL search this is
// strongly consistent, so it is safe immediately after a create.
func (j *JiraClient) isDone(ctx context.Context, key IssueKey) (bool, error) {
	resp, err := j.do(ctx, http.MethodGet, fmt.Sprintf("/rest/api/3/issue/%s?fields=status", key), nil)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return false, fmt.Errorf("jira issue status: status %d", resp.StatusCode)
	}
	var out struct {
		Fields struct {
			Status struct {
				StatusCategory struct {
					Key string `json:"key"`
				} `json:"statusCategory"`
			} `json:"status"`
		} `json:"fields"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return false, err
	}
	return out.Fields.Status.StatusCategory.Key == "done", nil
}

func (j *JiraClient) updateIssue(ctx context.Context, key IssueKey, a Alert, an Analysis, done bool) (IssueKey, error) {
	var header string
	if done {
		if err := j.reopen(ctx, key); err != nil {
			return key, err
		}
		// What the closed ticket carried does not count towards the reopened
		// one, even if the reopening comment fails and is retried.
		j.forgetFailures(key)
		// A reopen is a lifecycle event and always explains itself.
		header = "🔁 Alert re-fired after this ticket was closed; reopening.\n\n"
	}
	_, err := j.comment(ctx, key, a, header, an, done)
	return key, err
}

// IsOpen reports whether an issue is still actionable. It reads the issue
// directly by key, which is strongly consistent, so a human closing a ticket
// takes effect on the very next refire.
func (j *JiraClient) IsOpen(ctx context.Context, key IssueKey) (bool, error) {
	done, err := j.isDone(ctx, key)
	if err != nil {
		return false, err
	}
	return !done, nil
}

// NoteRefire records a repeat notification that was deliberately not
// investigated, so the skip is auditable from the ticket alone.
func (j *JiraClient) NoteRefire(ctx context.Context, key IssueKey, count int) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	_, err := j.commentNote(ctx, key, fmt.Sprintf(
		"🔁 Still firing — repeat notification %d. Investigation skipped: the alert has not resolved since the analysis above, so re-running it would restate the same root cause.", count))
	return err
}

// NoteResolved records that Alertmanager reported the alert resolved, so the
// pending close is visible on the ticket before it happens.
func (j *JiraClient) NoteResolved(ctx context.Context, key IssueKey, resolvedAt time.Time) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	_, err := j.commentOn(ctx, key, resolveNotePrefix+stamp(resolvedAt)+resolveNoteSuffix)
	return err
}

// NoteDataLossResolved records that a data-loss alert cleared. The ticket is
// left open on purpose: the alert resolving only means its evidence window
// passed, and only a human can confirm the data was restored.
func (j *JiraClient) NoteDataLossResolved(ctx context.Context, key IssueKey, resolvedAt time.Time) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	_, err := j.commentOn(ctx, key, fmt.Sprintf(
		"⚠️ Alert resolved at %s; needs human confirmation that data was restored. This ticket will not be closed automatically and a human may close it once the data is confirmed restored.",
		stamp(resolvedAt)))
	return err
}

// escalateDataLoss raises a data-loss ticket to High and labels it for a
// human. It never lowers a priority already above High, and it is best effort:
// a project whose screens lack the priority field must not lose the labels
// (or the comment the upsert already posted), and a failed priority read must
// not mark the ticket escalated so the next upsert retries it. Once per ticket
// per process, so a human who deliberately changes the priority is not
// overruled on every re-fire. Callers hold mu.
func (j *JiraClient) escalateDataLoss(ctx context.Context, key IssueKey) {
	if _, done := j.escalated[key]; done {
		return
	}
	cur, err := j.priority(ctx, key)
	if err != nil {
		// Without the current priority, raising blindly could lower a
		// Highest/Critical ticket; label it now and retry escalation later.
		slog.Error("data-loss priority read failed; applying labels only", "issue", key, "err", err)
		status, perr := j.putEscalation(ctx, key, false)
		if perr != nil {
			slog.Error("data-loss labels failed", "issue", key, "err", perr)
		} else if status >= 300 {
			slog.Error("data-loss labels failed", "issue", key, "status", status)
		}
		return
	}
	raise := !strings.EqualFold(cur, "Highest") && !strings.EqualFold(cur, "Critical") && !strings.EqualFold(cur, datalossPriority)
	status, err := j.putEscalation(ctx, key, raise)
	if err == nil && status == http.StatusBadRequest && raise {
		// Jira rejects the whole PUT when the project's screen lacks the
		// priority field; the labels still have to land so a human sees it.
		// Other failures are transient and leave the priority to be retried.
		slog.Error("data-loss priority rejected; applying labels only", "issue", key, "status", status)
		status, err = j.putEscalation(ctx, key, false)
	}
	if err != nil {
		slog.Error("data-loss escalation failed", "issue", key, "err", err)
		return
	}
	if status >= 300 {
		slog.Error("data-loss escalation failed", "issue", key, "status", status)
		return
	}
	if len(j.escalated) < maxTrackedDedupKeys {
		j.escalated[key] = struct{}{}
	}
}

// putEscalation adds the data-loss labels and, when raise is true, the High
// priority. It returns the response status so a rejected priority field can
// be retried without it; a transport error returns status 0.
func (j *JiraClient) putEscalation(ctx context.Context, key IssueKey, raise bool) (int, error) {
	body := map[string]any{
		"update": map[string]any{"labels": []any{
			map[string]string{"add": datalossLabel},
			map[string]string{"add": needsHumanLabel},
		}},
	}
	if raise {
		body["fields"] = map[string]any{
			"priority": map[string]string{"name": datalossPriority},
		}
	}
	resp, err := j.do(ctx, http.MethodPut, fmt.Sprintf("/rest/api/3/issue/%s", key), body)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, nil
}

// priority reads an issue's current priority name.
func (j *JiraClient) priority(ctx context.Context, key IssueKey) (string, error) {
	resp, err := j.do(ctx, http.MethodGet, fmt.Sprintf("/rest/api/3/issue/%s?fields=priority", key), nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("jira priority: status %d", resp.StatusCode)
	}
	var out struct {
		Fields struct {
			Priority struct {
				Name string `json:"name"`
			} `json:"priority"`
		} `json:"fields"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	return out.Fields.Priority.Name, nil
}

// ErrClosedWithoutNote reports a ticket that reached Done but whose closing
// comment did not post. The distinction matters to the caller: the close is
// finished and must not be retried, but nothing on the ticket says why it
// closed.
var ErrClosedWithoutNote = errors.New("ticket closed without its closing comment")

// Close transitions the issue to Done after its alert has stayed resolved,
// leaving the resolve time on the ticket so the close is auditable without
// cross-referencing Alertmanager.
//
// The transition goes first and the comment second, because the caller retries
// a failed close on every sweep: commenting first turns a workflow that cannot
// reach Done into a ticket collecting one closing comment per sweep, forever.
func (j *JiraClient) Close(ctx context.Context, key IssueKey, resolvedAt time.Time) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.transition(ctx, key, true); err != nil {
		return err
	}
	// A closed ticket takes no more repeat comments, so its state is dead
	// weight; a reopen starts a fresh budget.
	delete(j.noisy, key)
	j.forgetFailures(key)
	if _, err := j.commentOn(ctx, key, fmt.Sprintf(
		"🟢 Closed automatically: the alert resolved at %s and stayed resolved for the grace period. If it fires again this ticket is reopened.",
		stamp(resolvedAt))); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrClosedWithoutNote, key, err)
	}
	return nil
}

// Reopen returns a ticket to an open status after a close raced a re-fire, so
// a ticket is never left Done while its alert is firing.
func (j *JiraClient) Reopen(ctx context.Context, key IssueKey) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	// The close this undoes may never have landed, or a human may have
	// reopened it first. Moving an already-open ticket would push it to an
	// arbitrary status and comment about a reopen that did not happen.
	done, err := j.isDone(ctx, key)
	if err != nil {
		return err
	}
	if !done {
		return nil
	}
	if err := j.transition(ctx, key, false); err != nil {
		return err
	}
	_, cerr := j.commentOn(ctx, key,
		"🔁 Alert re-fired while this ticket was being closed automatically; reopening.")
	return cerr
}

// fingerprintHit is the one fingerprint-label search both the upsert and the
// resolve path use. It deliberately does not filter Done: the upsert has to
// see a closed ticket in order to reopen it. Filtering on one side only would
// let the two paths select different issues whenever a fingerprint has both a
// newer Done ticket and an older open one.
func (j *JiraClient) fingerprintHit(ctx context.Context, a Alert) (*searchHit, error) {
	return j.searchOne(ctx, fmt.Sprintf(`project = %s AND labels = %q ORDER BY created DESC`,
		j.projectKey, j.label(a)))
}

// FindOpenByFingerprint recovers the open ticket already filed for an alert's
// fingerprint. The relay's own tracking is in-process, so this is how a
// resolve arriving after a restart finds the ticket it belongs to. A Done
// match reports nothing: there is nothing left to close.
func (j *JiraClient) FindOpenByFingerprint(ctx context.Context, a Alert) (IssueKey, error) {
	if a.Fingerprint == "" {
		return "", nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	hit, err := j.fingerprintHit(ctx, a)
	if err != nil || hit == nil || hit.done() {
		return "", err
	}
	key := IssueKey(hit.Key)
	j.rememberKnown(j.label(a), key)
	return key, nil
}

// stamp renders a resolve time for a ticket comment. UTC, because the relay,
// Alertmanager and the reader are rarely in the same zone.
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func (j *JiraClient) groupInto(ctx context.Context, key IssueKey, a Alert, an Analysis) (IssueKey, error) {
	_, err := j.comment(ctx, key, a, "🔗 Same alert re-fired with a new fingerprint (different labelset); grouping into this open ticket.\n\n", an, false)
	return key, err
}

// withhold records a comment that was deliberately not posted. It is not an
// error: the ticket already records the condition, and failing would make the
// caller treat a healthy ticket as broken.
func (j *JiraClient) withhold(key IssueKey, reason string, posted int) (IssueKey, error) {
	if j.suppressed != nil {
		j.suppressed.Add(1)
	}
	slog.Info("repeat comment withheld", "issue", key, "reason", reason, "posted", posted)
	return key, nil
}

// commentNote posts a boilerplate note ("still firing") at most once per
// noisyCommentInterval per ticket and never past the ceiling. Callers hold mu.
func (j *JiraClient) commentNote(ctx context.Context, key IssueKey, text string) (IssueKey, error) {
	st := j.noisy[key]
	switch {
	case st.count >= maxNoisyCommentsPerTicket:
		return j.withhold(key, "ticket comment ceiling reached", st.count)
	case !st.lastNote.IsZero() && j.now().Sub(st.lastNote) < noisyCommentInterval:
		return j.withhold(key, "rate limited", st.count)
	}
	if _, err := j.commentOn(ctx, key, text); err != nil {
		return "", err
	}
	st.lastNote = j.now()
	st.count++
	j.track(key, st)
	return key, nil
}

// comment posts what an investigation produced: its analysis, or the fact that
// there is none. Callers hold mu.
func (j *JiraClient) comment(ctx context.Context, key IssueKey, a Alert, header string, an Analysis, force bool) (IssueKey, error) {
	if an.Failed {
		return j.commentFailure(ctx, key, a, header+an.RootCause, force || an.Noteworthy)
	}
	return j.commentAnalysis(ctx, key, header, an.RootCause, force)
}

// commentFailure records the instances of a failed alert that its ticket does
// not carry yet. Callers hold mu.
func (j *JiraClient) commentFailure(ctx context.Context, key IssueKey, a Alert, text string, force bool) (IssueKey, error) {
	missing := j.unrecorded(key, a)
	if !force && len(missing) == 0 {
		return j.withhold(key, "alert instance already recorded", j.noisy[key].count)
	}
	st := j.noisy[key]
	if !force && st.count >= maxNoisyCommentsPerTicket {
		return j.withhold(key, "ticket comment ceiling reached", st.count)
	}
	// The report already describes a; only the others need naming.
	var others []Alert
	written := []Alert{a}
	for _, m := range missing {
		if m.Fingerprint != a.Fingerprint {
			others = append(others, m)
		}
	}
	if len(others) > 0 {
		text += "\n\nAlso affected:\n" + instanceList(others, maxListedInstances, oneLine)
		written = append(written, others[:min(len(others), maxListedInstances)]...)
	}
	if _, err := j.commentOn(ctx, key, text); err != nil {
		return "", err
	}
	st.failed = true
	st.count++
	j.track(key, st)
	j.rememberFailures(key, written)
	return key, nil
}

// maxListedInstances keeps a wide batch inside Jira's text limit. Instances
// past it are listed by the next notification.
const maxListedInstances = 100

// maxInstanceRunes bounds one listed line, so a full list fits both Jira's and
// Discord's text limits however many labels the alerts carry.
const maxInstanceRunes = 200

// instances is every alert a stands for: itself and those collapsed into it.
func instances(a Alert) []Alert { return append([]Alert{a}, a.Siblings...) }

// listed is the instances a new ticket's description names.
func listed(a Alert) []Alert {
	return instances(a)[:1+min(len(a.Siblings), maxListedInstances)]
}

// namingLabels usually say which object an alert is about. The namespace leads
// because a ticket collects one alert name across namespaces.
var namingLabels = []string{"namespace", "pod", "statefulset", "deployment", "daemonset", "job_name", "persistentvolumeclaim", "instance"}

// unlistedLabels are shared by every instance collapsed together.
var unlistedLabels = []string{"alertname", "severity"}

// instanceList names each alert on a line of its own. render makes a line safe
// for where it is shown: labels hold whatever the alerting target put in them.
func instanceList(alerts []Alert, limit int, render func(string) string) string {
	var b strings.Builder
	for _, one := range alerts[:min(len(alerts), limit)] {
		line := "- Fingerprint " + one.Fingerprint
		// Start time and the naming labels go first, so that truncation only
		// drops the ones that rarely tell instances apart.
		if one.StartsAt != "" {
			line += ", started " + one.StartsAt
		}
		done := slices.Clone(unlistedLabels)
		for _, name := range append(slices.Clone(namingLabels), slices.Sorted(maps.Keys(one.Labels))...) {
			if v, ok := one.Labels[name]; ok && !slices.Contains(done, name) {
				line += ", " + name + " " + v
				done = append(done, name)
			}
		}
		b.WriteString("\n" + truncate(render(line), maxInstanceRunes))
	}
	if more := len(alerts) - limit; more > 0 {
		fmt.Fprintf(&b, "\n- and %d more", more)
	}
	return strings.TrimPrefix(b.String(), "\n")
}

// Unrecorded returns the instances of a that the ticket does not carry.
func (j *JiraClient) Unrecorded(key IssueKey, a Alert) []Alert {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.unrecorded(key, a)
}

func (j *JiraClient) unrecorded(key IssueKey, a Alert) []Alert {
	var missing []Alert
	for _, one := range instances(a) {
		if _, ok := j.failureRecords[failureRecordKey(key, one)]; !ok {
			missing = append(missing, one)
		}
	}
	return missing
}

// failureRecordKey includes the start time, so an alert that resolved and fired
// again is a new instance.
func failureRecordKey(key IssueKey, a Alert) string {
	return string(key) + "\x00" + a.Fingerprint + "\x00" + a.StartsAt
}

func (j *JiraClient) forgetFailures(key IssueKey) {
	for entry := range j.failureRecords {
		if strings.HasPrefix(entry, string(key)+"\x00") {
			delete(j.failureRecords, entry)
		}
	}
}

func (j *JiraClient) rememberFailures(key IssueKey, alerts []Alert) {
	if j.failureRecords == nil {
		j.failureRecords = make(map[string]time.Time)
	}
	for _, a := range alerts {
		entry := failureRecordKey(key, a)
		if _, ok := j.failureRecords[entry]; !ok && len(j.failureRecords) >= maxTrackedDedupKeys {
			var oldest string
			var oldestAt time.Time
			for k, used := range j.failureRecords {
				if oldest == "" || used.Before(oldestAt) {
					oldest, oldestAt = k, used
				}
			}
			delete(j.failureRecords, oldest)
		}
		j.failureRecords[entry] = j.now()
	}
}

// commentAnalysis posts a root-cause analysis under a header. An analysis that
// differs from the last one posted on the ticket is new information and is
// never rate limited; an identical one is withheld. Both stop at the ceiling,
// except force, which a reopen uses because it must explain itself. Callers
// hold mu.
func (j *JiraClient) commentAnalysis(ctx context.Context, key IssueKey, header, rootCause string, force bool) (IssueKey, error) {
	st := j.noisy[key]
	h := sha256.Sum256([]byte(rootCause))
	switch {
	case !force && st.count >= maxNoisyCommentsPerTicket:
		st.unsaved = !st.hasAn || st.analysis != h
		j.track(key, st)
		return j.withhold(key, "ticket comment ceiling reached", st.count)
	case !force && st.hasAn && st.analysis == h:
		st.failed = false
		j.track(key, st)
		return j.withhold(key, "analysis identical to the last one", st.count)
	}
	if st.failed && header == "" {
		header = "✅ Investigation succeeded after an earlier failure.\n\n"
	}
	if _, err := j.commentOn(ctx, key, header+rootCause); err != nil {
		return "", err
	}
	st.analysis, st.hasAn, st.failed, st.unsaved = h, true, false, false
	st.count++
	j.track(key, st)
	return key, nil
}

// NoteProposal writes a patch that did not become a pull request onto the ticket.
func (j *JiraClient) NoteProposal(ctx context.Context, key IssueKey, text string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	st := j.noisy[key]
	h := sha256.Sum256([]byte(text))
	var withheld string
	switch {
	case st.count >= maxNoisyCommentsPerTicket:
		withheld = "ticket comment ceiling reached"
	case st.proposal == h:
		withheld = "same note as the last one"
	}
	if withheld != "" {
		slog.Warn("proposal note withheld", "issue", key, "reason", withheld, "note", text)
		_, err := j.withhold(key, withheld, st.count)
		return err
	}
	if _, err := j.commentOn(ctx, key, text); err != nil {
		return err
	}
	st.proposal = h
	st.count++
	j.track(key, st)
	return nil
}

// ReportUnsaved reports whether the last analysis for key is not on the ticket
// because it is full.
func (j *JiraClient) ReportUnsaved(key IssueKey) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.noisy[key].unsaved
}

// track stores a ticket's comment state, evicting the least recently used
// ticket when the table is full. Evicting rather than refusing keeps a new
// ticket limited; the cost of an eviction is one extra comment on the evicted
// ticket the next time it is touched.
func (j *JiraClient) track(key IssueKey, st noisyState) {
	st.used = j.now()
	if _, ok := j.noisy[key]; !ok && len(j.noisy) >= maxTrackedDedupKeys {
		var oldest IssueKey
		var oldestAt time.Time
		for k, v := range j.noisy {
			if oldest == "" || v.used.Before(oldestAt) {
				oldest, oldestAt = k, v.used
			}
		}
		delete(j.noisy, oldest)
	}
	j.noisy[key] = st
}

func (j *JiraClient) commentOn(ctx context.Context, key IssueKey, text string) (IssueKey, error) {
	cResp, err := j.do(ctx, http.MethodPost, fmt.Sprintf("/rest/api/3/issue/%s/comment", key), adf(text))
	if err != nil {
		return "", err
	}
	defer cResp.Body.Close()
	if cResp.StatusCode >= 300 {
		return "", fmt.Errorf("jira comment: status %d", cResp.StatusCode)
	}
	return key, nil
}

func (j *JiraClient) create(ctx context.Context, a Alert, an Analysis) (IssueKey, error) {
	if an.Failed && len(a.Siblings) > 0 {
		an.RootCause += "\n\nAlso affected:\n" + instanceList(a.Siblings, maxListedInstances, oneLine)
	}
	labels := []string{j.label(a), "ai-sre"}
	if al := j.alertLabel(a); al != "" {
		labels = append(labels, al)
	}
	description := adfDoc(an.RootCause)
	if j.tenants != nil {
		if b, ok := j.tenants.TenantOf(a); ok {
			// Jira labels have no color, so the label makes a tenant's tickets
			// searchable and the first line of the description shows the color.
			labels = append(labels, "tenant-"+b.Name)
			description["content"] = append([]any{adfTenant(b)}, description["content"].([]any)...)
		}
	}
	create := map[string]any{
		"fields": map[string]any{
			"project":     map[string]string{"key": j.projectKey},
			"issuetype":   map[string]string{"name": j.issueType},
			"summary":     "AI-SRE: " + oneLine(a.Name()),
			"description": description,
			"labels":      labels,
		},
	}
	cResp, err := j.do(ctx, http.MethodPost, "/rest/api/3/issue", create)
	if err != nil {
		return "", err
	}
	defer cResp.Body.Close()
	if cResp.StatusCode >= 300 {
		return "", fmt.Errorf("jira create: status %d", cResp.StatusCode)
	}
	var created struct {
		Key string `json:"key"`
	}
	if err := json.NewDecoder(cResp.Body).Decode(&created); err != nil {
		return "", err
	}
	return IssueKey(created.Key), nil
}

// reopen moves a Done issue back to an open status so a refiring alert updates
// the original ticket instead of spawning a duplicate.
func (j *JiraClient) reopen(ctx context.Context, key IssueKey) error {
	return j.transition(ctx, key, false)
}

// transition moves an issue into or out of the Done status category. It picks
// the first available transition whose target status sits on the wanted side;
// workflows name these differently ("Reopen", "Backlog", "Ship It", ...) and
// their ids differ per project, so the target status category is what matters.
func (j *JiraClient) transition(ctx context.Context, key IssueKey, toDone bool) error {
	resp, err := j.do(ctx, http.MethodGet, fmt.Sprintf("/rest/api/3/issue/%s/transitions", key), nil)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		resp.Body.Close()
		return fmt.Errorf("jira transitions: status %d", resp.StatusCode)
	}
	var t struct {
		Transitions []struct {
			ID string `json:"id"`
			To struct {
				Name           string `json:"name"`
				StatusCategory struct {
					Key string `json:"key"`
				} `json:"statusCategory"`
			} `json:"to"`
		} `json:"transitions"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&t); err != nil {
		resp.Body.Close()
		return err
	}
	resp.Body.Close()

	var transitionID string
	// "Won't Do" and "Duplicate" usually sit in the Done category too, and
	// closing an incident as a duplicate says something the relay does not
	// mean. The configured status name wins; the category is the fallback for
	// workflows that name it something else entirely.
	if toDone {
		for _, tr := range t.Transitions {
			if strings.EqualFold(tr.To.Name, j.doneStatus) && tr.To.StatusCategory.Key == "done" {
				transitionID = tr.ID
				break
			}
		}
	}
	for _, tr := range t.Transitions {
		if transitionID != "" {
			break
		}
		if (tr.To.StatusCategory.Key == "done") == toDone {
			transitionID = tr.ID
		}
	}
	if transitionID == "" {
		want := "non-Done"
		if toDone {
			want = "Done"
		}
		return fmt.Errorf("jira transition %s: no %s transition available", key, want)
	}

	tResp, err := j.do(ctx, http.MethodPost, fmt.Sprintf("/rest/api/3/issue/%s/transitions", key),
		map[string]any{"transition": map[string]string{"id": transitionID}})
	if err != nil {
		return err
	}
	defer tResp.Body.Close()
	if tResp.StatusCode >= 300 {
		return fmt.Errorf("jira transition %s: status %d", key, tResp.StatusCode)
	}
	return nil
}

// adf wraps text as an Atlassian Document Format comment body.
func adf(text string) map[string]any {
	return map[string]any{"body": adfDoc(text)}
}

func adfDoc(text string) map[string]any {
	return map[string]any{
		"type":    "doc",
		"version": 1,
		"content": []any{map[string]any{
			"type":    "paragraph",
			"content": []any{map[string]any{"type": "text", "text": plainLinks(text)}},
		}},
	}
}

// An address as Jira links it: any scheme with "//", a mail address, or "//"
// with a host. Blanks include the no-break space, which Jira may trim too.
const (
	wikiAddress = `(?:[a-z][a-z0-9+.-]*://|mailto:|//[a-z0-9])`
	wikiBlanks  = `[\t \x{a0}]*`
)

var (
	barBeforeAddress = regexp.MustCompile(`(?i)` + wikiBlanks + `\|` + wikiBlanks + `(` + wikiAddress + `)`)
	barAfterAddress  = regexp.MustCompile(`(?i)((?:^|[\s\x{a0}\[(|])` + wikiAddress + `[^\s\x{a0}|]*)` + wikiBlanks + `\|` + wikiBlanks)
)

// plainLinks keeps a ticket's text from becoming a link whose visible words
// hide where it goes. Jira still reads wiki markup out of plain text when it
// renders a ticket as HTML: "[words|address]" and "address|address" both show
// the first part and open the second. A space after the bracket and around a
// bar next to an address prevents that and leaves the address readable.
func plainLinks(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if !strings.Contains(line, "|") {
			continue
		}
		line = spaceWikiBrackets(line)
		line = barBeforeAddress.ReplaceAllString(line, " | $1")
		lines[i] = barAfterAddress.ReplaceAllString(line, "$1 | ")
	}
	return strings.Join(lines, "\n")
}

// spaceWikiBrackets puts a space after every "[" that has a bar before the next
// "]". It reads from the end, so a long run of brackets costs one pass.
func spaceWikiBrackets(line string) string {
	out := make([]byte, 0, len(line)+8)
	closed, bar := false, false
	for i := len(line) - 1; i >= 0; i-- {
		switch line[i] {
		case ']':
			closed, bar = true, false
		case '|':
			bar = true
		case '[':
			if closed && bar && line[i+1] != ' ' {
				out = append(out, ' ')
			}
		}
		out = append(out, line[i])
	}
	slices.Reverse(out)
	return string(out)
}

// adfTenant is a one-line paragraph naming the tenant in its brand color.
func adfTenant(b tenantBrand) map[string]any {
	return map[string]any{
		"type": "paragraph",
		"content": []any{map[string]any{
			"type": "text",
			"text": "■ Tenant: " + b.Name,
			"marks": []any{map[string]any{
				"type":  "textColor",
				"attrs": map[string]any{"color": b.Hex()},
			}},
		}},
	}
}
