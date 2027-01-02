package main

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestAnAnswerAtEveryLimitOfTheQuestionIsPostedWhole(t *testing.T) {
	at := func(field string) string {
		m := regexp.MustCompile(`(?m)^- ` + field + `:.*?at most (\d+) characters`).FindStringSubmatch(askFormat)
		if m == nil {
			t.Fatalf("no limit for %s", field)
		}
		n, _ := strconv.Atoi(m[1])
		return strings.Repeat("abcd ", n)[:n-1] + "z"
	}
	short := &shortAnswer{
		Problem: at("problem"), Affected: at("affected"), Cause: at("cause"), Confidence: "medium",
		Evidence: at("evidence"), Unknown: at("unknown"), NextStep: "Check " + at("next_step")[6:],
	}
	got := Post{Short: short}.text(postAlert(), "Ticket: [OPS-99999](https://example.atlassian.net/browse/OPS-99999)", nil)
	if utf8.RuneCountInString(got) > maxPostRunes || strings.Contains(got, "…") {
		t.Fatalf("%d runes:\n%s", utf8.RuneCountInString(got), got)
	}
	for _, f := range []string{short.Problem, short.Affected, short.Cause, short.Unknown} {
		if !strings.Contains(got, f) {
			t.Errorf("missing %q:\n%s", f, got)
		}
	}
}

func TestAnOverlongFieldIsShortenedAtAWord(t *testing.T) {
	short := goodShort()
	short.Cause = "The server " + strings.Repeat("restarted ", 30)
	got := Post{Short: short}.text(postAlert(), testLink, nil)
	if !strings.Contains(got, "\nProbable cause (AI): The server restarted") || !strings.Contains(got, "restarted…\n") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestNoPostIsOverTheLimit(t *testing.T) {
	huge := strings.Repeat("_*_ ", 400)
	a := Alert{Labels: map[string]string{"alertname": huge, "namespace": huge, "pod": huge, "severity": "critical"}}
	short := &shortAnswer{Problem: huge, Affected: huge, Cause: huge, Confidence: "medium", Evidence: huge, Unknown: huge, NextStep: huge}
	pr := PRLink("https://github.com/jdwlabs/platform/pull/9")
	for _, p := range []Post{{Short: short, Growth: growthNote(1, 2)}, {Growth: growthNote(1, 2)}, {DataLoss: true}, {AllClear: true}} {
		got := p.text(a, testLink, &pr)
		if n := utf8.RuneCountInString(got); n > maxPostRunes || !strings.HasSuffix(got, testLink) {
			t.Errorf("%d runes:\n%s", n, got)
		}
		if !p.DataLoss && !p.AllClear && !strings.Contains(got, string(pr)) {
			t.Errorf("pull request lost:\n%s", got)
		}
	}
}

func TestPostStaysShortWithHugeAlertText(t *testing.T) {
	huge := strings.Repeat("日本語 ", 400)
	a := Alert{
		Labels:      map[string]string{"alertname": huge, "namespace": huge, "pod": huge, "severity": "warning"},
		Annotations: map[string]string{"summary": huge},
	}
	pr := PRLink("https://github.com/jdwlabs/platform/pull/9")
	for _, p := range []Post{
		{}, {Growth: growthNote(1, 2)},
		{AllClear: true, At: time.Now()}, {DataLoss: true},
	} {
		got := p.text(a, testLink, &pr)
		if n := utf8.RuneCountInString(got); n > maxPostRunes || !utf8.ValidString(got) || !strings.HasSuffix(got, testLink) {
			t.Errorf("%d runes:\n%s", n, got)
		}
	}
}

func TestFallbackPostWithLongAnnotationsStaysWhole(t *testing.T) {
	a := ruled()
	a.Labels["pod"], a.Labels["namespace"] = strings.Repeat("p", 90), strings.Repeat("n", 90)
	a.Annotations["summary"] = strings.Repeat("word ", 31)
	a.Annotations["action"] = strings.Repeat("step ", 31)
	a.Annotations["runbook_url"] = "https://docs.example.com/" + strings.Repeat("r", 120)
	pr := PRLink("https://github.com/jdwlabs/platform/pull/9")
	got := Post{Growth: growthNote(1, 2)}.text(a, testLink, &pr)
	if n := utf8.RuneCountInString(got); n > maxPostRunes || !strings.Contains(got, string(pr)) || !strings.HasSuffix(got, testLink) {
		t.Fatalf("%d runes:\n%s", n, got)
	}
	if strings.Contains(got, "word ") && !strings.Contains(got, strings.Repeat("word ", 30)+"word.") {
		t.Fatalf("summary was cut:\n%s", got)
	}
}
