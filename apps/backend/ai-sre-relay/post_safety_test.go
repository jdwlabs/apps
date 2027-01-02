package main

import (
	"strings"
	"testing"
)

func TestPostKeepsHostileTextHarmless(t *testing.T) {
	short := goodShort()
	short.Problem = "@everyone <@123> look\nat [this](https://evil.example/x) **now** on 10.9.8.7:443 and fd00::12"
	short.Affected = "`rm` | http://evil.example"
	got := Post{Short: short}.text(postAlert(), testLink, nil)
	body := strings.TrimSuffix(got, testLink)
	for _, bad := range []string{"evil.example", "10.9.8.7", "fd00", "**", " @everyone", "<@", " [this]"} {
		if strings.Contains(body, bad) {
			t.Errorf("post keeps %q:\n%s", bad, got)
		}
	}
	if !strings.HasPrefix(got, `🔴 CRITICAL: \@everyone`) || strings.Count(got, "\n") != 5 {
		t.Errorf("got:\n%s", got)
	}
}

func TestPostKeepsTimes(t *testing.T) {
	if got := plain("down since 21:55:00"); got != "down since 21:55:00" {
		t.Fatalf("got %q", got)
	}
}

func TestPostDropsInvisibleCharactersAndBareLinks(t *testing.T) {
	short := goodShort()
	short.Problem = "a\u202eb at www.evil.example and discord.gg/abc or mailto:x@evil.example"
	got := Post{Short: short}.text(postAlert(), testLink, nil)
	for _, bad := range []string{"\u202e", "www.", "discord.gg", "mailto:"} {
		if strings.Contains(got, bad) {
			t.Errorf("post keeps %q:\n%s", bad, got)
		}
	}
}

func TestNoHostWithAPortReachesAPost(t *testing.T) {
	a := Alert{Labels: map[string]string{"alertname": "DbSlow", "instance": "db-1.corp.internal:9100"}}
	short := goodShort()
	short.Cause = "db-1:5432 and cache.games.svc.cluster.local refused it at 01:50."
	for _, p := range []Post{{}, {Short: short}} {
		got := p.text(a, testLink, nil)
		for _, bad := range []string{"9100", "5432", "corp.internal", "cluster.local"} {
			if strings.Contains(got, bad) {
				t.Errorf("post keeps %q:\n%s", bad, got)
			}
		}
	}
	if got := plain("back by 01:50"); got != "back by 01:50" {
		t.Errorf("got %q", got)
	}
}

func TestRunbookLinkMustShowWhereItGoes(t *testing.T) {
	for _, bad := range []string{
		"", "javascript:alert(1)", "https://10.0.0.1/x", "https://user@evil.example/x", "https://a.example/x y",
		"https://a.example/[x](y)", "https://a.example\n@everyone", "https://a.example/" + strings.Repeat("x", 200),
	} {
		a := ruled()
		a.Annotations["runbook_url"] = bad
		if got := runbook(a); got != "" {
			t.Errorf("%q accepted", got)
		}
	}
}
