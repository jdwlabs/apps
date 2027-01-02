package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestALongActionIsNeverCut(t *testing.T) {
	a := ruled()
	a.Annotations["action"] = strings.Repeat("Do not delete the volume until the backup is confirmed. ", 6)
	if utf8.RuneCountInString(a.Annotations["action"]) <= maxFallbackAction {
		t.Fatal("fixture is not over the action limit")
	}
	got := Post{Short: goodShort()}.text(a, testLink, nil)
	if strings.Contains(got, "Do not delete") || strings.Contains(got, "…") || !strings.Contains(got, "\n"+longAction+"\n") {
		t.Fatalf("got:\n%s", got)
	}
	if !strings.Contains(got, "Runbook: https://docs.example.com/runbooks/shop.md#step_1") {
		t.Fatalf("runbook missing:\n%s", got)
	}
}

func TestTheActionStaysWhenDataIsLostOrAFixIsProposed(t *testing.T) {
	a := postAlert()
	a.Annotations["action"] = "Do not restart the server; restore from the archive first."
	pr := PRLink("https://github.com/example/platform/pull/9")
	for name, tc := range map[string]struct {
		p    Post
		pr   *PRLink
		want string
	}{
		"lost":      {Post{Short: goodShort(), Lost: true}, nil, "Next: Do not restart the server; restore from the archive first. Then check that the data is restored."},
		"pr":        {Post{Short: goodShort()}, &pr, "Next: Do not restart the server; restore from the archive first. A fix is proposed: " + string(pr)},
		"lost+pr":   {Post{Short: goodShort(), Lost: true}, &pr, "Next: Do not restart the server; restore from the archive first. Then check that the data is restored. A fix is proposed: " + string(pr)},
		"lost+end":  {Post{Short: goodShort(), Lost: true, Ended: true}, nil, "It stopped alerting, but the data may still be lost. Do not restart the server; restore from the archive first. Then check that the data is restored."},
		"lost only": {Post{Short: goodShort(), Lost: true}, nil, "Then check that the data is restored."},
	} {
		alert := a
		if name == "lost only" {
			alert = postAlert()
			tc.want = "Next: check that the data is restored."
		}
		if got := tc.p.text(alert, testLink, tc.pr); !strings.Contains(got, tc.want) {
			t.Errorf("%s: want %q:\n%s", name, tc.want, got)
		}
	}
}

func TestWithoutATicketThePostAsksAPerson(t *testing.T) {
	for name, p := range map[string]Post{"short": {Short: goodShort()}, "none": {}} {
		got := p.text(postAlert(), noTicket, nil)
		if !strings.Contains(got, "\n"+askAgent+"\n") || strings.Contains(got, "nothing for you") {
			t.Errorf("%s:\n%s", name, got)
		}
	}
	down := postAlert()
	down.Labels["alertname"] = "ShopDown"
	if got := (Post{Short: goodShort()}).text(down, noTicket, nil); !strings.Contains(got, "\n"+checkWork+orAskAgent+"\n") {
		t.Errorf("switched off:\n%s", got)
	}
	got := Post{Short: goodShort(), Lost: true}.text(postAlert(), noTicket, nil)
	if !strings.Contains(got, "check that the data is restored.") {
		t.Errorf("lost:\n%s", got)
	}
}

func TestAdviceIsCaughtAfterCleaning(t *testing.T) {
	for _, text := range []string{
		"Re\u200bstart the server",
		"The pod is stuck, `delete` it.",
		"It hung: **restart** the pod",
		"Try restarting the pod",
		"Consider scaling it back up",
		"Power on the server",
		"Recommend restoring the volume",
		"Suggest to drain the node",
		"You could restore the volume",
		"Restart in safe mode",
		"Scale in the shop",
		"Switch on the server",
	} {
		short := goodShort()
		short.Cause = text
		got := Post{Short: short}.text(postAlert(), testLink, nil)
		if !strings.Contains(got, "\n"+causeLeft+"\n") {
			t.Errorf("%q:\n%s", text, got)
		}
	}
}

func TestNounCausesAndAMissingSecretPass(t *testing.T) {
	for _, cause := range []string{
		"Restart loop caused by a missing secret.",
		"Restore job ran out of disk.",
		"Increase in latency after the deploy.",
		"Drop in traffic to the shop.",
		"Start-up failed because the disk was full.",
		"Run of failed probes from one node.",
		"Cannot find secret db-password.",
	} {
		short := goodShort()
		short.Cause = cause
		got := Post{Short: short}.text(postAlert(), testLink, nil)
		if !strings.Contains(got, "Probable cause (AI): "+cause) {
			t.Errorf("%q refused:\n%s", cause, got)
		}
	}
	short := goodShort()
	short.Cause = "Cannot find the cause."
	if got := (Post{Short: short}).text(postAlert(), testLink, nil); !strings.Contains(got, "\nCause not found.\n") {
		t.Errorf("got:\n%s", got)
	}
	short.Cause = "It hung, restart it."
	for _, link := range []string{testLink, noTicket} {
		got := Post{Short: short}.text(postAlert(), link, nil)
		if !strings.Contains(got, "\n"+causeLeft+"\n") {
			t.Errorf("%s:\n%s", link, got)
		}
	}
}

