package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const jiraTimeLayout = "2006-01-02T15:04:05.000-0700"

type boardComment struct {
	id   int
	body map[string]any
	at   time.Time
}

type boardTicket struct {
	key, category string
	labels        []string
	comments      []boardComment
	statusChanges []time.Time
}

// board is a Jira holding what an earlier run of the relay left behind.
type board struct {
	mu       sync.Mutex
	tickets  []*boardTicket
	pageSize int
	down     bool
	searches int
	posted   []string
	closed   []string
	nextID   int
	// onSearch runs before the first page is answered, without the lock.
	onSearch func()
}

func (b *board) add(key string, labels []string, comments ...boardComment) *boardTicket {
	t := &boardTicket{key: key, category: "new", labels: labels, comments: comments}
	b.tickets = append(b.tickets, t)
	return t
}

func (b *board) comment(text string, at time.Time) boardComment {
	b.nextID++
	return boardComment{id: b.nextID, body: adfDoc(text), at: at}
}

func (b *board) find(key string) *boardTicket {
	for _, t := range b.tickets {
		if t.key == key {
			return t
		}
	}
	return nil
}

func (b *board) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/rest/api/3/search/jql" && b.onSearch != nil && strings.Contains(r.URL.Query().Get("jql"), relayLabel+`"`) {
		hook := b.onSearch
		b.onSearch = nil
		hook()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.down {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	q := r.URL.Query()
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/rest/api/3/issue/"), "/")
	switch {
	case r.URL.Path == "/rest/api/3/search/jql":
		jql := q.Get("jql")
		var hits []*boardTicket
		_, rest, _ := strings.Cut(jql, `labels = "`)
		label, _, _ := strings.Cut(rest, `"`)
		for _, t := range b.tickets {
			if strings.HasPrefix(label, "am") && !slices.Contains(t.labels, label) {
				continue
			}
			if strings.Contains(jql, "statusCategory != Done") && t.category == "done" {
				continue
			}
			hits = append(hits, t)
		}
		b.searches++
		from, _ := strconv.Atoi(q.Get("nextPageToken"))
		to := len(hits)
		if b.pageSize > 0 {
			to = min(from+b.pageSize, len(hits))
		}
		issues := []any{}
		for _, t := range hits[from:to] {
			issues = append(issues, map[string]any{"key": t.key, "fields": map[string]any{
				"labels": t.labels,
				"status": map[string]any{"statusCategory": map[string]any{"key": t.category}},
			}})
		}
		out := map[string]any{"issues": issues, "isLast": to == len(hits)}
		if to < len(hits) {
			out["nextPageToken"] = strconv.Itoa(to)
		}
		_ = json.NewEncoder(w).Encode(out)
	case len(parts) == 2 && parts[1] == "comment" && r.Method == http.MethodGet:
		t := b.find(parts[0])
		out := []any{}
		for i := len(t.comments) - 1; i >= 0; i-- {
			c := t.comments[i]
			at := c.at.Format(jiraTimeLayout)
			out = append(out, map[string]any{"id": strconv.Itoa(c.id), "body": c.body, "created": at, "updated": at})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"comments": out, "total": len(out)})
	case len(parts) == 2 && parts[1] == "comment":
		raw, _ := io.ReadAll(r.Body)
		var in struct {
			Body map[string]any `json:"body"`
		}
		_ = json.Unmarshal(raw, &in)
		b.nextID++
		t := b.find(parts[0])
		t.comments = append(t.comments, boardComment{id: b.nextID, body: in.Body, at: time.Now()})
		b.posted = append(b.posted, t.key+" "+string(raw))
		w.WriteHeader(http.StatusCreated)
	case len(parts) == 2 && parts[1] == "changelog":
		out := []any{}
		for _, at := range b.find(parts[0]).statusChanges {
			out = append(out, map[string]any{"created": at.Format(jiraTimeLayout),
				"items": []any{map[string]any{"field": "status"}}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"values": out, "isLast": true})
	case len(parts) == 2 && parts[1] == "transitions" && r.Method == http.MethodGet:
		_, _ = w.Write([]byte(`{"transitions":[{"id":"31","to":{"name":"Done","statusCategory":{"key":"done"}}}]}`))
	case len(parts) == 2 && parts[1] == "transitions":
		b.find(parts[0]).category = "done"
		b.closed = append(b.closed, parts[0])
		w.WriteHeader(http.StatusNoContent)
	case len(parts) == 1 && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(map[string]any{"fields": map[string]any{
			"status": map[string]any{"statusCategory": map[string]any{"key": b.find(parts[0]).category}}}})
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (b *board) closedKeys() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.closed)
}

