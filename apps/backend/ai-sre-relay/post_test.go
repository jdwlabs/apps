package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func postAlert() Alert {
	return Alert{
		Fingerprint: "fp1", Status: statusFiring, StartsAt: "2026-01-01T01:00:00Z",
		Labels:      map[string]string{"alertname": "ShopSlow", "severity": "critical", "namespace": "shop", "pod": "web-0", "instance": "10.1.2.3:9100"},
		Annotations: map[string]string{"summary": "The shop answers slowly"},
	}
}

func goodShort() *shortAnswer {
	return &shortAnswer{
		Problem: "The shop cannot take orders", Affected: "Everyone using the shop",
		Cause: "The web server ran out of memory.", Confidence: "medium", Evidence: "its restart reason",
		NextStep: "Check the memory use",
	}
}

const testLink = "Ticket: [OPS-1](https://j.example/browse/OPS-1)"

// ruled is an alert carrying every annotation the rules are written with.
func ruled() Alert {
	a := postAlert()
	a.Annotations = map[string]string{
		"summary": "The shop answers slowly", "description": "probe failed",
		"action": "nothing yet", "resolved_summary": "The shop answers again",
		"runbook_url": "https://docs.example.com/runbooks/shop.md#step_1",
	}
	return a
}

// postHook is a real notifier whose posts are kept.
func postHook(t *testing.T) (*DiscordNotifier, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var posts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Embeds []discordEmbed }
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		posts = append(posts, body.Embeds[0].Description)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	return NewDiscordNotifier(srv.URL, "https://example.atlassian.net", srv.Client()), func() []string {
		mu.Lock()
		defer mu.Unlock()
		return posts
	}
}

type holmesFunc func(context.Context, Alert) (Analysis, error)

func (f holmesFunc) Investigate(ctx context.Context, a Alert) (Analysis, error) { return f(ctx, a) }

