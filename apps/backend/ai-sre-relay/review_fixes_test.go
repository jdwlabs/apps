package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"
)

const prURL = "https://github.com/example/platform/pull/9"

func causePost(t *testing.T, cause, link string) string {
	t.Helper()
	raw, err := json.Marshal(shortAnswer{Problem: "p", Affected: "a", Cause: cause, Confidence: "high"})
	if err != nil {
		t.Fatal(err)
	}
	short, _ := splitShort("<summary>" + string(raw) + "</summary>")
	return Post{Short: short}.text(postAlert(), link, nil)
}

func TestAPullRequestIsInThePostWithoutATicket(t *testing.T) {
	pr := PRLink(prURL)
	down := postAlert()
	down.Labels["alertname"] = "ShopDown"
	for _, a := range []Alert{postAlert(), down} {
		for _, p := range []Post{{Short: goodShort()}, {}} {
			if got := p.text(a, noTicket, &pr); !strings.Contains(got, prURL) {
				t.Errorf("link lost:\n%s", got)
			}
		}
	}
}

func TestACauseThatStartsWithANounPasses(t *testing.T) {
	for _, cause := range []string{
		"Upgrade to 1.30 broke the CNI plugin.",
		"Deploy of version 2.3 broke the login.",
		"Drain of node-2 evicted the only replica.",
		"Rollback of the release removed the config map.",
		"Resize of the volume failed.",
		"Restart of node-3 stopped the database.",
		"Upgrade to v2.4.1 caused the crash.",
		"Patch from Tuesday broke the parser.",
	} {
		if got := causePost(t, cause, testLink); !strings.Contains(got, "Probable cause (AI): "+cause) {
			t.Errorf("%q refused:\n%s", cause, got)
		}
	}
}

func TestAnythingThatMayBeACommandIsRefused(t *testing.T) {
	for _, cause := range []string{
		"Delete job backup-nightly.",
		"Restart job web-sync.",
		"The pod hung (restart it).",
		"The pod hung [restart it]",
		"The pod hung | restart it",
		"The pod is stuck\nDelete it",
		"The pod is stuck\u2028Delete it",
		"The pod needs a secret to start, and it was deleted.",
		"It hung! Restart it.",
		"Stuck? Delete the pod.",
		"It hung—restart it.",
		"Run kubectl -n (games) delete pod web-0",
		"Delete from the table the rows that failed.",
		"Delete from Redis failed keys.",
		"Delete from node-2 the pods stopped at noon.",
		"Scale to 0 failed pods.",
		"Upgrade to 1.30 the cluster that failed.",
		"Remove from the pool. The node failed.",
	} {
		got := causePost(t, cause, testLink)
		if !strings.Contains(got, "\nCause: see the ticket.\n") || strings.Contains(got, "Probable cause") {
			t.Errorf("%q passed:\n%s", cause, got)
		}
	}
}

func TestARefusedCauseSaysOnlyWhatIsTrue(t *testing.T) {
	const unshown = "\nNo cause shown here: the AI's text could not be checked.\n"
	if got := causePost(t, "It hung, restart it.", noTicket); !strings.Contains(got, unshown) {
		t.Errorf("no ticket:\n%s", got)
	}
	short := goodShort()
	short.Cause = "It hung, restart it."
	if got := (Post{Short: short, Unsaved: true}).text(postAlert(), testLink, nil); !strings.Contains(got, unshown) {
		t.Errorf("unsaved:\n%s", got)
	}
}

func longRule(runbook bool) Alert {
	a := ruled()
	a.Annotations["action"] = "Open the shop dashboard first. Do not delete the volume. " +
		strings.Repeat("Then read the next line of the log. ", 8) + "Never restart the database."
	if !runbook {
		delete(a.Annotations, "runbook_url")
	}
	return a
}

func TestALongActionPointsAtTheTicketThatHoldsIt(t *testing.T) {
	for _, runbook := range []bool{true, false} {
		got := Post{Short: goodShort()}.text(longRule(runbook), testLink, nil)
		if !strings.Contains(got, "\nNext: read this rule's first step on the ticket. It is too long for a post.\n") {
			t.Errorf("runbook=%v:\n%s", runbook, got)
		}
	}
}

