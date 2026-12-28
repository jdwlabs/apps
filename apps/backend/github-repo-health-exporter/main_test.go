package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEnv(t *testing.T) {
	t.Setenv("EXPORTER_TEST_ENV", "")
	if got := env("EXPORTER_TEST_ENV", "fallback"); got != "fallback" {
		t.Errorf("empty variable: got %q, want the fallback", got)
	}
	t.Setenv("EXPORTER_TEST_ENV", "value")
	if got := env("EXPORTER_TEST_ENV", "fallback"); got != "value" {
		t.Errorf("set variable: got %q, want %q", got, "value")
	}
}

func TestEnvDuration(t *testing.T) {
	for name, tc := range map[string]struct {
		value string
		want  time.Duration
	}{
		"valid":        {"500ms", 500 * time.Millisecond},
		"empty":        {"", time.Hour},
		"not duration": {"soon", time.Hour},
		"zero":         {"0s", time.Hour},
		"negative":     {"-5m", time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("EXPORTER_TEST_DURATION", tc.value)
			if got := envDuration("EXPORTER_TEST_DURATION", time.Hour); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSplitList(t *testing.T) {
	for name, tc := range map[string]struct {
		in   string
		want []string
	}{
		"several":         {"a,b,c", []string{"a", "b", "c"}},
		"spaces":          {" a, b ,c ", []string{"a", "b", "c"}},
		"empty items":     {"a,,b,", []string{"a", "b"}},
		"empty string":    {"", nil},
		"whitespace only": {"   ", nil},
	} {
		t.Run(name, func(t *testing.T) {
			if got := splitList(tc.in); !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNewRouter_healthzReturns200OK(t *testing.T) {
	gauges := newCIHealthGauges()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	w := httptest.NewRecorder()
	newRouter(gauges).ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("healthz wants 200, got %d", w.Code)
	}
	if got, want := w.Body.String(), "ok"; got != want {
		t.Fatalf("healthz body wants %q, got %q", want, got)
	}
}

func TestNewRouter_metricsReturns200(t *testing.T) {
	gauges := newCIHealthGauges()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	w := httptest.NewRecorder()
	newRouter(gauges).ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("metrics wants 200, got %d", w.Code)
	}
	if !strings.Contains(w.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("metrics wants text/plain content-type, got %s", w.Header().Get("Content-Type"))
	}
}

func TestNewRouter_unknownPathReturns404(t *testing.T) {
	gauges := newCIHealthGauges()
	req := httptest.NewRequest(http.MethodGet, "/unknown", nil)
	w := httptest.NewRecorder()
	newRouter(gauges).ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown path wants 404, got %d", w.Code)
	}
}

// TestRefreshAll_OneRepoFailureLeavesOthersIntact exercises the invariant
// refreshAll's own doc comment states: a failing repo must not blank out
// series a previous successful cycle already populated for a different repo.
func TestRefreshAll_OneRepoFailureLeavesOthersIntact(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generating test key: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/access_tokens"):
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "tok", "expires_at": "2026-08-20T13:00:00Z"})
		case strings.Contains(r.URL.Path, "/repos/jdwlabs/platform/actions/runs"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"workflow_runs": []map[string]any{
					{"name": "CI", "status": "completed", "conclusion": "success"},
				},
			})
		case strings.Contains(r.URL.Path, "/repos/jdwlabs/apps/actions/runs"):
			w.WriteHeader(http.StatusInternalServerError)
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	gh := NewGitHubClient(srv.URL, "1", "999", key, srv.Client())
	gauges := newCIHealthGauges()
	nullLog := slog.New(slog.NewTextHandler(io.Discard, nil))

	// First cycle: platform succeeds and is recorded.
	refreshAll(context.Background(), gh, "jdwlabs", []string{"platform"}, gauges, nullLog)

	var before strings.Builder
	gauges.writeTo(&before)
	if !strings.Contains(before.String(), `repo="platform",workflow="CI"`) {
		t.Fatalf("platform series missing after its own successful refresh:\n%s", before.String())
	}

	// Second cycle: apps fails, platform is not part of this cycle's repo
	// list at all (simulating a config change) — platform's series from the
	// prior cycle must still be present afterward.
	refreshAll(context.Background(), gh, "jdwlabs", []string{"apps"}, gauges, nullLog)

	var after strings.Builder
	gauges.writeTo(&after)
	if !strings.Contains(after.String(), `repo="platform",workflow="CI"`) {
		t.Error("platform series was lost after an unrelated repo's failed refresh")
	}
	if !strings.Contains(after.String(), `jdwlabs_repo_health_exporter_refreshes_total{outcome="failed"} 1`) {
		t.Errorf("expected exactly one failed-refresh count, got:\n%s", after.String())
	}
}

func TestRunRefreshLoop_WithCancelledContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generating test key: %v", err)
	}
	gh := NewGitHubClient(srv.URL, "1", "999", key, srv.Client())
	gauges := newCIHealthGauges()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan struct{}, 1)
	go func() {
		runRefreshLoop(ctx, gh, "jdwlabs", []string{"repo"}, gauges, time.Hour, slog.New(slog.NewTextHandler(io.Discard, nil)))
		done <- struct{}{}
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("runRefreshLoop did not terminate after its context was cancelled")
	}
}
