package servicehttp

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Captured from a live JVM response.
var jvmSecurityHeaders = map[string]string{
	"X-Content-Type-Options":    "nosniff",
	"X-Frame-Options":           "DENY",
	"X-XSS-Protection":          "0",
	"Cache-Control":             "no-cache, no-store, max-age=0, must-revalidate",
	"Pragma":                    "no-cache",
	"Expires":                   "0",
	"Strict-Transport-Security": "max-age=31536000 ; includeSubDomains",
}

func TestSecurityHeadersAreOnEveryResponseWhateverTheStatus(t *testing.T) {
	// The headers are set before the wrapped handler runs, so a handler that
	// writes an error and returns early still sends them.
	for _, status := range []int{http.StatusOK, http.StatusUnauthorized, http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			handler := SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "refused", status)
			}))
			response := httptest.NewRecorder()

			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/resources", nil))

			if response.Code != status {
				t.Fatalf("status = %d, want %d", response.Code, status)
			}
			assertSecurityHeaders(t, response.Header())
		})
	}
}

func assertSecurityHeaders(t *testing.T, header http.Header) {
	t.Helper()
	for name, want := range jvmSecurityHeaders {
		if got := header.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}