var restoreStart = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

func resolvedNote(at time.Time) string {
	return "✅ Alertmanager reported this alert resolved at " + stamp(at) +
		". This ticket closes automatically if the alert stays resolved; a re-fire before then cancels the close."
}

// noted adds a ticket whose last comment is the relay's resolve note.
func (b *board) noted(key, fp string, resolvedAt time.Time) *boardTicket {
	return b.add(key, []string{"amfp-" + fp, "ai-sre", "amalert-podcrash"},
		b.comment(resolvedNote(resolvedAt), resolvedAt))
}

type restoreRig struct {
	p     *Pipeline
	board *board
	clk   *fakeClock
}

// newRestoreRig is a freshly started relay over an existing board.
func newRestoreRig(t *testing.T, h holmesInvestigator) *restoreRig {
	t.Helper()
	r := &restoreRig{board: &board{}, clk: &fakeClock{t: restoreStart}}
	srv := httptest.NewServer(r.board)
	t.Cleanup(srv.Close)
	if h == nil {
		h = &countingHolmes{}
	}
	r.p = NewPipeline(h, fakePatcher{}, NewJiraClient(srv.URL, "e@x", "tok", "OPS", "Task", srv.Client()),
		&fakeGH{}, &fakeDiscord{}, silentLogger(), withClock(r.clk.now), withRestorePause(0))
	return r
}

func (r *restoreRig) restore(t *testing.T) {
	t.Helper()
	if err := r.p.RestorePending(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (r *restoreRig) after(d time.Duration) []string {
	r.clk.advance(d)
	r.p.SweepResolved(context.Background())
	return r.board.closedKeys()
}

// However long ago the alert resolved, another instance on the ticket gets a
// full grace period after start-up to notify.
func TestRestoreWaitsAFullGracePeriodFromStart(t *testing.T) {
	for name, ago := range map[string]time.Duration{"long overdue": 48 * time.Hour, "partly waited": 4 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			r := newRestoreRig(t, nil)
			r.board.noted("OPS-1", "a", restoreStart.Add(-ago))
			r.restore(t)
			if got := r.after(defaultCloseGrace - time.Minute); len(got) != 0 {
				t.Fatalf("closed %v within the grace period after start", got)
			}
			if got := r.after(time.Minute); !slices.Equal(got, []string{"OPS-1"}) {
				t.Fatalf("closed %v, want OPS-1", got)
			}
		})
	}
}

func TestRestoreSpreadsCloses(t *testing.T) {
	r := newRestoreRig(t, nil)
	for _, key := range []string{"OPS-1", "OPS-2", "OPS-3"} {
		r.board.noted(key, key, restoreStart.Add(-48*time.Hour))
	}
	r.restore(t)
	for n := 1; n <= 3; n++ {
		wait := restoreSpacing
		if n == 1 {
			wait = defaultCloseGrace
		}
		if got := r.after(wait); len(got) != n {
			t.Fatalf("closed %v after %d steps, want %d", got, n, n)
		}
	}
}

func TestRestoreReadsEveryPageUpToItsBound(t *testing.T) {
	r := newRestoreRig(t, nil)
	r.board.pageSize = 2
	for n := range maxRestoreTickets + 6 {
		key := "OPS-" + strconv.Itoa(n)
		r.board.noted(key, key, restoreStart.Add(-48*time.Hour))
	}
	r.restore(t)
	if r.board.searches != maxRestoreTickets/2 {
		t.Fatalf("searches = %d, want %d", r.board.searches, maxRestoreTickets/2)
	}
	if got := r.after(defaultCloseGrace + maxRestoreTickets*restoreSpacing); len(got) != maxRestoreTickets {
		t.Fatalf("closed %d, want %d", len(got), maxRestoreTickets)
	}
}

