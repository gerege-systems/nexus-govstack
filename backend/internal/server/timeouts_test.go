package server

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/ai"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/identity/eid"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/security"
)

// /auth/eid/poll blocks for eid.PollWindow while the citizen decides. A write
// deadline shorter than that does not fail the request politely — Go closes the
// connection with nothing written, and nginx serves the citizen its own 502.
func TestWriteTimeoutOutlastsTheEIDPollWindow(t *testing.T) {
	if writeTimeout <= eid.PollWindow {
		t.Fatalf("writeTimeout %s does not outlast the e-ID poll window %s: every unanswered poll would 502", writeTimeout, eid.PollWindow)
	}
	if margin := writeTimeout - eid.PollWindow; margin < 5*time.Second {
		t.Errorf("only %s of margin over the e-ID poll window, too little for the round trip", margin)
	}
}

// A rollout stops the old release while requests may still be in flight. The
// stop has to outlast the longest of them, and Docker's stop_grace_period (60s
// in the deployment's compose file) has to outlast the stop, or the long poll is cut
// off by a SIGKILL instead.
func TestShutdownOutlastsTheLongestRequest(t *testing.T) {
	if shutdownTimeout <= writeTimeout {
		t.Fatalf("shutdownTimeout %s does not outlast writeTimeout %s", shutdownTimeout, writeTimeout)
	}
	if shutdownTimeout < 45*time.Second {
		t.Fatalf("shutdownTimeout %s is shorter than the 45s rollout drain", shutdownTimeout)
	}
	const stopGracePeriod = 60 * time.Second
	if total := shutdownTimeout + backgroundDrainTimeout + telemetryFlushTimeout; total >= stopGracePeriod {
		t.Fatalf("shutdown (%s) plus background drain (%s) plus telemetry flush (%s) does not fit in stop_grace_period %s",
			shutdownTimeout, backgroundDrainTimeout, telemetryFlushTimeout, stopGracePeriod)
	}
}

// The failure the citizen saw, reproduced in miniature: a handler that outlives
// the write deadline yields no response at all, not an error status.
func TestHandlerOutlivingTheWriteDeadlineYieldsNoResponse(t *testing.T) {
	for _, tc := range []struct {
		name         string
		writeTimeout time.Duration
		wantResponse bool
	}{
		{"deadline shorter than the handler", 150 * time.Millisecond, false},
		{"deadline outlasting the handler", 3 * time.Second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				time.Sleep(600 * time.Millisecond)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"state":"RUNNING"}`))
			}))
			srv.Config.WriteTimeout = tc.writeTimeout
			srv.Start()
			defer srv.Close()

			client := &http.Client{Timeout: 10 * time.Second}
			resp, err := client.Get(srv.URL)
			if err != nil {
				if tc.wantResponse {
					t.Fatalf("expected a response, got transport error: %v", err)
				}
				return // the connection closed unwritten — exactly what nginx reports as 502
			}
			defer func() { _ = resp.Body.Close() }()
			body, readErr := io.ReadAll(resp.Body)
			if !tc.wantResponse {
				if readErr == nil && len(body) > 0 {
					t.Fatalf("expected the connection to close unwritten, got %q", body)
				}
				return
			}
			if readErr != nil {
				t.Fatalf("reading the body failed: %v", readErr)
			}
			if string(body) != `{"state":"RUNNING"}` {
				t.Errorf("body = %q, want the RUNNING payload", body)
			}
		})
	}
}

// A long write deadline must not become a slowloris foothold: the header
// deadline is what bounds a client that opens a connection and dribbles.
func TestReadHeaderTimeoutBoundsSlowClients(t *testing.T) {
	if readHeaderTimeout <= 0 {
		t.Fatal("readHeaderTimeout is unset, so a stalled client holds a connection until writeTimeout")
	}
	if readHeaderTimeout >= writeTimeout {
		t.Errorf("readHeaderTimeout %s is not tighter than writeTimeout %s", readHeaderTimeout, writeTimeout)
	}

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srv.Config.ReadHeaderTimeout = 200 * time.Millisecond
	srv.Config.WriteTimeout = 5 * time.Second
	srv.Start()
	defer srv.Close()

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	// Send a request line and then stall, never completing the headers.
	if _, err = conn.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err = io.ReadAll(conn); err != nil {
		t.Fatalf("the server did not drop a stalled client: %v", err)
	}
}

// The assistant is asked synchronously inside a request too, and one answer is
// up to four model calls, each tried three times at a minute an attempt, with
// connector calls in between. ai.RequestTimeout is the one bound on all of it,
// counted from the handler's first line. It has to end before the write
// deadline with room to answer: past it the reply is lost on the socket, and
// because a write deadline cancels nothing the handler goes on spending the
// provider's tokens on an answer nobody receives.
func TestTheAssistantGivesUpBeforeTheWriteDeadline(t *testing.T) {
	// The same room the e-ID poll is held to above: the session, permission and
	// quota checks run before the handler does, and the refusal has to be
	// written after it.
	if margin := writeTimeout - ai.RequestTimeout; margin < 5*time.Second {
		t.Fatalf("ai.RequestTimeout %s leaves %s before writeTimeout %s; a slow model would be cut off unanswered instead of refused",
			ai.RequestTimeout, margin, writeTimeout)
	}
}

// A request whose body never finishes arriving is held until readTimeout, and
// the load shedder counts it all that while. One address cannot fill the shedder
// with them and shut everybody else out: not with the two anonymous forms that
// a browser posts from another site, nor inside the budget that apps have for
// asking about tokens.
func TestUnfinishedFormsFromOneAddressLeaveRoomForEveryoneElse(t *testing.T) {
	srv := httptest.NewUnstartedServer(routerUnderTest(t).(http.Handler))
	srv.Config.ReadTimeout, srv.Config.ReadHeaderTimeout, srv.Config.WriteTimeout = readTimeout, readHeaderTimeout, writeTimeout
	srv.Start()
	defer srv.Close()

	const sent = 400
	before := inFlight(t)
	for _, path := range []string{"/oauth2/logout", "/api/v1/auth/apple/callback", "/oauth2/introspect"} {
		for range sent {
			conn, err := net.Dial("tcp", srv.Listener.Addr().String())
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer func() { _ = conn.Close() }()
			_, _ = fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: x\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: 10\r\n\r\na", path)
		}
	}
	time.Sleep(500 * time.Millisecond)
	if held := inFlight(t) - before; held > security.UnfinishedBodiesPerIP {
		t.Errorf("%d of %d unfinished forms from one address are held, out of the thousand requests a replica serves at once", held, 3*sent)
	}
}

// inFlight is how many requests the load shedder counts now.
func inFlight(t *testing.T) int {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() == "resilience_in_flight_requests" {
			return int(family.GetMetric()[0].GetGauge().GetValue())
		}
	}
	t.Fatal("the load shedder's gauge is gone")
	return 0
}