func TestPostKeepsItsOrder(t *testing.T) {
	got := Post{Short: goodShort()}.text(postAlert(), testLink, nil)
	want := "🔴 CRITICAL: The shop cannot take orders.\n" +
		"Affected: Everyone using the shop\n" +
		"Probable cause (AI): The web server ran out of memory.\n" +
		"The AI is not sure about this cause.\n" +
		leaveIt + suggested + "\n" + testLink
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestTheHeadlineIsTheRulesOwnWhenItsTextsWereWritten(t *testing.T) {
	const own, model = "CRITICAL: The shop answers slowly.\n", "CRITICAL: The shop cannot take orders.\n"
	for name, c := range map[string]struct {
		action, summary, want string
	}{
		"step and summary": {"Read the shop's log.", "The shop answers slowly", own},
		"no step":          {"", "The shop answers slowly", model},
		"no summary":       {"Read the shop's log.", "", model},
	} {
		a := postAlert()
		a.Annotations = map[string]string{"action": c.action, "summary": c.summary}
		if got := (Post{Short: goodShort()}).text(a, testLink, nil); !strings.Contains(got, c.want) {
			t.Errorf("%s:\n%s", name, got)
		}
	}
}

func TestPostSaysWhatCouldNotBeFoundOnlyWhenThereIsSomething(t *testing.T) {
	short := goodShort()
	short.Unknown = "what filled the memory"
	got := Post{Short: short}.text(postAlert(), testLink, nil)
	if !strings.Contains(got, "\nCould not find out: what filled the memory.\nNext: ") {
		t.Fatalf("got:\n%s", got)
	}
	for _, empty := range []string{"", "none", "Nothing."} {
		short.Unknown = empty
		if got := (Post{Short: short}).text(postAlert(), testLink, nil); strings.Contains(got, "Could not find out") {
			t.Errorf("unknown %q left a line:\n%s", empty, got)
		}
	}
}

func TestPostSaysCauseNotFoundAndEnded(t *testing.T) {
	short := goodShort()
	short.Cause, short.Confidence, short.Evidence, short.NextStep = "not found", "low", "", "none"
	got := Post{Short: short}.text(postAlert(), testLink, nil)
	for _, want := range []string{"\nCause not found.\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	got = Post{Short: short, Ended: true}.text(postAlert(), testLink, nil)
	if !strings.Contains(got, "\nNothing to do, the alert has ended.\n") {
		t.Errorf("got:\n%s", got)
	}
}

func TestPostWithoutAUsableShortAnswerIsBuiltByTheRelay(t *testing.T) {
	unsure := goodShort()
	unsure.Confidence = "quite"
	partial := goodShort()
	partial.Affected = ""
	want := "🔴 CRITICAL: The shop answers slowly.\n" +
		"Where: web-0 (shop)\n" +
		"The AI gave no usable answer.\n" +
		"Next: nothing for you, the agents look at it by hand.\n" + testLink
	for name, short := range map[string]*shortAnswer{"none": nil, "bad confidence": unsure, "part missing": partial} {
		if got := (Post{Short: short}).text(postAlert(), testLink, nil); got != want {
			t.Errorf("%s:\n%s", name, got)
		}
	}
}

func TestAllClearIsOneLine(t *testing.T) {
	at := time.Date(2026, 1, 1, 2, 11, 0, 0, time.UTC)
	bare := postAlert()
	bare.Annotations = nil
	got := Post{AllClear: true, At: at}.text(bare, testLink, nil)
	if want := "🟢 Over: ShopSlow. Where: web-0 (shop). (lasted 1 hour 11 minutes) " + testLink; got != want {
		t.Fatalf("got %q", got)
	}
}

func TestSplitShortLeavesAnUnreadableBlockAlone(t *testing.T) {
	for _, in := range []string{"report", "<summary>\n{broken}\n</summary>\nreport", `<summary>{"problem": 1}</summary>`, `<summary>{"problem": "cut`} {
		if short, rest := splitShort(in); short != nil || rest != in {
			t.Errorf("%q: short=%v rest=%q", in, short, rest)
		}
	}
}

func TestAnInvestigationReachesDiscordShortAndTheTicketInFull(t *testing.T) {
	reply := "Let me summarize.\n\n<summary>\n```json\n" +
		`{"problem":"The shop cannot take orders","affected":"Shop users","cause":"Out of memory.","confidence":"high","evidence":"the restart reason","unknown":"","next_step":"none"}` +
		"\n```\n</summary>\n\n## Root cause\n\nThe server ran out of memory.\n\n- << {\"type\": \"promql\", \"tool_name\": \"q\"} >>\n<tool_call>x</tool_call>"
	holmes := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"analysis": reply})
	}))
	defer holmes.Close()
	var sent []byte
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer hook.Close()

	an, err := NewHolmesClient(holmes.URL, "m", holmes.Client()).Investigate(context.Background(), postAlert())
	if err != nil {
		t.Fatal(err)
	}
	want := "## Summary\n\n- Problem: The shop cannot take orders\n- Affected: Shop users\n- Cause: Out of memory.\n- How sure: high\n" +
		"- Evidence: the restart reason\n\n## Root cause\n\nThe server ran out of memory."
	if an.RootCause != want {
		t.Fatalf("ticket text = %q", an.RootCause)
	}

	an.Post = &Post{Short: an.Short}
	d := NewDiscordNotifier(hook.URL, "https://j.example", hook.Client())
	if err := d.Notify(context.Background(), postAlert(), an, "OPS-1", nil, nil); err != nil {
		t.Fatal(err)
	}
	var body struct {
		Embeds          []discordEmbed      `json:"embeds"`
		AllowedMentions map[string][]string `json:"allowed_mentions"`
	}
	if err := json.Unmarshal(sent, &body); err != nil {
		t.Fatal(err)
	}
	e := body.Embeds[0]
	if e.Title != "" || len(e.Fields) != 0 || !strings.HasPrefix(e.Description, "🔴 CRITICAL: The shop cannot take orders.\n") ||
		!strings.HasSuffix(e.Description, testLink) {
		t.Fatalf("embed = %+v", e)
	}
	if parse, ok := body.AllowedMentions["parse"]; !ok || len(parse) != 0 {
		t.Fatalf("mentions are allowed: %s", sent)
	}
}

