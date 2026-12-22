package httpx

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The cap is only worth having if a body over it never reaches the handler as
// a whole, whether or not the client said how big it was.
func TestLimitBody(t *testing.T) {
	const limit = 16
	handler := LimitBody(func(*http.Request) int64 { return limit })(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			var tooLarge *http.MaxBytesError
			if !errors.As(err, &tooLarge) {
				t.Errorf("reading an oversized body failed with %v, want *http.MaxBytesError", err)
			}
			Error(w, http.StatusBadRequest, "read failed")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))

	t.Run("a declared length over the cap is refused before the handler", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(strings.Repeat("a", limit+1))))
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status %d, want 413", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "PAYLOAD_TOO_LARGE") {
			t.Errorf("body %q does not carry the machine-readable code", rec.Body.String())
		}
	})

	t.Run("an undeclared length is cut off at the cap", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(strings.Repeat("a", limit+1)))
		req.ContentLength = -1 // chunked: the client did not say
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status %d, want the handler's read to fail", rec.Code)
		}
	})

	t.Run("a body within the cap is untouched", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(strings.Repeat("a", limit))))
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status %d, want 204", rec.Code)
		}
	})

	t.Run("a request without a body passes", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status %d, want 204", rec.Code)
		}
	})
}
