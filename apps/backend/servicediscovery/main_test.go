package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Mock envGetter to simulate environment variables in tests
type mockEnvGetter struct {
	envs map[string]string
}

func (m mockEnvGetter) getEnvOrDefault(key, fallback string) string {
	if val, ok := m.envs[key]; ok {
		return val
	}
	return fallback
}

func TestRootHandler(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()

	rootHandler(w, req)

	if status := w.Code; status != http.StatusOK {
		t.Errorf("rootHandler returned wrong status code: got %v want %v", status, http.StatusOK)
	}

	expected := "Service Discovery is up and running"
	if strings.TrimSpace(w.Body.String()) != expected {
		t.Errorf("rootHandler returned unexpected body: got %v want %v", w.Body.String(), expected)
	}
}

func TestHealthHandler(t *testing.T) {
	// Create a new request to the /health endpoint
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	w := httptest.NewRecorder()

	// Call the handler function
	healthHandler(w, req)

	// Check the status code is 200 OK
	if status := w.Code; status != http.StatusOK {
		t.Errorf("healthHandler returned wrong status code: got %v want %v", status, http.StatusOK)
	}

	// Check the response body
	expected := "Service is healthy"
	if strings.TrimSpace(w.Body.String()) != expected {
		t.Errorf("healthHandler returned unexpected body: got %v want %v", w.Body.String(), expected)
	}
}

func TestRemotesHandler(t *testing.T) {
	// Setup default config for the test
	config.Remotes = map[string]string{"key": "value"}

	req := httptest.NewRequest(http.MethodGet, "/api/remotes", nil)
	w := httptest.NewRecorder()

	remotesHandler(w, req)

	if status := w.Code; status != http.StatusOK {
		t.Errorf("remotesHandler returned wrong status code: got %v want %v", status, http.StatusOK)
	}

	var resp map[string]string
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Errorf("remotesHandler returned invalid JSON: %v", err)
	}

	expected := map[string]string{"key": "value"}
	if resp["key"] != expected["key"] {
		t.Errorf("remotesHandler returned unexpected body: got %v want %v", resp, expected)
	}
}

func TestRemotesHandlerEmpty(t *testing.T) {
	// Test with empty remotes
	config.Remotes = map[string]string{}

	req := httptest.NewRequest(http.MethodGet, "/api/remotes", nil)
	w := httptest.NewRecorder()

	remotesHandler(w, req)

	if status := w.Code; status != http.StatusOK {
		t.Errorf("remotesHandler returned wrong status code: got %v want %v", status, http.StatusOK)
	}

	var resp map[string]string
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Errorf("remotesHandler returned invalid JSON: %v", err)
	}

	if len(resp) != 0 {
		t.Errorf("remotesHandler returned unexpected body: got %v want empty", resp)
	}
}

func TestMicroFrontendsHandler(t *testing.T) {
	// Setup default config for the test
	config.MicroFrontends = []MicroFrontend{
		{
			Name:        "example",
			Path:        "/example",
			RemoteName:  "exampleRemote",
			ModuleName:  "ExampleModule",
			URL:         "http://example.com",
			Icon:        "icon.png",
			Title:       "Example",
			Description: "An example micro frontend",
		},
	}

	req := httptest.NewRequest(http.MethodGet, "/api/micro-frontends", nil)
	w := httptest.NewRecorder()

	microFrontendsHandler(w, req)

	if status := w.Code; status != http.StatusOK {
		t.Errorf("microFrontendsHandler returned wrong status code: got %v want %v", status, http.StatusOK)
	}

	var resp []MicroFrontend
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Errorf("microFrontendsHandler returned invalid JSON: %v", err)
	}

	if len(resp) != 1 || resp[0].Name != "example" {
		t.Errorf("microFrontendsHandler returned unexpected body: got %v want %v", resp, []MicroFrontend{{Name: "example"}})
	}
}

// A nil map/slice is what loadConfig leaves behind when the config file is
// missing or unreadable. Assert on the raw body: decoding null into a map or
// slice succeeds and yields a zero-length value, so a len() check passes either
// way and hides the difference from clients that dereference the result.
func TestRemotesHandlerNilMapEncodesAsEmptyObject(t *testing.T) {
	config.Remotes = nil

	w := httptest.NewRecorder()
	remotesHandler(w, httptest.NewRequest(http.MethodGet, "/api/remotes", nil))

	if got := strings.TrimSpace(w.Body.String()); got != "{}" {
		t.Errorf("remotesHandler with nil map returned %q, want %q", got, "{}")
	}
}

func TestMicroFrontendsHandlerNilSliceEncodesAsEmptyArray(t *testing.T) {
	config.MicroFrontends = nil

	w := httptest.NewRecorder()
	microFrontendsHandler(w, httptest.NewRequest(http.MethodGet, "/api/micro-frontends", nil))

	if got := strings.TrimSpace(w.Body.String()); got != "[]" {
		t.Errorf("microFrontendsHandler with nil slice returned %q, want %q", got, "[]")
	}
}