func TestPipelineTellsThePostWhenTheAlertEndedMeanwhile(t *testing.T) {
	d := &fakeDiscord{}
	p := NewPipeline(fakeHolmes{an: Analysis{RootCause: "x", Short: goodShort()}}, fakePatcher{}, &fakeJira{key: "OPS-1"}, &fakeGH{}, d, silentLogger())
	a := postAlert()
	end := p.beginInvestigation(a)
	gone := a
	gone.Status = statusResolved
	if !p.holdResolve(gone) || !p.endedMeanwhile(a) {
		t.Fatal("a held resolve must count as ended")
	}
	p.markFiringLocked(a)
	if p.endedMeanwhile(a) {
		t.Fatal("a re-fire must withdraw it")
	}
	end(context.Background())
	if err := p.Handle(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if post := d.lastAnalysis.Post; post == nil || post.Ended || post.Short == nil {
		t.Fatalf("post = %+v", post)
	}
}

func TestFallbackPostUsesTheAlertsAnnotations(t *testing.T) {
	want := "🔴 CRITICAL: The shop answers slowly.\n" +
		"Where: web-0 (shop)\n" +
		"The AI gave no usable answer.\n" +
		"Next: nothing yet.\n" +
		"Runbook: https://docs.example.com/runbooks/shop.md#step_1\n" + testLink
	if got := (Post{}).text(ruled(), testLink, nil); got != want {
		t.Fatalf("got:\n%s", got)
	}
}

func TestPostNamesThePullRequest(t *testing.T) {
	pr := PRLink("https://github.com/jdwlabs/platform/pull/9")
	for name, p := range map[string]Post{"short": {Short: goodShort()}, "fallback": {}} {
		if got := p.text(ruled(), testLink, &pr); !strings.Contains(got, "\nNext: nothing yet. A fix is proposed: "+string(pr)+"\n") {
			t.Errorf("%s:\n%s", name, got)
		}
	}
	got := Post{Short: goodShort(), Ended: true}.text(ruled(), testLink, &pr)
	if !strings.Contains(got, "The alert has ended. Next: nothing yet. A fix is proposed: "+string(pr)) {
		t.Errorf("ended:\n%s", got)
	}
	bare := postAlert()
	if got := (Post{Short: goodShort()}).text(bare, testLink, &pr); !strings.Contains(got, "\nNext: review the proposed fix: "+string(pr)+"\n") {
		t.Errorf("no action:\n%s", got)
	}
}

func TestAllClearPrefersTheRuleAuthorsWords(t *testing.T) {
	at := time.Date(2026, 1, 1, 1, 11, 0, 0, time.UTC)
	a := ruled()
	post := Post{AllClear: true, At: at}
	if got, want := post.text(a, testLink, nil), "🟢 The shop answers again. Where: web-0 (shop). (lasted 11 minutes) "+testLink; got != want {
		t.Errorf("got %q", got)
	}
	delete(a.Annotations, "resolved_summary")
	if got, want := post.text(a, testLink, nil), "🟢 Over: The shop answers slowly. Where: web-0 (shop). (lasted 11 minutes) "+testLink; got != want {
		t.Errorf("got %q", got)
	}
	delete(a.Annotations, "summary")
	if got := post.text(a, testLink, nil); !strings.HasPrefix(got, "🟢 Over: ShopSlow. ") {
		t.Errorf("got %q", got)
	}
}

func TestTheModelGetsTheAlertsAnnotations(t *testing.T) {
	ask := buildAsk(ruled())
	for _, want := range []string{
		"Summary: The shop answers slowly\n", "Action: nothing yet\n", "Resolved summary: The shop answers again\n",
		"Runbook URL: https://docs.example.com/runbooks/shop.md#step_1\n", "Description: probe failed\n",
	} {
		if !strings.Contains(ask, want) {
			t.Errorf("ask is missing %q", want)
		}
	}
}

func TestWithJiraDownTheFullReportIsInTheLogAndThePostSaysSo(t *testing.T) {
	report := "## Root cause\n\n" + strings.Repeat("A long finding with its evidence.\n", 600) + "Last line."
	holmes := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"analysis": report + "\n<< {\"type\": \"promql\", \"tool_name\": \"q\"} >>"})
	}))
	defer holmes.Close()
	var sent []byte
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer hook.Close()

	var logged bytes.Buffer
	p := NewPipeline(NewHolmesClient(holmes.URL, "m", holmes.Client()), fakePatcher{}, fakeJiraErr{}, &fakeGH{},
		NewDiscordNotifier(hook.URL, "https://j.example", hook.Client()), slog.New(slog.NewJSONHandler(&logged, nil)))
	if err := p.Handle(context.Background(), ruled()); err != nil {
		t.Fatal(err)
	}

	var got string
	for _, line := range strings.Split(logged.String(), "\n") {
		var entry struct{ Report string }
		if json.Unmarshal([]byte(line), &entry) == nil && entry.Report != "" {
			got = entry.Report
		}
	}
	if got != report {
		t.Fatalf("logged %d bytes of %d", len(got), len(report))
	}
	if !strings.Contains(string(sent), "The ticket could not be written.") {
		t.Fatalf("post = %s", sent)
	}
}

