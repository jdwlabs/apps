package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// ticketServer is a minimal Jira: it keeps what was created and commented so a
// test can read the tickets a whole pipeline run left behind.
type ticketServer struct {
	mu       sync.Mutex
	creates  []string
	comments []string
	labels   []string
	down     bool
	// noComments fails only comment writes, leaving tickets searchable.
	noComments bool
}

func (s *ticketServer) start(t *testing.T) *JiraClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		switch {
		case s.down:
			w.WriteHeader(http.StatusInternalServerError)
		case strings.HasSuffix(r.URL.Path, "/search/jql"):
			_, _ = w.Write([]byte(`{"issues":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/issue":
			s.creates = append(s.creates, string(body))
			var in struct {
				Fields struct {
					Labels []string `json:"labels"`
				} `json:"fields"`
			}
			_ = json.Unmarshal(body, &in)
			s.labels = in.Fields.Labels
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"key":"OPS-` + strconv.Itoa(len(s.creates)) + `"}`))
		case s.noComments && strings.HasSuffix(r.URL.Path, "/comment"):
			w.WriteHeader(http.StatusInternalServerError)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/comment"):
			s.comments = append(s.comments, string(body))
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"fields":{"status":{"statusCategory":{"key":"new"}}}}`))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(srv.Close)
	return NewJiraClient(srv.URL, "e@x", "tok", "OPS", "Task", srv.Client())
}

type switchHolmes struct {
	err   error
	calls int
}

func (h *switchHolmes) Investigate(context.Context, Alert) (Analysis, error) {
	h.calls++
	if h.err != nil {
		return Analysis{}, h.err
	}
	return Analysis{RootCause: "the disk filled up"}, nil
}

type noticeLog struct {
	reject bool
	texts  []string
	titles []string
}

func (n *noticeLog) Notify(_ context.Context, a Alert, an Analysis, issue IssueKey, _ *PRLink, _ *Patch) error {
	if n.reject {
		return errors.New("discord down")
	}
	n.titles = append(n.titles, a.Name())
	n.texts = append(n.texts, string(issue)+" "+an.RootCause)
	return nil
}

type failureRig struct {
	p       *Pipeline
	jira    *ticketServer
	holmes  *switchHolmes
	discord *noticeLog
	gh      *fakeGH
	clk     *fakeClock
}

func newFailureRig(t *testing.T) *failureRig {
	t.Helper()
	r := &failureRig{
		jira:    &ticketServer{},
		holmes:  &switchHolmes{err: errors.New(`Post "http://holmes.internal/api/chat?token=hunter2": connection refused`)},
		discord: &noticeLog{},
		gh:      &fakeGH{},
		clk:     &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	r.p = NewPipeline(r.holmes, fakePatcher{p: &Patch{Repo: "a/b"}}, r.jira.start(t), r.gh, r.discord,
		silentLogger(), withClock(r.clk.now))
	return r
}

func (r *failureRig) fire(t *testing.T, a Alert) {
	t.Helper()
	_ = r.p.Handle(context.Background(), a)
}

func named(fp, name string) Alert {
	return Alert{Status: statusFiring, Fingerprint: fp, StartsAt: "2026-01-01T00:00:00Z",
		Labels:      map[string]string{"alertname": name, "namespace": "games", "severity": "warning"},
		Annotations: map[string]string{"summary": name + " is unwell"}}
}

func metricsText(p *Pipeline) string {
	var b bytes.Buffer
	p.Counters().writeTo(&b)
	return b.String()
}

func TestFailedInvestigationFilesTicketAndOpensNoPR(t *testing.T) {
	r := newFailureRig(t)
	r.fire(t, named("fp1", "ServerDown"))

	if len(r.jira.creates) != 1 {
		t.Fatalf("creates = %d, want 1", len(r.jira.creates))
	}
	got := r.jira.creates[0]
	for _, want := range []string{"investigation failed", "could not be reached", "ServerDown is unwell", "games", "fp1"} {
		if !strings.Contains(got, want) {
			t.Errorf("ticket lacks %q: %s", want, got)
		}
	}
	for _, leak := range []string{"hunter2", "holmes.internal"} {
		if strings.Contains(got+strings.Join(r.discord.texts, " "), leak) {
			t.Errorf("error detail %q reached an output", leak)
		}
	}
	if want := []string{"amfp-fp1", "ai-sre", "amalert-serverdown"}; strings.Join(r.jira.labels, ",") != strings.Join(want, ",") {
		t.Errorf("labels = %v, want %v", r.jira.labels, want)
	}
	if r.gh.called {
		t.Error("a failed investigation opened a PR")
	}
}

func TestRepeatedFailuresRetryWithoutDuplicatingThenRecover(t *testing.T) {
	r := newFailureRig(t)
	for range 5 {
		r.fire(t, named("fp1", "ServerDown"))
		r.clk.advance(4 * time.Hour)
	}
	if r.holmes.calls != 5 {
		t.Fatalf("investigations = %d, want 5", r.holmes.calls)
	}
	if len(r.jira.creates) != 1 || len(r.jira.comments) != 0 {
		t.Fatalf("creates = %d comments = %d, want 1 and 0", len(r.jira.creates), len(r.jira.comments))
	}

	r.holmes.err = nil
	r.fire(t, named("fp1", "ServerDown"))
	if len(r.jira.creates) != 1 || len(r.jira.comments) != 1 || !strings.Contains(r.jira.comments[0], "the disk filled up") {
		t.Fatalf("creates = %d comments = %v, want the analysis on the one ticket", len(r.jira.creates), r.jira.comments)
	}
	// Now investigated, so the next firing is an ordinary repeat.
	r.fire(t, named("fp1", "ServerDown"))
	if r.holmes.calls != 6 {
		t.Fatalf("investigations = %d, want 6", r.holmes.calls)
	}
}

func TestFailureNoticesCollapse(t *testing.T) {
	r := newFailureRig(t)
	// Twelve firings of one alert inside the interval: one notice.
	for range 12 {
		r.fire(t, named("fp1", "ServerDown"))
		r.clk.advance(20 * time.Minute)
	}
	if len(r.discord.texts) != 1 || !strings.Contains(r.discord.texts[0], "OPS-1") {
		t.Fatalf("notices = %v, want one naming OPS-1", r.discord.texts)
	}
	// A different alert gets a ticket of its own, which someone has to see.
	r.fire(t, named("fp2", "BackupStale"))
	r.fire(t, named("fp2", "BackupStale"))
	// The interval has now passed since the first notice.
	r.clk.advance(2 * time.Hour)
	r.fire(t, named("fp1", "ServerDown"))
	r.fire(t, named("fp1", "ServerDown"))
	if len(r.discord.texts) != 3 {
		t.Fatalf("notices = %v, want start, new ticket, one summary", r.discord.texts)
	}
	if !strings.Contains(r.discord.texts[1], "OPS-2") || !strings.Contains(r.discord.texts[2], "15 ") {
		t.Fatalf("notices = %v", r.discord.texts)
	}

	r.holmes.err = nil
	r.fire(t, named("fp3", "Other"))
	r.fire(t, named("fp4", "Another"))
	recovered := 0
	for _, n := range r.discord.texts {
		if strings.Contains(n, "working again") {
			recovered++
		}
	}
	if recovered != 1 {
		t.Fatalf("recovery notices = %d, want 1: %v", recovered, r.discord.texts)
	}
}

func TestFlappingInvestigatorDoesNotFloodNotices(t *testing.T) {
	r := newFailureRig(t)
	down := r.holmes.err
	for range 6 {
		r.holmes.err = down
		r.fire(t, named("fp1", "ServerDown"))
		r.holmes.err = nil
		r.fire(t, named("fp9", "Healthy"))
		r.holmes.err = down
		r.clk.advance(time.Minute)
	}
	outage := 0
	for _, title := range r.discord.titles {
		if title == investigatorNoticeName {
			outage++
		}
	}
	if outage != 2 {
		t.Fatalf("investigator notices = %d, want one start and one recovery: %v", outage, r.discord.texts)
	}
}

type deadlineHolmes struct{ cancel context.CancelFunc }

func (h deadlineHolmes) Investigate(ctx context.Context, _ Alert) (Analysis, error) {
	h.cancel()
	return Analysis{}, context.DeadlineExceeded
}

func TestFailedInvestigationTicketSurvivesSpentDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &ticketServer{}
	p := NewPipeline(deadlineHolmes{cancel}, fakePatcher{}, s.start(t), &fakeGH{}, &noticeLog{}, silentLogger())
	_ = p.Handle(ctx, named("fp1", "ServerDown"))
	if len(s.creates) != 1 || !strings.Contains(s.creates[0], "timed out") {
		t.Fatalf("creates = %v, want one timeout ticket", s.creates)
	}
}

func TestFailedInvestigationWithJiraDownIsVisibleAndRetried(t *testing.T) {
	r := newFailureRig(t)
	r.jira.down = true
	for range 3 {
		r.fire(t, named("fp1", "ServerDown"))
	}
	if len(r.discord.texts) != 1 || !strings.Contains(r.discord.texts[0], "No Jira ticket") {
		t.Fatalf("notices = %v, want one saying there is no ticket", r.discord.texts)
	}
	if !strings.Contains(metricsText(r.p), "ai_sre_relay_jira_upsert_failures_total 3\n") {
		t.Fatalf("jira failures not counted:\n%s", metricsText(r.p))
	}
	r.jira.down = false
	r.fire(t, named("fp1", "ServerDown"))
	if len(r.jira.creates) != 1 || len(r.discord.texts) != 2 || !strings.Contains(r.discord.texts[1], "OPS-1") {
		t.Fatalf("creates = %d notices = %v", len(r.jira.creates), r.discord.texts)
	}
}

func TestInvestigationResultMetric(t *testing.T) {
	r := newFailureRig(t)
	r.fire(t, named("fp1", "ServerDown"))
	r.holmes.err = nil
	r.fire(t, named("fp2", "Other"))
	out := metricsText(r.p)
	for _, want := range []string{
		`ai_sre_relay_investigations_total{result="ok"} 1`,
		`ai_sre_relay_investigations_total{result="failed"} 1`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("metrics lack %s", want)
		}
	}
}

func TestFailedInvestigationTicketAutoCloses(t *testing.T) {
	r := newFailureRig(t)
	r.fire(t, named("fp1", "ServerDown"))
	done := named("fp1", "ServerDown")
	done.Status = statusResolved
	r.fire(t, done)
	if len(r.jira.comments) != 1 || !strings.Contains(r.jira.comments[0], "resolved") {
		t.Fatalf("comments = %v, want the resolve note", r.jira.comments)
	}
	if _, ok := r.p.dueClose("fp1"); ok {
		t.Fatal("close due before the grace period")
	}
	r.clk.advance(defaultCloseGrace + time.Minute)
	if _, ok := r.p.dueClose("fp1"); !ok {
		t.Fatal("no close scheduled for the failed-investigation ticket")
	}
}

func TestDataLossGrowthReachesTicketWhileInvestigationFails(t *testing.T) {
	r := newFailureRig(t)
	a := named("fp1", "WorldChunksLost")
	a.Annotations["summary"] = "lost 100 chunks"
	r.fire(t, a)
	r.fire(t, a)
	before := len(r.jira.comments)
	a.Annotations = map[string]string{"summary": "lost 500 chunks"}
	r.fire(t, a)
	r.fire(t, a)
	if got := len(r.jira.comments) - before; got != 1 || !strings.Contains(r.jira.comments[before], "grew from 100 to 500") {
		t.Fatalf("growth comments = %d: %v", got, r.jira.comments)
	}
}

func TestInvestigationFailureReason(t *testing.T) {
	cases := map[string]string{
		"500":   "HTTP status 500",
		"empty": "no usable answer",
		"junk":  "could not be read",
	}
	for mode, want := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			switch mode {
			case "500":
				w.WriteHeader(http.StatusInternalServerError)
			case "empty":
				_, _ = w.Write([]byte(`{"analysis":""}`))
			default:
				_, _ = w.Write([]byte(`<html>`))
			}
		}))
		_, err := NewHolmesClient(srv.URL, "m", srv.Client()).Investigate(context.Background(), Alert{})
		srv.Close()
		if got := failureReason(err); !strings.Contains(got, want) {
			t.Errorf("%s: reason = %q, want %q", mode, got, want)
		}
	}
}

func TestUnfiledAlertIsAnnouncedAgainAfterRecoveryOrResolve(t *testing.T) {
	for _, between := range []string{"recovery", "resolve"} {
		t.Run(between, func(t *testing.T) {
			r := newFailureRig(t)
			down := r.holmes.err
			r.jira.down = true
			r.fire(t, named("fp1", "ServerDown"))
			if between == "recovery" {
				r.jira.down, r.holmes.err = false, nil
				r.fire(t, named("fp2", "Other"))
				r.jira.down, r.holmes.err = true, down
			} else {
				done := named("fp1", "ServerDown")
				done.Status = statusResolved
				r.fire(t, done)
			}
			r.clk.advance(time.Minute)
			before := len(r.discord.texts)
			again := named("fp1", "ServerDown")
			again.StartsAt = "2026-01-01T00:01:00Z"
			r.fire(t, again)
			if got := r.discord.texts[before:]; len(got) != 1 || !strings.Contains(got[0], "No Jira ticket") {
				t.Fatalf("notices = %v, want one saying there is no ticket", got)
			}
		})
	}
}

func TestFailureRecordsEachDistinctAlertOnAnAnalysedTicket(t *testing.T) {
	r := newFailureRig(t)
	down := r.holmes.err
	r.holmes.err = nil
	r.fire(t, named("fp1", "ServerDown"))
	for i := range 3 {
		r.holmes.err = down
		r.fire(t, named("fp"+strconv.Itoa(i+2), "ServerDown"))
		r.holmes.err = nil
		r.fire(t, named("fp"+strconv.Itoa(i+20), "ServerDown"))
	}
	failures := 0
	for _, c := range r.jira.comments {
		if strings.Contains(c, "investigation failed") {
			failures++
		}
	}
	if failures != 3 {
		t.Fatalf("failure comments = %d, want one for each distinct alert: %v", failures, r.jira.comments)
	}
}

func TestFailedAlertJoiningTicketIsRecordedOnceWithoutExistingAnalysis(t *testing.T) {
	r := newFailureRig(t)
	first := named("fp-one", "PodCrash")
	first.Labels["namespace"] = "one"
	r.fire(t, first)

	second := named("fp-two", "PodCrash")
	second.Labels["namespace"] = "two"
	r.fire(t, second)
	r.fire(t, second)

	if len(r.jira.creates) != 1 {
		t.Fatalf("tickets = %d, want one shared ticket", len(r.jira.creates))
	}
	if len(r.jira.comments) != 1 || !strings.Contains(r.jira.comments[0], "Namespace: two") {
		t.Fatalf("comments = %v, want one comment recording namespace two", r.jira.comments)
	}
}

func TestFailedAlertJoiningAnalysedTicketIsRecordedOnce(t *testing.T) {
	r := newFailureRig(t)
	r.holmes.err = nil
	first := named("fp-one", "PodCrash")
	first.Labels["namespace"] = "one"
	r.fire(t, first)

	r.holmes.err = errors.New("Holmes is unavailable")
	second := named("fp-two", "PodCrash")
	second.Labels["namespace"] = "two"
	r.fire(t, second)
	r.fire(t, second)

	if len(r.jira.creates) != 1 {
		t.Fatalf("tickets = %d, want one shared ticket", len(r.jira.creates))
	}
	if len(r.jira.comments) != 1 || !strings.Contains(r.jira.comments[0], "Namespace: two") {
		t.Fatalf("comments = %v, want one comment recording namespace two", r.jira.comments)
	}
}

func TestUnrecordedAlertFallsBackToDiscordWithoutClaimingJiraRecordedIt(t *testing.T) {
	r := newFailureRig(t)
	first := named("fp-one", "PodCrash")
	r.fire(t, first)
	r.p.jira.(*JiraClient).noisy["OPS-1"] = noisyState{count: maxNoisyCommentsPerTicket}

	second := named("fp-two", "PodCrash")
	r.fire(t, second)
	r.fire(t, second)

	if len(r.jira.comments) != 0 {
		t.Fatalf("comments = %v, want no comment past the ticket ceiling", r.jira.comments)
	}
	if len(r.discord.texts) != 2 || !strings.Contains(r.discord.texts[1], "could not record this alert") {
		t.Fatalf("notices = %v, want one accurate fallback for the new alert", r.discord.texts)
	}
}

func TestRecoveryIsAnnouncedAfterASummaryFailsToSend(t *testing.T) {
	r := newFailureRig(t)
	r.fire(t, named("fp1", "ServerDown"))
	r.clk.advance(outageNoticeInterval)
	r.discord.reject = true
	r.fire(t, named("fp1", "ServerDown"))
	r.discord.reject, r.holmes.err = false, nil
	r.fire(t, named("fp2", "Other"))
	if !strings.Contains(strings.Join(r.discord.texts, "\n"), "working again") {
		t.Fatalf("recovery never announced: %v", r.discord.texts)
	}
}

func TestNewOutageSoonAfterRecoveryIsAnnounced(t *testing.T) {
	r := newFailureRig(t)
	down := r.holmes.err
	r.fire(t, named("fp1", "ServerDown"))
	r.holmes.err = nil
	r.fire(t, named("fp2", "Other"))
	r.holmes.err = down
	r.clk.advance(31 * time.Minute)
	r.fire(t, named("fp1", "ServerDown"))
	if last := r.discord.texts[len(r.discord.texts)-1]; !strings.Contains(last, "started failing") {
		t.Fatalf("last notice = %q, want the new outage", last)
	}
}

func count(texts []string, part string) int {
	n := 0
	for _, s := range texts {
		if strings.Contains(s, part) {
			n++
		}
	}
	return n
}

func TestCollapsedSiblingsAreEachRecordedOnce(t *testing.T) {
	r := newFailureRig(t)
	a := named("fp-a", "PodCrash")
	a.Siblings = []Alert{named("fp-b", "PodCrash")}
	r.fire(t, a)
	r.fire(t, a)
	if count(r.jira.creates, "fp-b") != 1 || len(r.jira.comments) != 0 {
		t.Fatalf("creates = %v, comments = %v, want fp-b on the new ticket once", r.jira.creates, r.jira.comments)
	}

	a.Siblings = append(a.Siblings, named("fp-c", "PodCrash"))
	r.fire(t, a)
	r.fire(t, a)
	if len(r.jira.comments) != 1 || count(r.jira.comments, "fp-c") != 1 || count(r.jira.comments, "fp-b") != 0 {
		t.Fatalf("comments = %v, want one comment adding only fp-c", r.jira.comments)
	}
}

func TestEachUnwritableInstanceIsPostedOnce(t *testing.T) {
	r := newFailureRig(t)
	r.fire(t, named("fp-a", "PodCrash"))
	r.jira.noComments = true

	b := named("fp-b", "PodCrash")
	b.Siblings = []Alert{named("fp-s", "PodCrash")}
	c := named("fp-c", "PodCrash")
	for range 2 {
		r.fire(t, b)
		r.fire(t, c)
	}
	for _, fp := range []string{"fp-b", "fp-s", "fp-c"} {
		if count(r.discord.texts, fp) != 1 {
			t.Fatalf("notices = %v, want %s named once", r.discord.texts, fp)
		}
	}
}

func TestUnrecordedAlertIsPostedAgainInANewOutage(t *testing.T) {
	r := newFailureRig(t)
	down := r.holmes.err
	r.fire(t, named("fp-a", "PodCrash"))
	r.jira.noComments = true
	b := named("fp-b", "PodCrash")
	r.fire(t, b)

	r.holmes.err = nil
	r.fire(t, named("fp-x", "Other"))
	r.holmes.err = down
	b.StartsAt = "2026-01-01T00:01:00Z"
	r.fire(t, b)
	if count(r.discord.texts, "fp-b") != 2 {
		t.Fatalf("notices = %v, want fp-b posted in both outages", r.discord.texts)
	}
}

func TestRefiredAlertIsRecordedAgain(t *testing.T) {
	r := newFailureRig(t)
	a := named("fp-a", "PodCrash")
	r.fire(t, a)
	a.StartsAt = "2026-01-01T01:00:00Z"
	r.fire(t, a)
	r.fire(t, a)
	if len(r.jira.comments) != 1 {
		t.Fatalf("comments = %v, want the new firing recorded once", r.jira.comments)
	}
}

func TestInstancesPastTheNoticeCapAreNamedLater(t *testing.T) {
	r := newFailureRig(t)
	r.fire(t, named("fp-a", "PodCrash"))
	r.jira.noComments = true

	b := named("fp-00", "PodCrash")
	for i := 1; i <= maxNoticeInstances; i++ {
		b.Siblings = append(b.Siblings, named(fmt.Sprintf("fp-%02d", i), "PodCrash"))
	}
	for range 3 {
		r.fire(t, b)
	}
	last := fmt.Sprintf("fp-%02d", maxNoticeInstances)
	if count(r.discord.texts, last) != 1 || count(r.discord.texts, "fp-00") != 1 {
		t.Fatalf("notices = %v, want every instance named once", r.discord.texts)
	}
}

func TestAWideBatchStaysWithinJiraAndDiscordLimits(t *testing.T) {
	r := newFailureRig(t)
	a := named("fp-000", "PodCrash")
	for i := 1; i <= maxListedInstances; i++ {
		s := named(fmt.Sprintf("fp-%03d", i), "PodCrash")
		s.Labels["pod"] = strings.Repeat("p", 500)
		a.Siblings = append(a.Siblings, s)
	}
	r.fire(t, a)
	if len(r.jira.creates) != 1 || len(r.jira.creates[0]) > 30000 {
		t.Fatalf("ticket is %d bytes, want one within Jira's text limit", len(r.jira.creates[0]))
	}
	for _, text := range r.discord.texts {
		if len([]rune(text)) > maxEmbedDescription {
			t.Fatalf("notice is %d characters", len([]rune(text)))
		}
	}
}

func TestInstanceLineKeepsNamingLabelsWhenTruncated(t *testing.T) {
	a := named("fp-a", "KubeStatefulSetReplicasMismatch")
	a.Labels["container"] = strings.Repeat("c", 300)
	a.Labels["statefulset"] = "world"
	line := instanceList([]Alert{a}, 1, oneLine)
	if !strings.Contains(line, "statefulset world") || !strings.Contains(line, a.StartsAt) || a.Labels["statefulset"] != "world" {
		t.Fatalf("line = %q, labels = %v", line, a.Labels)
	}
}
