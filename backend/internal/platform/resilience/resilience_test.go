package resilience_test

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/resilience"
)

func TestLoadShedder(t *testing.T) {
	ls := resilience.NewLoadShedder(2) // Max 2 concurrent
	entered := make(chan struct{})
	release := make(chan struct{})
	handler := ls.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Held open until the test says so, rather than for a guessed duration:
		// the shedding decision is made while these two are in flight.
		entered <- struct{}{}
		<-release
		w.WriteHeader(http.StatusOK)
	}))

	var wg sync.WaitGroup
	var successCount int64
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest("GET", "/test", nil))
			if rec.Code == http.StatusOK {
				atomic.AddInt64(&successCount, 1)
			}
		}()
	}
	<-entered
	<-entered

	// Both slots are taken, so every further request is shed at once.
	for i := range 3 {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", "/test", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("request %d over the limit answered %d, want 503", i+1, rec.Code)
		}
	}

	close(release)
	wg.Wait()
	if successCount != 2 {
		t.Errorf("%d of the two admitted requests succeeded", successCount)
	}
}