func TestOnlyDoubtIsSaidAndACauseNeverReadsAsAFact(t *testing.T) {
	for confidence, doubted := range map[string]bool{"high": false, "medium": true, "low": true} {
		short := goodShort()
		short.Confidence = confidence
		got := Post{Short: short}.text(postAlert(), testLink, nil)
		if !strings.Contains(got, "\nProbable cause (AI): ") || strings.Contains(got, "How sure") ||
			strings.Contains(got, "\nThe AI is not sure about this cause.\n") != doubted ||
			strings.Contains(got, "its restart reason") {
			t.Errorf("%s:\n%s", confidence, got)
		}
	}
}

func TestNoUsableAnswerNeverSendsTheReaderToTheLog(t *testing.T) {
	got := Post{}.text(postAlert(), testLink, nil)
	if !strings.Contains(got, "\nThe AI gave no usable answer.\nNext: nothing for you, the agents look at it by hand.\n") || strings.Contains(got, "log") {
		t.Errorf("got:\n%s", got)
	}
	got = Post{}.text(postAlert(), noTicket, nil)
	if !strings.Contains(got, "\nThe AI gave no usable answer.\n"+askAgent+"\n") || strings.Contains(got, "log") {
		t.Errorf("got:\n%s", got)
	}
	got = Post{Lost: true}.text(postAlert(), testLink, nil)
	if !strings.Contains(got, "check that the data is restored.") {
		t.Errorf("got:\n%s", got)
	}
}

func TestPostsLookLikeTheAlertNotifications(t *testing.T) {
	short := goodShort()
	short.Affected = "the web server"
	got := Post{Short: short}.text(postAlert(), testLink, nil)
	if !strings.HasPrefix(got, "🔴 CRITICAL: ") || !strings.Contains(got, "\nWhere: web-0 (shop)\n") || strings.Contains(got, "Affected:") {
		t.Errorf("got:\n%s", got)
	}
	short.Affected = "everybody who wants to order"
	if got := (Post{Short: short}).text(postAlert(), testLink, nil); !strings.Contains(got, "\nAffected: everybody who wants to order\n") {
		t.Errorf("got:\n%s", got)
	}
}

