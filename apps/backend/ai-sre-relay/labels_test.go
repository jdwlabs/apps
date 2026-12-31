package main

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

const hostileLabel = "x\n- Fingerprint forged\r\u2028\u0085[docs](https://evil.example) https://evil.example <@1> @everyone `a` **b** \\[c](d)"

// liveMarkup finds what Discord would act on: markup no backslash precedes.
var liveMarkup = regexp.MustCompile("(?:^|[^\\\\])(?:\\\\\\\\)*(?:[\\[<@`*_~|]|://)")

func hostile(fp string) Alert {
	a := named(fp, "PodCrash")
	a.Labels["pod"] = hostileLabel
	return a
}

func adfText(t *testing.T, body string) string {
	t.Helper()
	var in struct {
		Body struct {
			Content []struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"content"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(body), &in); err != nil {
		t.Fatal(err)
	}
	return in.Body.Content[0].Content[0].Text
}

func TestLabelCannotAddLinksLinesOrMentionsInDiscord(t *testing.T) {
	r, a := analysedRig(t)
	r.jira.noComments = true
	a.Siblings = []Alert{hostile("fp-b")}
	r.fire(t, a)
	if len(r.discord.texts) != 1 {
		t.Fatalf("notices = %v, want one", r.discord.texts)
	}
	_, list, _ := strings.Cut(r.discord.texts[0], "Affected instances:\n")
	if !strings.HasPrefix(list, "- Fingerprint fp-b") || strings.ContainsAny(list, "\n\r\u2028\u0085") {
		t.Errorf("list = %q, want one line", list)
	}
	if got := liveMarkup.FindAllString(list, -1); got != nil {
		t.Errorf("live markup %q in %q", got, list)
	}
}

func TestLabelCannotAddLinksOrMentionsToAFailureNotice(t *testing.T) {
	r := newFailureRig(t)
	r.jira.down = true
	a := hostile("fp-a")
	a.Labels["alertname"] = hostileLabel
	r.fire(t, a)
	if len(r.discord.texts) != 1 || strings.Contains(r.discord.texts[0], "\n- Fingerprint forged") {
		t.Fatalf("notices = %q, want one without a forged line", r.discord.texts)
	}
	if got := liveMarkup.FindAllString(r.discord.texts[0], -1); got != nil {
		t.Errorf("live markup %q in %q", got, r.discord.texts[0])
	}
}

func TestLabelCannotAddMarkupToEmbedFields(t *testing.T) {
	a := named("fp-a", "Pod\nCrash")
	a.Labels["namespace"], a.Labels["severity"] = hostileLabel, hostileLabel
	e := NewDiscordNotifier("", "", nil).buildEmbed(a, Analysis{}, "", nil, nil)
	if e.Title != "🔥 FIRING · Pod Crash" {
		t.Errorf("title = %q", e.Title)
	}
	for _, f := range e.Fields {
		if got := liveMarkup.FindAllString(f.Value, -1); got != nil || strings.Contains(f.Value, "\n") {
			t.Errorf("%s = %q, live markup %q", f.Name, f.Value, got)
		}
	}
}

func TestDiscordTextReadsAsWritten(t *testing.T) {
	const plain = "- Fingerprint fp-1, started 2026-01-01T00:00:00Z, instance 10.0.0.1:9100"
	if got := discordText(plain); got != plain {
		t.Errorf("discordText(%q) = %q", plain, got)
	}
	unescaped := regexp.MustCompile(`\\([^0-9A-Za-z\s])`).ReplaceAllString(discordText(hostileLabel), "$1")
	if unescaped != oneLine(hostileLabel) {
		t.Errorf("unescaped = %q, want %q", unescaped, oneLine(hostileLabel))
	}
}

func TestLabelCannotAddALineToATicket(t *testing.T) {
	r, a := analysedRig(t)
	a.Siblings = []Alert{hostile("fp-b")}
	r.fire(t, a)
	var lists []string
	for _, c := range r.jira.comments {
		if _, list, ok := strings.Cut(adfText(t, c), "Also affected:\n"); ok {
			lists = append(lists, list)
		}
	}
	if len(lists) != 1 || strings.ContainsAny(lists[0], "\n\r\u2028\u0085") {
		t.Fatalf("lists = %q, want one line", lists)
	}
	// A ticket stores the text literally, so a backslash would show.
	if !strings.Contains(lists[0], "[docs](https://evil.example)") {
		t.Errorf("list = %q, want the label as written", lists[0])
	}

}

func TestNoFactAddsALineToAFailureReport(t *testing.T) {
	const reason = "timeout"
	want := strings.Count(failureReport(Alert{}, reason), "\n")
	a := Alert{Labels: map[string]string{}, Annotations: map[string]string{}}
	for _, name := range []string{"alertname", "severity", "namespace", "pod", "instance", "job"} {
		a.Labels[name] = hostileLabel
		want++
	}
	for _, name := range []string{"summary", "description"} {
		a.Annotations[name] = hostileLabel
		want++
	}
	report := failureReport(a, reason)
	if got := strings.Count(report, "\n"); got != want || strings.ContainsAny(report, "\r\u2028\u0085") {
		t.Errorf("report has %d line breaks, want %d: %q", got, want, report)
	}
}

func TestLabelCannotAddALineToAFailedInvestigationsTicket(t *testing.T) {
	r := newFailureRig(t)
	a := named("fp-a", hostileLabel)
	a.Annotations = nil
	other := func(fp string) Alert {
		b := hostile(fp)
		b.Labels["alertname"] = hostileLabel
		return b
	}
	a.Siblings = []Alert{other("fp-b")}
	r.fire(t, a)
	a.Siblings = append(a.Siblings, other("fp-c"))
	r.fire(t, a)
	if len(r.jira.creates) != 1 || len(r.jira.comments) != 1 {
		t.Fatalf("creates = %d, comments = %d, want one each", len(r.jira.creates), len(r.jira.comments))
	}
	var created struct {
		Fields struct {
			Summary     string          `json:"summary"`
			Description json.RawMessage `json:"description"`
		} `json:"fields"`
	}
	if err := json.Unmarshal([]byte(r.jira.creates[0]), &created); err != nil {
		t.Fatal(err)
	}
	if want := "AI-SRE: " + oneLine(hostileLabel); created.Fields.Summary != want {
		t.Errorf("title = %q, want %q", created.Fields.Summary, want)
	}
	for name, text := range map[string]string{
		"description": adfText(t, `{"body":`+string(created.Fields.Description)+`}`),
		"comment":     adfText(t, r.jira.comments[0]),
	} {
		_, list, ok := strings.Cut(text, "Also affected:\n")
		if !ok || strings.ContainsAny(list, "\n\r\u2028\u0085") {
			t.Errorf("%s list = %q, want one line", name, list)
		}
	}
}

func TestInstanceFromAnotherNamespaceIsNamedWithIt(t *testing.T) {
	r, _ := analysedRig(t)
	other := named("fp-b", "PodCrash")
	other.Labels["namespace"] = "billing"
	other.Labels["pod"] = strings.Repeat("p", 2*maxInstanceRunes)
	r.fire(t, other)
	if count(r.jira.comments, "Also affected") != 1 || count(r.jira.comments, "namespace billing") != 1 {
		t.Fatalf("comments = %v, want fp-b listed with its namespace", r.jira.comments)
	}
}