func TestTheWholeLongActionIsOnTheTicket(t *testing.T) {
	a := longRule(false)
	a.Annotations["action"] = strings.Repeat("Check one thing. ", 200) + "The last step."
	d, _ := postHook(t)
	for name, h := range map[string]fakeHolmes{"analysed": {an: Analysis{RootCause: "x", Short: goodShort()}}, "failed": {err: errors.New("down")}} {
		j := &recordingJira{fakeJira: fakeJira{key: "OPS-1"}}
		_ = NewPipeline(h, fakePatcher{}, j, &fakeGH{}, d, silentLogger()).Handle(context.Background(), a)
		if !strings.Contains(j.written, a.Annotations["action"]) {
			t.Errorf("%s: action not on the ticket", name)
		}
	}
}

type recordingJira struct {
	fakeJira
	written string
}

func (r *recordingJira) Upsert(ctx context.Context, a Alert, an Analysis) (IssueKey, error) {
	r.written = an.RootCause
	return r.fakeJira.Upsert(ctx, a, an)
}

func TestALongActionStaysShortInEveryCase(t *testing.T) {
	pr := PRLink("https://github.com/example/" + strings.Repeat("r", 60) + "/pull/12345")
	for bits := range 1 << 7 {
		a := longRule(bits&32 != 0)
		a.Labels["namespace"], a.Labels["pod"] = strings.Repeat("n", 63), strings.Repeat("p", 200)
		short := goodShort()
		for _, f := range []*string{&short.Problem, &short.Affected, &short.Cause, &short.Unknown} {
			*f = strings.Repeat("everyone waits_", 30)
		}
		p := Post{Short: short, Growth: strings.Repeat("grew ", 20), Lost: bits&1 != 0, Ended: bits&2 != 0, Unsaved: bits&4 != 0}
		if bits&8 != 0 {
			p.Short, p.Failed = nil, true
		}
		var link *PRLink
		if bits&16 != 0 {
			link = &pr
		}
		ticket := testLink
		if bits&64 != 0 {
			ticket = noTicket
		}
		got := p.text(a, ticket, link)
		if n := utf8.RuneCountInString(got); n > maxPostRunes {
			t.Errorf("case %07b: %d characters:\n%s", bits, n, got)
		}
		if strings.Contains(got, causeLead) && !strings.Contains(got, "\nThe AI is not sure about this cause.\n") {
			t.Errorf("case %07b lost the doubt:\n%s", bits, got)
		}
		loss := Post{DataLoss: true}.text(a, ticket, nil)
		if n := utf8.RuneCountInString(loss); n > maxPostRunes {
			t.Errorf("case %07b: data loss %d characters:\n%s", bits, n, loss)
		}
		if link != nil && !strings.Contains(got, string(pr)) {
			t.Errorf("case %07b lost the link:\n%s", bits, got)
		}
	}
}

func TestTheSuggestionIsClaimedOnlyWhenThereIsOne(t *testing.T) {
	down := postAlert()
	down.Labels["alertname"] = "ShopDown"
	for _, step := range []string{"", "none", "None."} {
		short := goodShort()
		short.NextStep = step
		for _, a := range []Alert{postAlert(), down} {
			if got := (Post{Short: short}).text(a, testLink, nil); strings.Contains(got, "suggestion") {
				t.Errorf("%q:\n%s", step, got)
			}
		}
		if got := short.ticketText(); strings.Contains(got, "suggestion") {
			t.Errorf("%q:\n%s", step, got)
		}
	}
}

type existingPRGH struct{}

func (existingPRGH) OpenPR(context.Context, Patch, IssueKey) (PRLink, error) {
	return prURL, fmt.Errorf("%w: fix/ai-sre/ops-1", ErrBranchExists)
}

func TestAnExistingPullRequestIsNamedOnceAndCounted(t *testing.T) {
	var comments []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/comment") {
			comments = append(comments, string(body))
			w.WriteHeader(http.StatusCreated)
		}
	}))
	defer srv.Close()
	jira := NewJiraClient(srv.URL, "e", "t", "OPS", "Task", srv.Client())
	p := NewPipeline(fakeHolmes{}, fakePatcher{}, jira, existingPRGH{}, &fakeDiscord{}, silentLogger())
	for _, rationale := range []string{"raise the limit", "raise the limit again"} {
		p.keepProposal(context.Background(), silentLogger(), "OPS-1", false, &Patch{Rationale: rationale}, prURL, true)
	}
	if len(comments) != 1 || !strings.Contains(comments[0], prURL) || strings.Contains(comments[0], "not opened") {
		t.Fatalf("comments: %q", comments)
	}
	if n := jira.noisy["OPS-1"].count; n != 1 {
		t.Fatalf("count = %d", n)
	}
	jira.noisy["OPS-2"] = noisyState{count: maxNoisyCommentsPerTicket}
	p.keepProposal(context.Background(), silentLogger(), "OPS-2", false, &Patch{Rationale: "r"}, "", false)
	if len(comments) != 1 {
		t.Fatalf("over the ceiling: %q", comments)
	}
}

