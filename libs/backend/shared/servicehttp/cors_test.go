package servicehttp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func springShapedCORS() CORS {
	// The three lists SecurityConfig's CorsConfigurationSource registers for
	// "/**", transcribed verbatim.
	return CORS{
		AllowedOriginPatterns: []string{"http://*:[*]", "https://*:[*]"},
		AllowedMethods:        []string{"GET", "POST", "PUT", "DELETE", "HEAD", "PATCH", "OPTIONS"},
		AllowedHeaders:        []string{"Authorization", "Content-Type"},
	}
}

func corsHandler(reached *bool) http.Handler {
	return springShapedCORS().Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		*reached = true
		w.WriteHeader(http.StatusTeapot)
	}))
}

func TestAPreflightIsAnsweredWithoutReachingTheWrappedHandler(t *testing.T) {
	// The deployed service answers OPTIONS through CorsFilter before the JWT
	// filter runs. A browser never puts an Authorization header on a preflight,
	// so anything that authenticated it would refuse every cross-origin call.
	reached := false
	request := httptest.NewRequest(http.MethodOptions, "/api/resources/1", nil)
	request.Header.Set("Origin", "http://localhost:4200")
	request.Header.Set("Access-Control-Request-Method", "GET")
	request.Header.Set("Access-Control-Request-Headers", "authorization,content-type")
	response := httptest.NewRecorder()

	corsHandler(&reached).ServeHTTP(response, request)

	if reached {
		t.Error("the preflight reached the wrapped handler; the CORS layer must answer it")
	}
	if response.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", response.Code, http.StatusOK)
	}
	if body := response.Body.String(); body != "" {
		t.Errorf("body = %q, want empty", body)
	}
	if got, want := response.Header().Get("Access-Control-Allow-Origin"), "http://localhost:4200"; got != want {
		t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, want)
	}
	if got, want := response.Header().Get("Access-Control-Allow-Methods"),
		"GET, POST, PUT, DELETE, HEAD, PATCH, OPTIONS"; got != want {
		t.Errorf("Access-Control-Allow-Methods = %q, want %q", got, want)
	}
	if got, want := response.Header().Get("Access-Control-Allow-Headers"), "authorization, content-type"; got != want {
		t.Errorf("Access-Control-Allow-Headers = %q, want %q", got, want)
	}
	if got := response.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Errorf("Access-Control-Allow-Credentials = %q; the JVM configures no credentials", got)
	}
	// No max age either, so a browser repeats the preflight on the next
	// cross-origin request rather than caching this answer.
	if got := response.Header().Get("Access-Control-Max-Age"); got != "" {
		t.Errorf("Access-Control-Max-Age = %q; the JVM sets none", got)
	}
}

func TestEveryResponseVariesOnTheCorsRequestHeaders(t *testing.T) {
	// Spring adds all three unconditionally, so a shared cache cannot serve one
	// origin's response to another.
	reached := false
	request := httptest.NewRequest(http.MethodGet, "/api/resources/1", nil)
	response := httptest.NewRecorder()

	corsHandler(&reached).ServeHTTP(response, request)

	vary := response.Header().Values("Vary")
	for _, want := range []string{"Origin", "Access-Control-Request-Method", "Access-Control-Request-Headers"} {
		if !contains(vary, want) {
			t.Errorf("Vary = %v, want it to include %q", vary, want)
		}
	}
}

func TestARequestWithNoOriginPassesThroughUntouched(t *testing.T) {
	reached := false
	request := httptest.NewRequest(http.MethodGet, "/api/resources/1", nil)
	response := httptest.NewRecorder()

	corsHandler(&reached).ServeHTTP(response, request)

	if !reached {
		t.Fatal("a same-origin request did not reach the wrapped handler")
	}
	if got := response.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("Access-Control-Allow-Origin = %q, want unset for a non-CORS request", got)
	}
}

func TestAnActualCrossOriginRequestIsAllowedAndStillServed(t *testing.T) {
	reached := false
	request := httptest.NewRequest(http.MethodGet, "/api/resources/1", nil)
	request.Header.Set("Origin", "https://app.example.com:8443")
	response := httptest.NewRecorder()

	corsHandler(&reached).ServeHTTP(response, request)

	if !reached {
		t.Fatal("an allowed cross-origin request did not reach the wrapped handler")
	}
	if response.Code != http.StatusTeapot {
		t.Errorf("status = %d, want the wrapped handler's %d", response.Code, http.StatusTeapot)
	}
	if got, want := response.Header().Get("Access-Control-Allow-Origin"), "https://app.example.com:8443"; got != want {
		t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, want)
	}
}