func TestThePostTellsAMissingShortFormFromAFailure(t *testing.T) {
	got := Post{HasReport: true}.text(postAlert(), testLink, nil)
	if !strings.Contains(got, "\n"+noShort+reportThere+"\n") {
		t.Errorf("missing short:\n%s", got)
	}
	got = Post{HasReport: true, Unsaved: true}.text(postAlert(), testLink, nil)
	if !strings.Contains(got, "\n"+noShort+"\n") || strings.Contains(got, "on the ticket.") {
		t.Errorf("unsaved report:\n%s", got)
	}
	got = Post{Failed: true, FailReason: "timed out"}.text(postAlert(), testLink, nil)
	if !strings.Contains(got, "\nThe investigation failed: timed out.\n") {
		t.Errorf("failed:\n%s", got)
	}
	got = Post{}.text(postAlert(), testLink, nil)
	if !strings.Contains(got, "\n"+noUsable+"\n") {
		t.Errorf("none:\n%s", got)
	}
}

func TestAnIncompleteShortWithoutAReportIsAskedAgain(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]string{"analysis": `<summary>{"confidence":"low"}</summary>`})
	}))
	defer srv.Close()
	_, err := NewHolmesClient(srv.URL, "m", srv.Client()).Investigate(context.Background(), postAlert())
	if err == nil || calls != investigateAttempts {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestACompleteShortWithoutAReportIsKeptAfterTheRetry(t *testing.T) {
	reply := `<summary>{"problem":"p","affected":"a","cause":"c","confidence":"high"}</summary>` + "\n<tool_call>x</tool_call>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"analysis": reply})
	}))
	defer srv.Close()
	an, err := NewHolmesClient(srv.URL, "m", srv.Client()).Investigate(context.Background(), postAlert())
	if err != nil || an.Short == nil || !an.Short.complete() {
		t.Fatalf("short=%v err=%v", an.Short, err)
	}
}

func TestAProposalThatIsNotAPullRequestIsKept(t *testing.T) {
	var comments []string
	jira := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/comment") {
			comments = append(comments, string(body))
			w.WriteHeader(http.StatusCreated)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/search/jql") {
			_, _ = w.Write([]byte(`{"issues":[]}`))
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/issue" {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"key":"OPS-1"}`))
			return
		}
		_, _ = w.Write([]byte(`{"fields":{"status":{"statusCategory":{"key":"new"}}}}`))
	}))
	defer jira.Close()
	d, _ := postHook(t)
	p := NewPipeline(fakeHolmes{an: Analysis{RootCause: "the disk filled", Short: goodShort()}},
		fakePatcher{p: &Patch{Rationale: "raise the memory limit", Confidence: 0.8}},
		NewJiraClient(jira.URL, "e", "t", "OPS", "Task", jira.Client()),
		repoRejectingGH{}, d, silentLogger())
	if err := p.Handle(context.Background(), postAlert()); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(comments, "\n")
	if !strings.Contains(joined, "raise the memory limit") || !strings.Contains(joined, "0.80") {
		t.Fatalf("ticket comments: %s", joined)
	}

	var logged bytes.Buffer
	p = NewPipeline(fakeHolmes{an: Analysis{RootCause: "the disk filled", Short: goodShort()}},
		fakePatcher{p: &Patch{Rationale: "raise the memory limit", Confidence: 0.8}},
		fakeJiraErr{}, repoRejectingGH{}, d, slog.New(slog.NewJSONHandler(&logged, nil)))
	_ = p.Handle(context.Background(), postAlert())
	if !strings.Contains(logged.String(), "raise the memory limit") {
		t.Fatalf("log: %s", logged.String())
	}
}

func TestAFailedInvestigationNamesAShortReason(t *testing.T) {
	if got := postFailReason(errors.New("dial tcp 10.0.0.1: connection refused")); got != "could not be reached" {
		t.Fatalf("got %q", got)
	}
	d := &fakeDiscord{}
	j := &fakeJira{key: "OPS-2"}
	p := NewPipeline(fakeHolmes{err: errors.New("empty")}, fakePatcher{}, j, &fakeGH{}, d, silentLogger())
	_ = p.Handle(context.Background(), Alert{Fingerprint: "other", Status: statusFiring, Labels: map[string]string{"alertname": "Other"}})
	j.key = "OPS-1"
	_ = p.Handle(context.Background(), postAlert())
	if d.lastAnalysis.Post == nil || !d.lastAnalysis.Post.Failed {
		t.Fatalf("post = %+v", d.lastAnalysis.Post)
	}
}

func TestAStepIsWholeAndThePostShortInEveryCase(t *testing.T) {
	step := strings.TrimSpace(strings.Repeat("Do not restart it. ", 11))
	pr := PRLink("https://github.com/example/" + strings.Repeat("r", 60) + "/pull/12345")
	for bits := range 1 << 5 {
		a := ruled()
		a.Annotations["action"] = step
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
		got := p.text(a, testLink, link)
		if n := utf8.RuneCountInString(got); n > maxPostRunes {
			t.Errorf("case %05b: %d characters", bits, n)
		}
		if over := p.Ended && !p.Lost && link == nil; !over && !strings.Contains(got, step) {
			t.Errorf("case %05b lost the step:\n%s", bits, got)
		}
		if link != nil && !strings.Contains(got, string(pr)) {
			t.Errorf("case %05b lost the link:\n%s", bits, got)
		}
	}
}