func TestTheRulesOwnSafeAddressStays(t *testing.T) {
	a := postAlert()
	a.Annotations["action"] = "Open https://grafana.example.com/d/shop_a?var=x_y. Not http://10.0.0.1/x or https://user@evil.example/x"
	got := Post{Short: goodShort()}.text(a, testLink, nil)
	want := "Next: Open https://grafana.example.com/d/shop_a?var=x_y. Not (link) or (link)."
	if !strings.Contains(got, "\n"+want+"\n") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestAFailureReasonIsTrue(t *testing.T) {
	for want, err := range map[string]error{
		"refused":                            holmesStatusError(401),
		"the investigator returned an error": holmesStatusError(504),
		"it was cancelled":                   fmt.Errorf("post: %w", context.Canceled),
		"could not be reached":               &net.OpError{Op: "dial", Err: errors.New("refused")},
		"its answer could not be read":       errHolmesResponse,
		"an unexpected error":                errors.New("boom"),
	} {
		if got := postFailReason(err); got != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
}

func TestAnEndedAlertIsNotSaidToBeFiring(t *testing.T) {
	a := postAlert()
	delete(a.Annotations, "summary")
	if got := (Post{Ended: true}).text(a, testLink, nil); strings.Contains(got, "is firing") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestALongActionWithNowhereToPointIsNotQuoted(t *testing.T) {
	got := Post{Short: goodShort()}.text(longRule(false), noTicket, nil)
	want := "\nNext: do not act yet. This rule's first step is too long for a post; ask an agent for it.\n"
	if !strings.Contains(got, want) || strings.Contains(got, "Open the shop") || strings.Contains(got, "Do not delete") {
		t.Fatalf("got:\n%s", got)
	}
}

// jiraThat answers like a Jira holding OPS-1, or none, whose writes fail.
func jiraThat(t *testing.T, existing bool, status int) *JiraClient {
	return jiraHolding(t, existing, "new", status)
}

// jiraHolding has its ticket, if any, in the given status category.
func jiraHolding(t *testing.T, existing bool, category string, status int) *JiraClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case status == 0 || r.Method == http.MethodPost:
			w.WriteHeader(max(status, http.StatusInternalServerError))
			if status != 0 {
				return
			}
		case strings.HasSuffix(r.URL.Path, "/search/jql") && existing:
			_, _ = w.Write([]byte(`{"issues":[{"key":"OPS-1","fields":{"status":{"statusCategory":{"key":"` + category + `"}}}}]}`))
		case strings.HasSuffix(r.URL.Path, "/search/jql"):
			_, _ = w.Write([]byte(`{"issues":[]}`))
		default:
			_, _ = w.Write([]byte(`{"fields":{"status":{"statusCategory":{"key":"` + category + `"}}}}`))
		}
	}))
	t.Cleanup(srv.Close)
	return NewJiraClient(srv.URL, "e", "t", "OPS", "Task", srv.Client())
}

func TestAPostKeepsTheTicketThatOnlyFailedToTakeTheReport(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError} {
		d, posts := postHook(t)
		p := NewPipeline(fakeHolmes{an: Analysis{RootCause: "x", Short: goodShort()}}, fakePatcher{}, jiraThat(t, true, status), &fakeGH{}, d, silentLogger())
		_ = p.Handle(context.Background(), postAlert())
		got := posts()[0]
		if !strings.Contains(got, "\n"+askAgent+"\nTicket: ") || !strings.Contains(got, "/browse/OPS-1)\nThe ticket may lack this report.") || strings.Contains(got, "suggestion") {
			t.Errorf("%d:\n%s", status, got)
		}
		if len(p.active) != 0 {
			t.Errorf("%d: tracked %v, so a repeat would not retry", status, p.active)
		}

		d, posts = postHook(t)
		p = NewPipeline(fakeHolmes{err: errors.New("down")}, fakePatcher{}, jiraThat(t, true, status), &fakeGH{}, d, silentLogger())
		_ = p.Handle(context.Background(), postAlert())
		if got := strings.Join(posts(), "\n"); !strings.Contains(got, "OPS-1 could not record this alert") {
			t.Errorf("%d failed investigation:\n%s", status, got)
		}
	}
}