func TestACorsRequestThatFailsACheckIsRefused(t *testing.T) {
	cases := []struct {
		name    string
		method  string
		headers map[string]string
	}{
		{
			name:   "an origin outside the allowed patterns",
			method: http.MethodOptions,
			headers: map[string]string{
				"Origin":                        "file://local",
				"Access-Control-Request-Method": "GET",
			},
		},
		{
			name:   "a method outside the allowed list",
			method: http.MethodOptions,
			headers: map[string]string{
				"Origin":                        "http://localhost:4200",
				"Access-Control-Request-Method": "TRACE",
			},
		},
		{
			name:   "a request header outside the allowed list",
			method: http.MethodOptions,
			headers: map[string]string{
				"Origin":                         "http://localhost:4200",
				"Access-Control-Request-Method":  "GET",
				"Access-Control-Request-Headers": "X-Smuggled",
			},
		},
		{
			name:    "an actual request from an origin outside the patterns",
			method:  http.MethodGet,
			headers: map[string]string{"Origin": "file://local"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reached := false
			request := httptest.NewRequest(tc.method, "/api/resources/1", nil)
			for name, value := range tc.headers {
				request.Header.Set(name, value)
			}
			response := httptest.NewRecorder()

			corsHandler(&reached).ServeHTTP(response, request)

			if reached {
				t.Error("a refused request reached the wrapped handler")
			}
			if response.Code != http.StatusForbidden {
				t.Errorf("status = %d, want %d", response.Code, http.StatusForbidden)
			}
			if got, want := response.Body.String(), "Invalid CORS request"; got != want {
				t.Errorf("body = %q, want %q", got, want)
			}
		})
	}
}

func TestTheOriginPatternSyntaxMatchesWhatSpringMatches(t *testing.T) {
	cases := []struct {
		pattern string
		origin  string
		want    bool
	}{
		{pattern: "http://*:[*]", origin: "http://localhost:4200", want: true},
		{pattern: "http://*:[*]", origin: "http://localhost", want: true},
		{pattern: "http://*:[*]", origin: "https://localhost:4200", want: false},
		{pattern: "https://*:[*]", origin: "https://app.example.com:8443", want: true},
		{pattern: "http://*:[*]", origin: "file://local", want: false},
		{pattern: "https://app.example.com:[443]", origin: "https://app.example.com:443", want: true},
		{pattern: "https://app.example.com:[443]", origin: "https://app.example.com:8443", want: false},
		{pattern: "https://app.example.com", origin: "https://app.example.com", want: true},
		{pattern: "https://app.example.com", origin: "https://app.example.com:443", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.pattern+" vs "+tc.origin, func(t *testing.T) {
			got := matchesOriginPattern(tc.pattern, tc.origin)

			if got != tc.want {
				t.Errorf("matchesOriginPattern(%q, %q) = %v, want %v", tc.pattern, tc.origin, got, tc.want)
			}
		})
	}
}

func TestAllowsOriginChecksEveryConfiguredPattern(t *testing.T) {
	cases := []struct {
		name     string
		patterns []string
		origin   string
		want     bool
	}{
		{
			name:     "the first pattern matches",
			patterns: []string{"http://localhost:[*]", "https://app.example.com"},
			origin:   "http://localhost:4200",
			want:     true,
		},
		{
			name:     "a later pattern matches",
			patterns: []string{"http://localhost:[*]", "https://app.example.com"},
			origin:   "https://app.example.com",
			want:     true,
		},
		{
			name:     "no configured pattern matches",
			patterns: []string{"http://localhost:[*]", "https://*:[*]"},
			origin:   "file://local",
			want:     false,
		},
		{
			name:     "no patterns configured refuses every origin",
			patterns: nil,
			origin:   "http://localhost:4200",
			want:     false,
		},
		{
			name:     "an empty origin is refused when no pattern matches it",
			patterns: []string{"http://*:[*]"},
			origin:   "",
			want:     false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config := CORS{AllowedOriginPatterns: tc.patterns}

			if got := config.allowsOrigin(tc.origin); got != tc.want {
				t.Errorf("allowsOrigin(%q) = %v, want %v", tc.origin, got, tc.want)
			}
		})
	}
}

