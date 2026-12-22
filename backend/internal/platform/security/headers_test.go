package security

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The artifact frame is a sandbox that no request leaves; every other page
// keeps the shell's policy and cannot be framed.
func TestTheArtifactFrameIsASandboxWithoutTheNetwork(t *testing.T) {
	handler := HeadersMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	headers := func(path string) http.Header {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Header()
	}
	artifact := headers(ArtifactPath)
	csp := artifact.Get("Content-Security-Policy")
	for _, want := range []string{"sandbox allow-scripts", "default-src 'none'", "form-action 'none'", "frame-ancestors 'self'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("artifact CSP %q lacks %q", csp, want)
		}
	}
	for _, never := range []string{"allow-same-origin", "connect-src", "'self'; script"} {
		if strings.Contains(csp, never) {
			t.Errorf("artifact CSP %q has %q", csp, never)
		}
	}
	if artifact.Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Errorf("artifact X-Frame-Options = %q", artifact.Get("X-Frame-Options"))
	}
	for _, path := range []string{"/", "/artifact/x", "/c/1"} {
		if h := headers(path); h.Get("X-Frame-Options") != "DENY" || strings.Contains(h.Get("Content-Security-Policy"), "unsafe-inline'; style") && strings.Contains(h.Get("Content-Security-Policy"), "script-src 'unsafe-inline'") {
			t.Errorf("%s: %v", path, h)
		}
	}
}