func TestRestoreLeavesTicketsOpen(t *testing.T) {
	at := restoreStart.Add(-48 * time.Hour)
	later := at.Add(time.Hour)
	for name, setup := range map[string]func(b *board, tk *boardTicket){
		"a person commented": func(b *board, tk *boardTicket) {
			tk.comments = append(tk.comments, b.comment("Still broken, looking at it.", later))
		},
		"a person quoted the note": func(b *board, tk *boardTicket) {
			tk.comments = append(tk.comments, b.comment("Relay said: "+resolvedNote(at), later))
		},
		"the alert fired after the note": func(b *board, tk *boardTicket) {
			tk.comments = append(tk.comments, b.comment("🔁 Still firing — repeat notification 2.", later))
		},
		"the status changed after the note": func(_ *board, tk *boardTicket) {
			tk.statusChanges = []time.Time{later}
		},
		"data loss by label": func(_ *board, tk *boardTicket) { tk.labels = append(tk.labels, datalossLabel) },
		"held for a person":  func(_ *board, tk *boardTicket) { tk.labels = append(tk.labels, needsHumanLabel) },
		"data loss by alert name": func(_ *board, tk *boardTicket) {
			tk.labels = []string{"amfp-a", "ai-sre", "amalert-mcworldchunkslost"}
		},
		"failing drive, repeated every 120h": func(_ *board, tk *boardTicket) {
			tk.labels = []string{"amfp-a", "ai-sre", (&JiraClient{}).alertLabel(Alert{Labels: map[string]string{"alertname": "HardwareHostNvmeFailing"}})}
		},
		"unread drive wear, repeated every 120h": func(_ *board, tk *boardTicket) {
			tk.labels = []string{"amfp-a", "ai-sre", (&JiraClient{}).alertLabel(Alert{Labels: map[string]string{"alertname": "HardwareHostNvmeWearMetricsMissing"}})}
		},
		"not filed by the relay": func(_ *board, tk *boardTicket) { tk.labels = []string{"amfp-a"} },
		"no note at all":         func(_ *board, tk *boardTicket) { tk.comments = nil },
		"already done":           func(_ *board, tk *boardTicket) { tk.category = "done" },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRestoreRig(t, nil)
			setup(r.board, r.board.noted("OPS-1", "a", at))
			r.restore(t)
			if got := r.after(24 * time.Hour); len(got) != 0 {
				t.Fatalf("closed %v, want it left open", got)
			}
		})
	}
}

func TestRestoredCloseYieldsToALaterTouch(t *testing.T) {
	for name, touch := range map[string]func(b *board, tk *boardTicket){
		"comment": func(b *board, tk *boardTicket) {
			tk.comments = append(tk.comments, b.comment("Leave this open.", restoreStart))
		},
		"status change": func(_ *board, tk *boardTicket) { tk.statusChanges = []time.Time{restoreStart} },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRestoreRig(t, nil)
			tk := r.board.noted("OPS-1", "a", restoreStart.Add(-time.Hour))
			r.restore(t)
			touch(r.board, tk)
			if got := r.after(24 * time.Hour); len(got) != 0 {
				t.Fatalf("closed %v over a person's %s", got, name)
			}
		})
	}
}

// A second instance still firing when the relay starts has not notified this
// process yet.
func TestRestoreStaysOpenWhenAnotherInstanceFiresAfterStart(t *testing.T) {
	r := newRestoreRig(t, nil)
	r.board.noted("OPS-1", "a", restoreStart.Add(-48*time.Hour))
	r.restore(t)
	// Alertmanager repeats a firing alert every four hours.
	r.after(4 * time.Hour)
	b := repeatAlert()
	b.Fingerprint = "b"
	b.Labels = map[string]string{"alertname": "PodCrash"}
	_ = r.p.Handle(context.Background(), b)
	if len(r.board.posted) == 0 {
		t.Fatal("the second instance did not reach the ticket")
	}
	if got := r.after(24 * time.Hour); len(got) != 0 {
		t.Fatalf("closed %v while another instance is firing", got)
	}
}

func TestRestoreSurvivesAJiraFailureAndCanBeRetried(t *testing.T) {
	r := newRestoreRig(t, nil)
	r.board.noted("OPS-1", "a", restoreStart.Add(-48*time.Hour))
	r.board.down = true
	if err := r.p.RestorePending(context.Background()); err == nil {
		t.Fatal("a failed scan must report it so it is retried")
	}
	r.board.down = false
	r.restore(t)
	r.restore(t)
	if got := r.after(defaultCloseGrace); len(got) != 1 {
		t.Fatalf("closed %v, want OPS-1 once", got)
	}
}