func TestVersionHandler(t *testing.T) {
	// Set up a mock environment with the SD_VERSION variable
	mockEnv := mockEnvGetter{envs: map[string]string{"SD_VERSION": "1.2.3"}}

	// Create a new request to the /version endpoint
	req := httptest.NewRequest(http.MethodGet, "/version", nil)
	w := httptest.NewRecorder()

	// Call the version handler with the mock environment
	versionHandler(mockEnv)(w, req)

	// Check the status code is 200 OK
	if status := w.Code; status != http.StatusOK {
		t.Errorf("versionHandler returned wrong status code: got %v want %v", status, http.StatusOK)
	}

	// Verify the response contains the expected version
	expected := `{"version": "1.2.3"}`
	if strings.TrimSpace(w.Body.String()) != expected {
		t.Errorf("versionHandler returned unexpected body: got %v want %v", w.Body.String(), expected)
	}
}

func TestVersionHandlerDefault(t *testing.T) {
	// Set up a mock environment with no SD_VERSION variable
	mockEnv := mockEnvGetter{envs: map[string]string{}}

	req := httptest.NewRequest(http.MethodGet, "/version", nil)
	w := httptest.NewRecorder()

	versionHandler(mockEnv)(w, req)

	if status := w.Code; status != http.StatusOK {
		t.Errorf("versionHandler returned wrong status code: got %v want %v", status, http.StatusOK)
	}

	expected := `{"version": "local"}`
	if strings.TrimSpace(w.Body.String()) != expected {
		t.Errorf("versionHandler returned unexpected body: got %v want %v", w.Body.String(), expected)
	}
}

// Goes through the whole server: without its own route the path still answers
// 200, with the greeting, so only the routed body tells the two apart.
func TestTheInfoEndpointCarriesTheImageVersion(t *testing.T) {
	for _, tc := range []struct {
		name string
		envs map[string]string
		want string
	}{
		{"set by the deployment", map[string]string{"SD_VERSION": "1.2.3"}, "1.2.3"},
		{"unset", map[string]string{}, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()

			initServer(mockEnvGetter{envs: tc.envs}).Handler.
				ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/actuator/info", nil))

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
			}
			if got := w.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			var body struct {
				Build struct {
					Version string `json:"version"`
				} `json:"build"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatalf("not JSON: %v (%q)", err, w.Body.String())
			}
			if body.Build.Version != tc.want {
				t.Errorf("build.version = %q, want %q", body.Build.Version, tc.want)
			}
		})
	}
}

func TestServerRoutes(t *testing.T) {
	// Use a mock environment getter
	mockEnv := mockEnvGetter{
		envs: map[string]string{"SD_PORT": "9090"},
	}

	// Initialize the server
	server := initServer(mockEnv)

	// Ensure the server is set to the correct port
	if server.Addr != ":9090" {
		t.Errorf("server initialized with wrong port: got %v want %v", server.Addr, ":9090")
	}
}

// preflightAllows reports whether a browser on origin would be let through.
func preflightAllows(t *testing.T, handler http.Handler, origin string) bool {
	t.Helper()
	request := httptest.NewRequest(http.MethodOptions, "/api/micro-frontends", nil)
	request.Header.Set("Origin", origin)
	request.Header.Set("Access-Control-Request-Method", http.MethodGet)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	granted := response.Header().Get("Access-Control-Allow-Origin")
	if granted == "" && response.Code != http.StatusForbidden {
		t.Errorf("%s: status = %d without a grant, want 403", origin, response.Code)
	}
	return granted != ""
}

func TestTheDefaultCorsOriginsAreProductionOnly(t *testing.T) {
	handler := initServer(mockEnvGetter{envs: map[string]string{}}).Handler

	for _, origin := range []string{
		"https://container.prd.jdwlabs.com",
		"https://authui.non.jdwlabs.com",
		"https://usersui.jdwlabs.com",
	} {
		if !preflightAllows(t, handler, origin) {
			t.Errorf("%s was refused", origin)
		}
	}
	for _, origin := range []string{
		"https://example.com",
		"https://jdwlabs.com",
		"https://evil-jdwlabs.com",
		"https://jdwlabs.com.evil.com",
		"https://authui.jdwlabs.com.evil.com",
		"https://authui.jdwlabsxcom",
		"http://authui.prd.jdwlabs.com",
		"https://authui.prd.jdwlabs.com:8443",
		"https://AUTHUI.PRD.JDWLABS.COM",
		"HTTPS://authui.prd.jdwlabs.com",
		"http://localhost:4200",
		"https://localhost",
		"null",
	} {
		if preflightAllows(t, handler, origin) {
			t.Errorf("%s was allowed", origin)
		}
	}
}

func TestLocalhostIsAllowedOnlyWhenConfigured(t *testing.T) {
	handler := initServer(mockEnvGetter{envs: map[string]string{
		"SD_CORS_ALLOWED_ORIGIN_PATTERNS": "https://*.jdwlabs.com,http://localhost:[*],https://localhost:[*]",
	}}).Handler

	for _, origin := range []string{
		"https://authui.non.jdwlabs.com",
		"http://localhost",
		"http://localhost:4200",
		"https://localhost:8443",
	} {
		if !preflightAllows(t, handler, origin) {
			t.Errorf("%s was refused", origin)
		}
	}
	for _, origin := range []string{
		"http://authui.non.jdwlabs.com",
		"http://localhost.evil.com",
		"http://evil-localhost:4200",
		"http://localhost:4200.evil.com",
		"http://127.0.0.1:4200",
	} {
		if preflightAllows(t, handler, origin) {
			t.Errorf("%s was allowed", origin)
		}
	}
}
