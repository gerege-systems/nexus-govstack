package resilience_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/resilience"
)

// With every slot taken by long polls, the healthcheck still answers — and a
// path that is merely a prefix of an exempt one is still shed.
func TestExemptPathsAreNeverShed(t *testing.T) {
	ls := resilience.NewLoadShedder(1).Exempt("/health", "/ready")
	entered := make(chan struct{})
	release := make(chan struct{})
	handler := ls.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/poll" {
			entered <- struct{}{}
			<-release
		}
		w.WriteHeader(http.StatusOK)
	}))

	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/poll", nil))
	}()
	<-entered

	for _, path := range []string{"/health", "/ready"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("%s answered %d while the shedder was full, want 200", path, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("/healthz answered %d while the shedder was full, want 503", rec.Code)
	}

	close(release)
	<-done
}
