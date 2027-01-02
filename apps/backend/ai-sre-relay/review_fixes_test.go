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

func TestALongActionWithNowhereToPointIsCutAtASentence(t *testing.T) {
	got := Post{Short: goodShort()}.text(longRule(false), noTicket, nil)
	for _, want := range []string{"Next: Open the shop dashboard first. Do not delete the volume.", "Never restart the database.", "(This step is cut short here.)"} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "runbook") || strings.Contains(got, "…") || utf8.RuneCountInString(got) > maxPostRunes {
		t.Errorf("got:\n%s", got)
	}
	if got := (Post{Short: goodShort()}).text(longRule(true), noTicket, nil); !strings.Contains(got, "\nNext: open the runbook.") || !strings.Contains(got, "\nRunbook: https://") {
		t.Errorf("runbook:\n%s", got)
	}
	a := longRule(false)
	a.Annotations["action"] = strings.Repeat("Do not restart the server now. ", 12)
	if got := (Post{Short: goodShort()}).text(a, noTicket, nil); !strings.Contains(got, "Next: do not act yet.") || utf8.RuneCountInString(got) > maxPostRunes {
		t.Errorf("warnings alone:\n%s", got)
	}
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

func TestAWrappedWarningIsNotCutInTwo(t *testing.T) {
	a := longRule(false)
	a.Annotations["action"] = "Open the dashboard. Do not restart the server\nuntil the backup is done. " + strings.Repeat("Read one more line of the log. ", 8)
	got := Post{Short: goodShort()}.text(a, noTicket, nil)
	if !strings.Contains(got, "Do not restart the server until the backup is done.") {
		t.Fatalf("got:\n%s", got)
	}
}
