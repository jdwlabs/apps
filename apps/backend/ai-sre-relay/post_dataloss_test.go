package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestALostDataAlertThatEndsMeanwhileStillSaysWhatToCheck(t *testing.T) {
	lost := Alert{Fingerprint: "lost", Status: statusFiring, Labels: map[string]string{"alertname": "GameWorldChunksLost", "severity": "critical", "namespace": "games"}}
	idle := goodShort()
	idle.NextStep = "none"
	for name, failing := range map[string]bool{"investigated": false, "failed": true} {
		d, posts := postHook(t)
		jira := &fakeJira{key: "OPS-1"}
		var p *Pipeline
		p = NewPipeline(holmesFunc(func(ctx context.Context, a Alert) (Analysis, error) {
			if a.Fingerprint != "lost" {
				return Analysis{}, errors.New("down")
			}
			gone := a
			gone.Status = statusResolved
			_ = p.Handle(ctx, gone)
			if failing {
				return Analysis{}, errors.New("down")
			}
			return Analysis{RootCause: "x", Short: idle}, nil
		}), fakePatcher{}, jira, &fakeGH{}, d, silentLogger())
		if failing {
			// The first failure of an outage is announced without a post of its own.
			jira.key = "OPS-2"
			_ = p.Handle(context.Background(), Alert{Fingerprint: "other", Status: statusFiring, Labels: map[string]string{"alertname": "Other"}})
			jira.key = "OPS-1"
		}
		_ = p.Handle(context.Background(), lost)
		all := strings.Join(posts(), "\n===\n")
		if strings.Contains(all, "Nothing to do") || strings.Contains(all, "No step suggested") ||
			!strings.Contains(all, "check that the data is restored.") {
			t.Errorf("%s:\n%s", name, all)
		}
	}
}

func TestTheLostDataResolveIsNotGreen(t *testing.T) {
	var body struct{ Embeds []discordEmbed }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	a := Alert{Status: statusResolved, Labels: map[string]string{"alertname": "GameWorldChunksLost", "severity": "critical"}}
	d := NewDiscordNotifier(srv.URL, "https://j.example", srv.Client())
	if err := d.Notify(context.Background(), a, Analysis{Post: &Post{DataLoss: true}}, "OPS-1", nil, nil); err != nil {
		t.Fatal(err)
	}
	if body.Embeds[0].Color != colorRed {
		t.Fatalf("color = %#x", body.Embeds[0].Color)
	}
}
