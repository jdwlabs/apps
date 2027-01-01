package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func get(t *testing.T, method, path, authorization string) *httptest.ResponseRecorder {
	t.Helper()
	handler, err := newHandler("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(method, path, nil)
	if authorization != "" {
		request.Header.Set("Authorization", authorization)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestTheOperationalEndpointsAnswer(t *testing.T) {
	for path, want := range map[string]string{
		"/health":              `"status":"UP"`,
		"/actuator/health":     `"status":"UP"`,
		"/actuator/info":       `"version":"1.2.3"`,
		"/actuator/prometheus": "go_goroutines",
	} {
		response := get(t, http.MethodGet, path, "")
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), want) {
			t.Errorf("%s: status %d, body does not contain %q", path, response.Code, want)
		}
		if response.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: no security headers", path)
		}
	}
}

func TestEverythingElseIsRefused(t *testing.T) {
	for _, path := range []string{"/", "/api/accounts", "/api/transactions", "/actuator/env", "/health/more"} {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
			for _, authorization := range []string{"", "Bearer made-up"} {
				response := get(t, method, path, authorization)
				if response.Code != http.StatusUnauthorized || response.Body.Len() != 0 {
					t.Errorf("%s %s: status %d with %d bytes, want an empty 401",
						method, path, response.Code, response.Body.Len())
				}
			}
		}
	}
}

func TestRunStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := run(ctx, Config{Address: "127.0.0.1:0", ShutdownTimeout: time.Second}); err != nil {
		t.Fatal(err)
	}
}

func TestConfigFromEnvironment(t *testing.T) {
	t.Setenv(envPort, "")
	t.Setenv(envShutdownTimeoutSeconds, "nonsense")
	if got := configFromEnvironment(); got.Address != ":8080" || got.ShutdownTimeout != defaultShutdownTimeout {
		t.Errorf("defaults: %+v", got)
	}
	t.Setenv(envPort, "9000")
	t.Setenv(envShutdownTimeoutSeconds, "3")
	if got := configFromEnvironment(); got.Address != ":9000" || got.ShutdownTimeout != 3*time.Second {
		t.Errorf("overrides: %+v", got)
	}
}
