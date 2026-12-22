package security_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
	"github.com/google/uuid"
)

// A signed-in person has a budget of their own: past it they get 429 while
// somebody else does not, a request naming nobody is left to the address-based
// limits, a raised ceiling applies at once, and 0 switches it off.
func TestAPersonHasTheirOwnRequestBudget(t *testing.T) {
	url := os.Getenv("TEST_REDIS_URL")
	if url == "" {
		t.Skip("TEST_REDIS_URL is not set")
	}
	client := cache.Dial(url)
	if err := client.Ping(context.Background()).Err(); err != nil {
		t.Skipf("Redis is not answering: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	var ceiling atomic.Int64
	ceiling.Store(3)
	limit := security.PerCaller(
		security.NewUserLimiter(client, "test-user-"+uuid.NewString()[:8], func() int { return int(ceiling.Load()) }, time.Minute),
		func(r *http.Request) string { return r.Header.Get("X-Test-User") })
	h := limit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	ask := func(user string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		if user != "" {
			req.Header.Set("X-Test-User", user)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	ann, bat := uuid.NewString(), uuid.NewString()
	for i := range 3 {
		if code := ask(ann); code != http.StatusNoContent {
			t.Fatalf("request %d within the budget: %d", i+1, code)
		}
	}
	if code := ask(ann); code != http.StatusTooManyRequests {
		t.Fatalf("past the budget: %d", code)
	}
	if code := ask(bat); code != http.StatusNoContent {
		t.Errorf("another person was refused: %d", code)
	}
	for range 5 {
		if code := ask(""); code != http.StatusNoContent {
			t.Fatalf("a request naming nobody was refused: %d", code)
		}
	}
	ceiling.Store(10)
	if code := ask(ann); code != http.StatusNoContent {
		t.Errorf("the raised ceiling did not apply: %d", code)
	}
	ceiling.Store(0)
	for range 20 {
		if code := ask(ann); code != http.StatusNoContent {
			t.Fatalf("0 did not switch the budget off: %d", code)
		}
	}
}
