package main

// Pending closes live in memory, so a restart would leave every cleared ticket
// open. The ticket itself says which ones were waiting: the relay's resolve
// note is still its last word.

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	// resolveNotePrefix and resolveNoteSuffix surround the resolve time in the
	// resolve note. The relay shares its Jira account with a person, so only
	// this exact text identifies the note; changing it orphans the notes
	// already written.
	resolveNotePrefix = "✅ Alertmanager reported this alert resolved at "
	resolveNoteSuffix = ". This ticket closes automatically if the alert stays resolved; a re-fire before then cancels the close."

	relayLabel       = "ai-sre"
	fingerprintLabel = "amfp-"
	alertNameLabel   = "amalert-"

	// restoreSpacing separates the closes that fell due while the relay was
	// down.
	restoreSpacing = 2 * time.Minute
	// defaultRestorePause separates the per-ticket reads of the start-up scan.
	defaultRestorePause = 500 * time.Millisecond

	restorePageSize   = 50
	maxRestoreTickets = 200
	commentPageSize   = 100
	changelogPageSize = 100
	maxChangelogPages = 10

	jiraTime = "2006-01-02T15:04:05.000-0700"
)

// instanceMarkers appear on a ticket that more than one alert instance shares.
var instanceMarkers = []string{"Also affected:", "Same alert re-fired with a new fingerprint"}

// openTicket is an open ticket of the relay's that it may close.
type openTicket struct {
	key         IssueKey
	fingerprint string
	alertName   string
	// shared is set when the description names further instances.
	shared bool
}

// resolveNote is the relay's resolve note where it is a ticket's last comment.
type resolveNote struct {
	id         string
	resolvedAt time.Time
	shared     bool
}

type restoredClose struct {
	noteID    string
	alertName string
	notBefore time.Time
}

func withRestorePause(d time.Duration) pipelineOption {
	return func(p *Pipeline) { p.restorePause = d }
}

// RestorePending schedules again the closes that were pending when the last
// process stopped. An error means some ticket could not be read; calling again
// picks up what is missing.
func (p *Pipeline) RestorePending(ctx context.Context) error {
	tickets, err := p.jira.OpenTickets(ctx)
	if err != nil {
		return err
	}
	var failed error
	for _, t := range tickets {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(p.restorePause):
		}
		note, ok, err := p.jira.AwaitingClose(ctx, t.key)
		switch {
		case err != nil:
			failed = fmt.Errorf("reading %s: %w", t.key, err)
		case ok:
			p.restore(t, note)
		}
	}
	if failed == nil {
		p.mu.Lock()
		p.firedSinceStart = nil
		p.mu.Unlock()
	}
	return failed
}

// restore schedules one recovered close, unless this process already knows
// something newer about the alert or the ticket.
func (p *Pipeline) restore(t openTicket, note resolveNote) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, known := p.active[t.fingerprint]; known || p.firedSinceStart[t.fingerprint] || p.investigating[t.fingerprint] != nil {
		return
	}
	for _, f := range p.active {
		if f.issue == t.key {
			return
		}
	}
	if len(p.active) >= maxTrackedFirings {
		p.counters.fingerprintsUntracked.Add(1)
		p.log.Warn("restore: fingerprint tracking is full; ticket left open", "issue", t.key)
		return
	}
	now := p.now()
	var notBefore time.Time
	if now.Sub(note.resolvedAt) >= p.closeGrace {
		notBefore = now
		if p.nextOverdue.After(now) {
			notBefore = p.nextOverdue
		}
		p.nextOverdue = notBefore.Add(restoreSpacing)
	}
	// Which instance resolved is not on the ticket. One still firing notifies
	// again well within a grace period, so wait that long from this start.
	if full := p.started.Add(p.closeGrace); (t.shared || note.shared) && full.After(notBefore) {
		notBefore = full
	}
	p.active[t.fingerprint] = firing{issue: t.key, resolvedAt: note.resolvedAt,
		restored: &restoredClose{noteID: note.id, alertName: t.alertName, notBefore: notBefore}}
	p.log.Info("restored a pending close from its ticket",
		"fingerprint", t.fingerprint, "issue", t.key, "resolved_at", note.resolvedAt)
}

