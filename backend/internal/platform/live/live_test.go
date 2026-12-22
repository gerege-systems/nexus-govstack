package live

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// An event reaches the streams of the users it names, and no one else's.
func TestAnEventReachesOnlyItsUsers(t *testing.T) {
	h := &Hub{streams: map[string]map[*stream]struct{}{}}
	a, a2, b := &stream{user: "a", ch: make(chan frame, 4)}, &stream{user: "a", ch: make(chan frame, 4)}, &stream{user: "b", ch: make(chan frame, 4)}
	for _, s := range []*stream{a, a2, b} {
		h.add(s)
	}
	h.dispatch(context.Background(), `{"t":"partners","u":["a"]}`)
	if len(a.ch) != 1 || len(a2.ch) != 1 || len(b.ch) != 0 {
		t.Fatalf("a %d, a2 %d, b %d", len(a.ch), len(a2.ch), len(b.ch))
	}
	if got := <-a.ch; got != (frame{"partners", "{}"}) {
		t.Fatalf("topic %v", got)
	}
	h.dispatch(context.Background(), `not json`)
	h.everyone("all")
	if len(b.ch) != 1 {
		t.Fatal("everyone missed b")
	}
	h.remove(b)
	h.dispatch(context.Background(), `{"t":"messages","u":["b"]}`)
	if len(b.ch) != 1 {
		t.Fatal("a removed stream still got an event")
	}
}

// A signal reaches its one user, as one line of data, without naming that user.
func TestASignalReachesItsUserOnOneLine(t *testing.T) {
	h := &Hub{streams: map[string]map[*stream]struct{}{}}
	a, b := &stream{user: "a", ch: make(chan frame, 4)}, &stream{user: "b", ch: make(chan frame, 4)}
	h.add(a)
	h.add(b)
	h.dispatchSignal(`{"u":"a","c":"c1","f":"p1","d":{"sdp":"v=0\r\no=- 1",
	  "type":"offer"}}`)
	if len(a.ch) != 1 || len(b.ch) != 0 {
		t.Fatalf("a %d, b %d", len(a.ch), len(b.ch))
	}
	got := <-a.ch
	want := `{"c":"c1","d":{"sdp":"v=0\r\no=- 1","type":"offer"},"from":"p1"}`
	if got.event != "signal" || got.data != want {
		t.Fatalf("got %v\nwant %s", got, want)
	}
	h.dispatchSignal(`{"u":"a","c":"c1","f":"p1"}`)
	h.dispatchSignal(`nope`)
	if len(a.ch) != 0 {
		t.Fatal("a signal without data, or not JSON, went out")
	}
}

// "typing" rides the same channel under its own event name; any other name is dropped.
func TestTypingIsItsOwnEventAndNothingElseIs(t *testing.T) {
	h := &Hub{streams: map[string]map[*stream]struct{}{}}
	a := &stream{user: "a", ch: make(chan frame, 4)}
	h.add(a)
	h.dispatchSignal(`{"e":"typing","u":"a","c":"c1","f":"p1","d":{}}`)
	if got := <-a.ch; got.event != "typing" {
		t.Fatalf("event %q", got.event)
	}
	h.dispatchSignal(`{"e":"messages","u":"a","c":"c1","f":"p1","d":{}}`)
	if len(a.ch) != 0 {
		t.Fatal("an event name outside the set went out")
	}
}

// http.Server.Shutdown does not cancel request contexts, so an open stream
// would hold it for its whole timeout. Close, registered as a shutdown hook,
// ends the streams so Shutdown finishes promptly; a stream asked for after
// that is refused with 503 so the page retries elsewhere.
func TestShutdownEndsOpenStreams(t *testing.T) {
	h := &Hub{streams: map[string]map[*stream]struct{}{}}
	srv := httptest.NewUnstartedServer(h.Handler(func(*http.Request) (string, bool) { return "a", true }))
	srv.Config.RegisterOnShutdown(h.Close)
	srv.Start()
	defer srv.Close()

	res, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
	if line, err := bufio.NewReader(res.Body).ReadString('\n'); err != nil || !strings.HasPrefix(line, "retry:") {
		t.Fatalf("stream did not open: %q %v", line, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	if err := srv.Config.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown waited on the open stream: %v after %s", err, time.Since(start))
	}

	rec := httptest.NewRecorder()
	h.Handler(func(*http.Request) (string, bool) { return "a", true })(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("a stream after Close got %d, want 503", rec.Code)
	}
	h.Close() // a second Close is harmless
}

// One person holds at most PerUser streams on a replica: past it the stream
// is refused, and a closed one makes room again.
func TestOnePersonHoldsAtMostPerUserStreams(t *testing.T) {
	h := &Hub{streams: map[string]map[*stream]struct{}{}}
	held := make([]*stream, 0, PerUser)
	for range PerUser {
		s := &stream{user: "a", ch: make(chan frame, 1)}
		if !h.add(s) {
			t.Fatalf("stream %d refused below the limit", len(held)+1)
		}
		held = append(held, s)
	}
	if h.add(&stream{user: "a", ch: make(chan frame, 1)}) {
		t.Fatal("a stream past PerUser was opened")
	}
	if !h.add(&stream{user: "b", ch: make(chan frame, 1)}) {
		t.Fatal("another person's stream was refused")
	}
	h.remove(held[0])
	if !h.add(&stream{user: "a", ch: make(chan frame, 1)}) {
		t.Fatal("a closed stream did not make room")
	}
}