func TestAClosedTicketThatCannotBeReopenedAsksAPerson(t *testing.T) {
	d, posts := postHook(t)
	p := NewPipeline(fakeHolmes{an: Analysis{RootCause: "x", Short: goodShort()}}, fakePatcher{}, jiraHolding(t, true, "done", http.StatusInternalServerError), &fakeGH{}, d, silentLogger())
	_ = p.Handle(context.Background(), postAlert())
	if got := posts()[0]; !strings.Contains(got, "\n"+askAgent+"\nTicket: ") || !strings.Contains(got, "/browse/OPS-1)"+fullTicket) {
		t.Errorf("got:\n%s", got)
	}
}

func TestAPostDoesNotSayThereIsNoTicketWhenItCannotTell(t *testing.T) {
	for name, jira := range map[string]*JiraClient{
		"all of jira down": jiraThat(t, false, 0),
		"create fails":     jiraThat(t, false, http.StatusInternalServerError),
	} {
		d, posts := postHook(t)
		p := NewPipeline(fakeHolmes{an: Analysis{RootCause: "x", Short: goodShort()}}, fakePatcher{}, jira, &fakeGH{}, d, silentLogger())
		_ = p.Handle(context.Background(), postAlert())
		got := posts()[0]
		if !strings.HasSuffix(got, "\nNext: please ask an agent to look at this.\nThe ticket could not be written.") || strings.Contains(got, "no ticket") {
			t.Errorf("%s:\n%s", name, got)
		}
	}
}

func TestAnEndedAlertIsNotSaidToHaveEndedByItself(t *testing.T) {
	pr := PRLink(prURL)
	p := Post{Short: goodShort(), Ended: true}
	if got := p.text(postAlert(), testLink, nil); !strings.Contains(got, "\nNothing to do, the alert has ended.\n") {
		t.Errorf("got:\n%s", got)
	}
	if got := p.text(postAlert(), testLink, &pr); !strings.Contains(got, "\nThe alert has ended. Next: ") {
		t.Errorf("got:\n%s", got)
	}
}

func TestOnlyAFailedDialIsCalledUnreachable(t *testing.T) {
	lost := &url.Error{Op: "Post", URL: "u", Err: io.ErrUnexpectedEOF}
	reset := &url.Error{Op: "Post", URL: "u", Err: &net.OpError{Op: "read", Err: errors.New("reset")}}
	dns := &url.Error{Op: "Post", URL: "u", Err: &net.DNSError{Err: "no such host"}}
	proxy := &url.Error{Op: "Post", URL: "u", Err: &net.OpError{Op: "proxyconnect", Err: errors.New("refused")}}
	for _, err := range []error{lost, reset} {
		if got := postFailReason(err); got != "the connection failed" {
			t.Errorf("%v: %q", err, got)
		}
		if got := failureReason(err); strings.Contains(got, "could not be reached") {
			t.Errorf("%v: %q", err, got)
		}
	}
	for _, err := range []error{dns, proxy} {
		if got := postFailReason(err); got != "could not be reached" {
			t.Errorf("%v: %q", err, got)
		}
	}
}

func TestTheLocationGoesBeforeTheDoubt(t *testing.T) {
	a := postAlert()
	a.Labels["pod"], a.Labels["namespace"] = strings.Repeat("p", 60), strings.Repeat("n", 60)
	a.Annotations["summary"] = strings.Repeat("word ", 23) + "end."
	a.Annotations["action"] = strings.Repeat("step ", 39) + "end."
	short := goodShort()
	short.Affected = "the shop"
	short.Cause = strings.Repeat("full ", 21) + "disk."
	got := Post{Short: short}.text(a, testLink, nil)
	if !strings.Contains(got, "\nThe AI is not sure about this cause.\n") || strings.Contains(got, "Where:") {
		t.Fatalf("%d:\n%s", utf8.RuneCountInString(got), got)
	}
}

func TestTheDataLossResolvePostKeepsTheRulesAction(t *testing.T) {
	a := postAlert()
	a.Annotations["action"] = "Do not restart the server; restore first."
	got := Post{DataLoss: true}.text(a, testLink, nil)
	if !strings.Contains(got, "\nNext: Do not restart the server; restore first. Then check that the data is restored and close the ticket.\n") {
		t.Errorf("got:\n%s", got)
	}
	got = Post{DataLoss: true}.text(longRule(true), testLink, nil)
	if !strings.Contains(got, "\nNext: open the runbook.") || !strings.Contains(got, "\nRunbook: https://") {
		t.Errorf("long:\n%s", got)
	}
	got = Post{DataLoss: true}.text(longRule(false), testLink, nil)
	if !strings.Contains(got, "\nNext: do not act yet.") || strings.Contains(got, "on the ticket") {
		t.Errorf("long, no runbook:\n%s", got)
	}
}
