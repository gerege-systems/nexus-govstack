package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
)

// What a session that did not resolve is answered with.
//
// The two answers mean opposite things to a client. 401 is "sign in again",
// and the shell obeys it; 503 is "ask again", and the session survives. A
// database that could not answer used to get the first, so a full pool looked
// to everybody like being signed out — and the log said nothing about why.

// captureLog swaps the process logger for one writing JSON lines to a buffer,
// through the same ContextHandler the server installs.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(telemetry.NewContextHandler(slog.NewJSONHandler(&buf, nil))))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buf
}

func requestWithID(id string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	return r.WithContext(context.WithValue(r.Context(), chimiddleware.RequestIDKey, id))
}

func TestAnInvalidSessionIsStillA401(t *testing.T) {
	for _, err := range []error{ErrSessionInvalid, fmt.Errorf("resolve session: %w", ErrSessionInvalid)} {
		logged := captureLog(t)
		rec := httptest.NewRecorder()

		refuseUnresolved(rec, requestWithID("req-1"), err)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%v answered %d, want 401", err, rec.Code)
		}
		if got := strings.TrimSpace(rec.Body.String()); got != `{"error":"unauthorized: invalid or expired session"}` {
			t.Fatalf("the 401 body changed: %s", got)
		}
		if logged.Len() != 0 {
			t.Fatalf("an expired session is not an incident, but it was logged: %s", logged)
		}
	}
}

func TestAFailedSessionLookupIsA503AndIsLogged(t *testing.T) {
	logged := captureLog(t)
	rec := httptest.NewRecorder()
	cause := errors.New("resolve session: timeout: context deadline exceeded")

	refuseUnresolved(rec, requestWithID("req-2"), cause)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("a failed lookup answered %d, want 503", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "deadline") {
		t.Fatalf("the cause reached the client: %s", rec.Body)
	}
	if len(rec.Header().Values("Set-Cookie")) != 0 {
		t.Fatal("the session cookie was touched; the session may be perfectly good")
	}
	lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("want one log line, got %d: %s", len(lines), logged)
	}
	for _, want := range []string{`"level":"ERROR"`, "context deadline exceeded", `"request_id":"req-2"`} {
		if !strings.Contains(lines[0], want) {
			t.Fatalf("the log line is missing %s: %s", want, lines[0])
		}
	}
}

// A lookup that failed because the client went away is still a 503 — the
// answer goes nowhere — but it is not an incident: same line, at Info. A
// deadline that ran out on the request is ours and stays an Error.
func TestALookupTheClientAbandonedIsLoggedAtInfo(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, release := context.WithTimeout(context.Background(), 0)
	defer release()

	for _, tc := range []struct {
		name  string
		ctx   context.Context
		level string
	}{
		{"cancelled by the client", cancelled, `"level":"INFO"`},
		{"deadline exceeded", expired, `"level":"ERROR"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logged := captureLog(t)
			rec := httptest.NewRecorder()
			req := requestWithID("req-4")
			req = req.WithContext(context.WithValue(tc.ctx, chimiddleware.RequestIDKey, "req-4"))

			refuseUnresolved(rec, req, fmt.Errorf("resolve session: %w", tc.ctx.Err()))

			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("answered %d, want 503", rec.Code)
			}
			lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
			if len(lines) != 1 {
				t.Fatalf("want one log line, got %d: %s", len(lines), logged)
			}
			for _, want := range []string{tc.level, `"msg":"could not resolve the session"`, tc.ctx.Err().Error(), `"request_id":"req-4"`} {
				if !strings.Contains(lines[0], want) {
					t.Fatalf("the log line is missing %s: %s", want, lines[0])
				}
			}
		})
	}
}

// The same through Middleware itself, with a pool that cannot serve: closed,
// so no connection is attempted and the failure is the pool's own.
func TestMiddlewareAnswers503WhenTheSessionCannotBeLookedUp(t *testing.T) {
	logged := captureLog(t)
	pool, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/db")
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	h := &Handlers{sessions: NewSessionStore(pool, time.Hour)}

	var reached bool
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true })
	req := requestWithID("req-3")
	req.Header.Set("Authorization", "Bearer not-a-real-token")
	rec := httptest.NewRecorder()

	h.Middleware(next).ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable || reached {
		t.Fatalf("answered %d, reached the handler: %v; want 503 and not reached", rec.Code, reached)
	}
	if strings.Count(logged.String(), "could not resolve the session") != 1 {
		t.Fatalf("want the cause logged once: %s", logged)
	}
	if strings.Contains(logged.String(), "not-a-real-token") {
		t.Fatalf("the session token was logged: %s", logged)
	}
}
