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

	// restoreSpacing separates restored closes, which would otherwise all fall
	// due together.
	restoreSpacing = 2 * time.Minute
	// defaultRestorePause separates the per-ticket reads of the start-up scan.
	defaultRestorePause = 500 * time.Millisecond

	restorePageSize   = 50
	maxRestoreTickets = 200
	changelogPageSize = 100
	maxChangelogPages = 10

	jiraTime = "2006-01-02T15:04:05.000-0700"
)

// slowRepeatAlerts are the alerts Alertmanager repeats less often than the
// grace period, as ticket labels spell them. Silence after a start-up says
// nothing about another instance of these, so their closes are not restored.
// Keep this in step with the repeat_interval overrides in Alertmanager's
// routes.
var slowRepeatAlerts = []string{
	"hardwarehostnvmefailing",
	"hardwarehostnvmewearmetricsmissing",
}

// openTicket is an open ticket of the relay's that it may close.
type openTicket struct {
	key         IssueKey
	fingerprint string
	alertName   string
}

// resolveNote is the relay's resolve note where it is a ticket's last comment.
type resolveNote struct {
	id         string
	resolvedAt time.Time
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
	// The ticket does not say whether another instance on it is still firing.
	// One that is notifies again within a grace period, so no restored close
	// goes out sooner than that after this start.
	notBefore := p.started.Add(p.closeGrace)
	if p.nextRestored.After(notBefore) {
		notBefore = p.nextRestored
	}
	if now := p.now(); now.After(notBefore) {
		notBefore = now
	}
	p.nextRestored = notBefore.Add(restoreSpacing)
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

// soleText is the body of a document that is one unformatted run of text, which
// is how the relay writes its comments.
func (n adfNode) soleText() (string, bool) {
	if len(n.Content) != 1 || n.Content[0].Type != "paragraph" || len(n.Content[0].Content) != 1 {
		return "", false
	}
	t := n.Content[0].Content[0]
	return t.Text, t.Type == "text" && len(t.Marks) == 0
}

// OpenTickets lists the open tickets this relay filed, most recently updated
// first, up to a bound. Data-loss tickets and those held for a person are left
// out: they never close by themselves. So are slowRepeatAlerts.
func (j *JiraClient) OpenTickets(ctx context.Context) ([]openTicket, error) {
	jql := fmt.Sprintf(`project = %s AND labels = %q AND statusCategory != Done ORDER BY updated DESC`, j.projectKey, relayLabel)
	var out []openTicket
	token := ""
	for read := 0; ; {
		var page struct {
			Issues []struct {
				Key    string `json:"key"`
				Fields struct {
					Labels []string `json:"labels"`
				} `json:"fields"`
			} `json:"issues"`
			NextPageToken string `json:"nextPageToken"`
		}
		path := fmt.Sprintf("/rest/api/3/search/jql?fields=labels&maxResults=%d&jql=%s", restorePageSize, url.QueryEscape(jql))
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
			t := openTicket{key: IssueKey(issue.Key)}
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
				slices.Contains(slowRepeatAlerts, t.alertName) ||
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
	if err := j.getJSON(ctx, fmt.Sprintf("/rest/api/3/issue/%s/comment?orderBy=-created&maxResults=1", key), &page); err != nil {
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
