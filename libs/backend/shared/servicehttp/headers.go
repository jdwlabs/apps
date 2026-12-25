package servicehttp

import "net/http"

// SecurityHeaders sends the headers Spring Security's HeaderWriterFilter adds
// to every response the JVM serves, value for value, so a path group moved off
// the JVM does not silently lose them. Losing Cache-Control would matter most:
// these responses carry personal data, and without no-store a browser may keep
// a copy after sign-out.
//
// Strict-Transport-Security is sent unconditionally. TLS ends at the gateway,
// so this process never sees it, and browsers ignore the header on plain HTTP.
//
// The headers are set before next runs rather than when it writes, so an
// error response written by any inner layer carries them too. It belongs
// outermost for the same reason: the JVM writes them ahead of its CORS filter,
// so even a refused origin gets them.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-XSS-Protection", "0")
		w.Header().Set("Cache-Control", "no-cache, no-store, max-age=0, must-revalidate")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Expires", "0")
		w.Header().Set("Strict-Transport-Security", "max-age=31536000 ; includeSubDomains")
		next.ServeHTTP(w, r)
	})
}