func TestAllowsMethodComparesNamesCaseInsensitively(t *testing.T) {
	cases := []struct {
		name    string
		allowed []string
		method  string
		want    bool
	}{
		{
			name:    "an exact upper-case match",
			allowed: []string{"GET", "POST"},
			method:  "GET",
			want:    true,
		},
		{
			name:    "a lower-case request matches an upper-case entry",
			allowed: []string{"GET", "POST"},
			method:  "get",
			want:    true,
		},
		{
			name:    "an upper-case request matches a mixed-case entry",
			allowed: []string{"Get", "Post"},
			method:  "GET",
			want:    true,
		},
		{
			name:    "a later entry matches",
			allowed: []string{"GET", "PATCH"},
			method:  "patch",
			want:    true,
		},
		{
			name:    "a method outside the allowed list",
			allowed: []string{"GET", "POST"},
			method:  "TRACE",
			want:    false,
		},
		{
			name:    "no allowed methods refuses the request method",
			allowed: nil,
			method:  "GET",
			want:    false,
		},
		{
			name:    "an empty method is not allowed by a configured list",
			allowed: []string{"GET", "POST"},
			method:  "",
			want:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config := CORS{AllowedMethods: tc.allowed}

			if got := config.allowsMethod(tc.method); got != tc.want {
				t.Errorf("allowsMethod(%q) = %v, want %v", tc.method, got, tc.want)
			}
		})
	}
}

func TestAllowedRequestHeadersEchoesPermittedNamesAndRefusesOthers(t *testing.T) {
	allowed := []string{"Authorization", "Content-Type"}
	cases := []struct {
		name      string
		allowed   []string
		requested string
		want      string
		wantOK    bool
	}{
		{
			name:      "no requested headers is allowed with nothing to echo",
			allowed:   allowed,
			requested: "",
			want:      "",
			wantOK:    true,
		},
		{
			name:      "a whitespace-only request is treated as none",
			allowed:   allowed,
			requested: "   ",
			want:      "",
			wantOK:    true,
		},
		{
			name:      "empty entries between commas are skipped",
			allowed:   allowed,
			requested: " , ",
			want:      "",
			wantOK:    true,
		},
		{
			name:      "one permitted header is echoed as requested",
			allowed:   allowed,
			requested: "Authorization",
			want:      "Authorization",
			wantOK:    true,
		},
		{
			name:      "a browser's lower-case names match and are echoed",
			allowed:   allowed,
			requested: "authorization,content-type",
			want:      "authorization, content-type",
			wantOK:    true,
		},
		{
			name:      "mixed-case names match and are echoed",
			allowed:   allowed,
			requested: "AUTHORIZATION, Content-Type",
			want:      "AUTHORIZATION, Content-Type",
			wantOK:    true,
		},
		{
			name:      "a lower-case allowed entry matches a differently-cased request",
			allowed:   []string{"authorization", "content-type"},
			requested: "Authorization, Content-Type",
			want:      "Authorization, Content-Type",
			wantOK:    true,
		},
		{
			name:      "blank entries around a permitted header are dropped",
			allowed:   allowed,
			requested: " , Authorization , ",
			want:      "Authorization",
			wantOK:    true,
		},
		{
			name:      "one unpermitted header refuses the whole preflight",
			allowed:   allowed,
			requested: "Authorization, X-Smuggled",
			want:      "",
			wantOK:    false,
		},
		{
			name:      "no allowed headers refuses a requested header",
			allowed:   nil,
			requested: "Authorization",
			want:      "",
			wantOK:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config := CORS{AllowedHeaders: tc.allowed}

			got, ok := config.allowedRequestHeaders(tc.requested)
			if ok != tc.wantOK {
				t.Errorf("allowedRequestHeaders(%q) ok = %v, want %v", tc.requested, ok, tc.wantOK)
			}
			if got != tc.want {
				t.Errorf("allowedRequestHeaders(%q) = %q, want %q", tc.requested, got, tc.want)
			}
		})
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		for _, entry := range strings.Split(value, ",") {
			if strings.TrimSpace(entry) == want {
				return true
			}
		}
	}
	return false
}