func TestANodeNamedOnlyByItsNodeNameIsNamed(t *testing.T) {
	a := Alert{Labels: map[string]string{"alertname": "NodeSlow", "nodename": "node-1", "instance": "10.0.0.1:9100", "job": "node-exporter"}}
	if got := (Post{}).text(a, testLink, nil); !strings.Contains(got, "\nWhere: node-1\n") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestACauseNotFoundIsNeverSure(t *testing.T) {
	for _, cause := range []string{"not found", "Not found.", "Unknown: the logs are gone"} {
		short := goodShort()
		short.Cause, short.Confidence = cause, "high"
		got := Post{Short: short}.text(postAlert(), testLink, nil)
		if !strings.Contains(got, "\nCause not found.\n") || strings.Contains(got, "not sure about") {
			t.Errorf("%q:\n%s", cause, got)
		}
	}
	short := goodShort()
	short.Cause = "Unknown process filled the disk."
	if got := (Post{Short: short}).text(postAlert(), testLink, nil); !strings.Contains(got, "Probable cause (AI): Unknown process") {
		t.Errorf("a real cause was dropped:\n%s", got)
	}
}

func TestAFullTicketPutsTheReportInTheLog(t *testing.T) {
	jira := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"fields":{"status":{"statusCategory":{"key":"new"}}}}`))
	}))
	defer jira.Close()
	j := NewJiraClient(jira.URL, "e", "t", "OPS", "Task", jira.Client())
	a := postAlert()
	j.known[j.label(a)] = "OPS-1"
	j.noisy["OPS-1"] = noisyState{count: maxNoisyCommentsPerTicket}
	d, posts := postHook(t)
	var logged bytes.Buffer
	p := NewPipeline(fakeHolmes{an: Analysis{RootCause: "the whole report"}}, fakePatcher{}, j, &fakeGH{}, d,
		slog.New(slog.NewJSONHandler(&logged, nil)))
	_ = p.Handle(context.Background(), a)
	if !strings.Contains(logged.String(), `"report":"the whole report"`) {
		t.Errorf("report not logged: %s", logged.String())
	}
	got := posts()[len(posts())-1]
	if !strings.Contains(got, "The report could not be saved to the ticket.") || strings.Contains(got, "log") {
		t.Errorf("post:\n%s", got)
	}
}

func TestEveryWayOfNotKnowingTheCauseDropsHowSure(t *testing.T) {
	for _, cause := range []string{
		"Not found in the logs.", "unknown", "Unclear.", "Could not be determined", "No cause found", "Not determined from the logs",
		"The cause is unclear from the metrics", "I could not determine it.", "The root cause could not be identified",
	} {
		short := goodShort()
		short.Cause, short.Confidence = cause, "high"
		got := Post{Short: short}.text(postAlert(), testLink, nil)
		if !strings.Contains(got, "\nCause not found.\n") || strings.Contains(got, "not sure about") {
			t.Errorf("%q:\n%s", cause, got)
		}
	}
	for _, cause := range []string{"The secret was not found, so the pod cannot start.", "An unknown process filled the disk."} {
		short := goodShort()
		short.Cause = cause
		if got := (Post{Short: short}).text(postAlert(), testLink, nil); !strings.Contains(got, "Probable cause (AI): "+cause) {
			t.Errorf("a real cause was dropped:\n%s", got)
		}
	}
}

func TestAFailedSecondTryDoesNotPassAnIncompleteAnswer(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls++; calls > 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"analysis": "<summary>{\"problem\":\"p\"}</summary>\n<tool_call>x</tool_call>"})
	}))
	defer srv.Close()
	_, err := NewHolmesClient(srv.URL, "m", srv.Client()).Investigate(context.Background(), postAlert())
	if err == nil {
		t.Fatal("an incomplete short answer without a report must not count as success")
	}
}

func TestAFailedSecondTryKeepsTheFirstAnswer(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls++; calls > 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"analysis": "<summary>{\"problem\":\"p\",\"affected\":\"a\",\"cause\":\"c\",\"confidence\":\"high\"}</summary>\n<tool_call>x</tool_call>"})
	}))
	defer srv.Close()
	an, err := NewHolmesClient(srv.URL, "m", srv.Client()).Investigate(context.Background(), postAlert())
	if err != nil || an.Short == nil || an.Short.Cause != "c" || calls != 2 {
		t.Fatalf("short=%v calls=%d err=%v", an.Short, calls, err)
	}
}

func TestTalkBeforeTheShortAnswerDoesNotReadAsPartOfIt(t *testing.T) {
	block := `<summary>{"problem":"p","next_step":"Scale it up"}</summary>`
	report := "## Root cause\n\n" + strings.Repeat("A finding. ", 40) + "The end."
	reply := "I have a complete picture. Here is my answer.\n\nThe metric was 1 all along.\n\n" + block + "\n\n---\n\n" + report
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"analysis": reply})
	}))
	defer srv.Close()
	an, err := NewHolmesClient(srv.URL, "m", srv.Client()).Investigate(context.Background(), postAlert())
	if err != nil {
		t.Fatal(err)
	}
	want := "Scale it up\n\n" + report + "\n\n## Notes written before the answer\n\nThe metric was 1 all along."
	if !strings.HasSuffix(an.RootCause, want) || strings.Contains(an.RootCause, "complete picture") {
		t.Fatalf("ticket = %q", an.RootCause)
	}
	reply = block + "\n\nJust a finding."
	an, _ = NewHolmesClient(srv.URL, "m", srv.Client()).Investigate(context.Background(), postAlert())
	if !strings.HasSuffix(an.RootCause, "Scale it up\n\n## Full report\n\nJust a finding.") {
		t.Fatalf("ticket = %q", an.RootCause)
	}
}