// restoredStillWanted reads the ticket again just before a restored close, so
// that whatever was said or done on it in the meantime wins.
func (p *Pipeline) restoredStillWanted(ctx context.Context, log *slog.Logger, due pendingClose) bool {
	if p.investigatingAlert(due.restored.alertName) {
		log.Info("pending close deferred: this alert is being investigated")
		return false
	}
	note, ok, err := p.jira.AwaitingClose(ctx, due.issue)
	switch {
	case err != nil:
		log.Error("pending close: ticket history unreadable", "err", err)
		return false
	case !ok || note.id != due.restored.noteID:
		log.Info("pending close dropped: the ticket was touched after its resolve note")
		p.clearPendingClose(due.fingerprint, due.resolvedAt)
		return false
	}
	return true
}

// investigatingAlert compares names as ticket labels spell them.
func (p *Pipeline) investigatingAlert(labelName string) bool {
	if labelName == "" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, inv := range p.investigating {
		if inv.refs > 0 && strings.ReplaceAll(strings.ToLower(strings.TrimSpace(inv.alertName)), " ", "-") == labelName {
			return true
		}
	}
	return false
}

// getJSON reads one Jira resource into out.
func (j *JiraClient) getJSON(ctx context.Context, path string, out any) error {
	resp, err := j.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("jira read: status %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

type adfNode struct {
	Type    string    `json:"type"`
	Text    string    `json:"text"`
	Marks   []any     `json:"marks"`
	Content []adfNode `json:"content"`
}

func (n adfNode) plain() string {
	var b strings.Builder
	b.WriteString(n.Text)
	for _, c := range n.Content {
		b.WriteString(c.plain())
		b.WriteString("\n")
	}
	return b.String()
}

// soleText is the body of a document that is one unformatted run of text, which
// is how the relay writes its comments.
func (n adfNode) soleText() (string, bool) {
	if len(n.Content) != 1 || n.Content[0].Type != "paragraph" || len(n.Content[0].Content) != 1 {
		return "", false
	}
	t := n.Content[0].Content[0]
	return t.Text, t.Type == "text" && len(t.Marks) == 0
}

func sharesInstances(text string) bool {
	return slices.ContainsFunc(instanceMarkers, func(m string) bool { return strings.Contains(text, m) })
}

// OpenTickets lists the open tickets this relay filed, most recently updated
// first, up to a bound. Data-loss tickets and those held for a person are left
// out: they never close by themselves.
func (j *JiraClient) OpenTickets(ctx context.Context) ([]openTicket, error) {
	jql := fmt.Sprintf(`project = %s AND labels = %q AND statusCategory != Done ORDER BY updated DESC`, j.projectKey, relayLabel)
	var out []openTicket
	token := ""
	for read := 0; ; {
		var page struct {
			Issues []struct {
				Key    string `json:"key"`
				Fields struct {
					Labels      []string `json:"labels"`
					Description adfNode  `json:"description"`
				} `json:"fields"`
			} `json:"issues"`
			NextPageToken string `json:"nextPageToken"`
		}
		path := fmt.Sprintf("/rest/api/3/search/jql?fields=labels,description&maxResults=%d&jql=%s", restorePageSize, url.QueryEscape(jql))
		if token != "" {
			path += "&nextPageToken=" + url.QueryEscape(token)
		}
		if err := j.getJSON(ctx, path, &page); err != nil {
			return nil, err
		}
		for _, issue := range page.Issues {
			if read == maxRestoreTickets {
				break
			}
			read++
			t := openTicket{key: IssueKey(issue.Key), shared: sharesInstances(issue.Fields.Description.plain())}
			for _, l := range issue.Fields.Labels {
				if fp, ok := strings.CutPrefix(l, fingerprintLabel); ok {
					t.fingerprint = fp
				}
				if name, ok := strings.CutPrefix(l, alertNameLabel); ok {
					t.alertName = name
				}
			}
			labels := issue.Fields.Labels
			if t.fingerprint == "" || !slices.Contains(labels, relayLabel) ||
				slices.Contains(labels, datalossLabel) || slices.Contains(labels, needsHumanLabel) ||
				j.dataloss.isDataLoss(Alert{Labels: map[string]string{"alertname": t.alertName}}) {
				continue
			}
			out = append(out, t)
		}
		token = page.NextPageToken
		if token == "" || len(page.Issues) == 0 {
			return out, nil
		}
		if read >= maxRestoreTickets {
			slog.Warn("restore: more open tickets than one scan reads; the rest stay open", "read", read)
			return out, nil
		}
	}
}

// AwaitingClose reports the relay's resolve note where it is still the ticket's
// last comment and the status has not moved since. Any later comment, whether
// the relay reporting the alert again or a person, means the close is off.
func (j *JiraClient) AwaitingClose(ctx context.Context, key IssueKey) (resolveNote, bool, error) {
	var page struct {
		Comments []struct {
			ID      string  `json:"id"`
			Body    adfNode `json:"body"`
			Created string  `json:"created"`
		} `json:"comments"`
	}
	if err := j.getJSON(ctx, fmt.Sprintf("/rest/api/3/issue/%s/comment?orderBy=-created&maxResults=%d", key, commentPageSize), &page); err != nil {
		return resolveNote{}, false, err
	}
	if len(page.Comments) == 0 {
		return resolveNote{}, false, nil
	}
	last := page.Comments[0]
	text, ok := last.Body.soleText()
	if !ok {
		return resolveNote{}, false, nil
	}
	at, hasPrefix := strings.CutPrefix(text, resolveNotePrefix)
	at, hasSuffix := strings.CutSuffix(at, resolveNoteSuffix)
	resolvedAt, err := time.Parse(time.RFC3339, at)
	if !hasPrefix || !hasSuffix || err != nil {
		return resolveNote{}, false, nil
	}
	note := resolveNote{id: last.ID, resolvedAt: resolvedAt}
	for _, c := range page.Comments {
		note.shared = note.shared || sharesInstances(c.Body.plain())
	}
	noted, err := time.Parse(jiraTime, last.Created)
	if err != nil {
		return resolveNote{}, false, fmt.Errorf("jira comment time: %w", err)
	}
	moved, err := j.statusChangedAfter(ctx, key, noted)
	if err != nil || moved {
		return resolveNote{}, false, err
	}
	return note, true, nil
}

// statusChangedAfter walks the changelog, which Jira returns oldest first. A
// history too long to finish counts as changed.
func (j *JiraClient) statusChangedAfter(ctx context.Context, key IssueKey, since time.Time) (bool, error) {
	start := 0
	for range maxChangelogPages {
		var page struct {
			Values []struct {
				Created string `json:"created"`
				Items   []struct {
					Field string `json:"field"`
				} `json:"items"`
			} `json:"values"`
			IsLast bool `json:"isLast"`
		}
		if err := j.getJSON(ctx, fmt.Sprintf("/rest/api/3/issue/%s/changelog?startAt=%d&maxResults=%d", key, start, changelogPageSize), &page); err != nil {
			return false, err
		}
		for _, h := range page.Values {
			for _, item := range h.Items {
				if item.Field != "status" {
					continue
				}
				at, err := time.Parse(jiraTime, h.Created)
				if err != nil {
					return false, fmt.Errorf("jira changelog time: %w", err)
				}
				if at.After(since) {
					return true, nil
				}
			}
		}
		if page.IsLast || len(page.Values) == 0 {
			return false, nil
		}
		start += len(page.Values)
	}
	return true, nil
}