func TestResolveDuringRestoreClosesOnce(t *testing.T) {
	r := newRestoreRig(t, nil)
	r.board.noted("OPS-1", "fp", restoreStart.Add(-48*time.Hour))
	resolve := resolvedAlert()
	resolve.EndsAt = stamp(restoreStart)
	r.board.onSearch = func() { _ = r.p.Handle(context.Background(), resolve) }
	r.restore(t)
	_ = r.p.Handle(context.Background(), resolve)
	r.after(24 * time.Hour)
	r.after(24 * time.Hour)
	if got := r.board.closedKeys(); len(got) != 1 {
		t.Fatalf("closed %v, want one close", got)
	}
	if n := len(r.board.posted); n != 2 {
		t.Fatalf("posted %d comments, want one resolve note and one closing note: %v", n, r.board.posted)
	}
}

// The note the relay writes is the one it looks for.
func TestRestoreRecognisesTheNoteTheRelayWrites(t *testing.T) {
	r := newRestoreRig(t, nil)
	r.board.add("OPS-1", []string{"amfp-a", "ai-sre"})
	if err := r.p.jira.NoteResolved(context.Background(), "OPS-1", restoreStart.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	r.restore(t)
	if got := r.after(defaultCloseGrace); len(got) != 1 {
		t.Fatalf("closed %v, want OPS-1", got)
	}
}

// A later resolve means the alert fired again without this process seeing it.
func TestLaterResolveRestartsARestoredGracePeriod(t *testing.T) {
	r := newRestoreRig(t, nil)
	r.board.noted("OPS-1", "fp", restoreStart.Add(-5*time.Hour))
	r.restore(t)
	r.clk.advance(5 * time.Hour)
	resolve := resolvedAlert()
	resolve.EndsAt = stamp(r.clk.now())
	_ = r.p.Handle(context.Background(), resolve)
	if got := r.after(defaultCloseGrace - time.Minute); len(got) != 0 {
		t.Fatalf("closed %v on the older resolve", got)
	}
	if got := r.after(time.Minute); len(got) != 1 {
		t.Fatalf("closed %v, want OPS-1", got)
	}
}

type downHolmes struct{}

func (downHolmes) Investigate(context.Context, Alert) (Analysis, error) {
	return Analysis{}, errors.New("down")
}

// The firing leaves no comment behind, so only the relay's own memory of it can
// stop the close.
func TestRestoreSkipsAnAlertThatFiredSinceStart(t *testing.T) {
	r := newRestoreRig(t, downHolmes{})
	r.board.noted("OPS-1", "fp", restoreStart.Add(-48*time.Hour))
	r.board.onSearch = func() {
		r.board.mu.Lock()
		r.board.down = true
		r.board.mu.Unlock()
		_ = r.p.Handle(context.Background(), repeatAlert())
		r.board.mu.Lock()
		r.board.down = false
		r.board.mu.Unlock()
	}
	r.restore(t)
	if got := r.after(24 * time.Hour); len(got) != 0 {
		t.Fatalf("closed %v while its alert is firing", got)
	}
}

func TestFiringCancelsARestoredClose(t *testing.T) {
	r := newRestoreRig(t, nil)
	r.board.noted("OPS-1", "fp", restoreStart.Add(-time.Hour))
	r.restore(t)
	_ = r.p.Handle(context.Background(), repeatAlert())
	if got := r.after(24 * time.Hour); len(got) != 0 {
		t.Fatalf("closed %v while its alert is firing", got)
	}
}

// A new labelset of the same alert joins the ticket only when its
// investigation ends.
func TestRestoredCloseWaitsForAnInvestigationOfTheSameAlertName(t *testing.T) {
	h := &hookHolmes{on: 1}
	r := newRestoreRig(t, h)
	r.board.noted("OPS-1", "a", restoreStart.Add(-48*time.Hour))
	r.restore(t)
	r.clk.advance(defaultCloseGrace)
	h.during = func(ctx context.Context) {
		r.p.SweepResolved(ctx)
		if got := r.board.closedKeys(); len(got) != 0 {
			t.Errorf("closed %v mid-investigation", got)
		}
	}
	b := repeatAlert()
	b.Fingerprint = "b"
	b.Labels = map[string]string{"alertname": "PodCrash"}
	_ = r.p.Handle(context.Background(), b)
}
