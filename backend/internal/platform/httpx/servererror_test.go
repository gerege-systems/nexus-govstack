package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	chimiddleware "github.com/go-chi/chi/v5/middleware"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
)

// ServerError is Error(w, 500, message) with the cause on record: the client
// gets the same bytes it always got, and the log gets the one thing the access
// log cannot say.
func TestServerErrorAnswersAsErrorDoesAndLogsTheCauseOnce(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(telemetry.NewContextHandler(slog.NewJSONHandler(&logged, nil))))
	t.Cleanup(func() { slog.SetDefault(previous) })

	want := httptest.NewRecorder()
	Error(want, http.StatusInternalServerError, "could not save the workspace")

	r := httptest.NewRequest(http.MethodPut, "/api/v1/workspace?token=in-the-query", nil)
	r.Header.Set("Authorization", "Bearer in-the-header")
	r = r.WithContext(context.WithValue(r.Context(), chimiddleware.RequestIDKey, "req-7"))
	got := httptest.NewRecorder()
	ServerError(got, r, errors.New("begin: timeout: context deadline exceeded"), "could not save the workspace")

	if got.Code != http.StatusInternalServerError {
		t.Fatalf("answered %d, want 500", got.Code)
	}
	if got.Body.String() != want.Body.String() || !reflect.DeepEqual(got.Header(), want.Header()) {
		t.Fatalf("the response differs from Error's:\n got %q %v\nwant %q %v",
			got.Body, got.Header(), want.Body, want.Header())
	}
	if strings.Contains(got.Body.String(), "deadline") {
		t.Fatalf("the cause reached the client: %s", got.Body)
	}

	lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("want one log line, got %d: %s", len(lines), &logged)
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &line); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"level":      "ERROR",
		"msg":        "could not save the workspace",
		"error":      "begin: timeout: context deadline exceeded",
		"request_id": "req-7",
	} {
		if line[key] != value {
			t.Errorf("log %s = %v, want %q", key, line[key], value)
		}
	}
	// The error and the request's identity, and nothing else of the request.
	for _, secret := range []string{"in-the-query", "in-the-header"} {
		if strings.Contains(lines[0], secret) {
			t.Errorf("the log line carries %s: %s", secret, lines[0])
		}
	}
}

// A client that went away is not a server failure. The answer is written the
// same — nobody reads it — and the cause is still on record, but at Info: only
// a cancelled request is read that way, and a deadline that ran out is ours.
func TestServerErrorLogsAClientThatWentAwayAtInfo(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, release := context.WithTimeout(context.Background(), 0)
	defer release()

	for _, tc := range []struct {
		name  string
		ctx   context.Context
		level string
	}{
		{"cancelled by the client", cancelled, "INFO"},
		{"deadline exceeded", expired, "ERROR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logged bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(telemetry.NewContextHandler(slog.NewJSONHandler(&logged, nil))))
			t.Cleanup(func() { slog.SetDefault(previous) })

			ctx := context.WithValue(tc.ctx, chimiddleware.RequestIDKey, "req-8")
			r := httptest.NewRequest(http.MethodGet, "/api/v1/workspace", nil).WithContext(ctx)
			got := httptest.NewRecorder()
			ServerError(got, r, tc.ctx.Err(), "could not load the workspace")

			if got.Code != http.StatusInternalServerError ||
				strings.TrimSpace(got.Body.String()) != `{"error":"could not load the workspace"}` {
				t.Fatalf("the response changed: %d %s", got.Code, got.Body)
			}
			lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
			if len(lines) != 1 {
				t.Fatalf("want one log line, got %d: %s", len(lines), &logged)
			}
			var line map[string]any
			if err := json.Unmarshal([]byte(lines[0]), &line); err != nil {
				t.Fatal(err)
			}
			for key, value := range map[string]string{
				"level":      tc.level,
				"msg":        "could not load the workspace",
				"error":      tc.ctx.Err().Error(),
				"request_id": "req-8",
			} {
				if line[key] != value {
					t.Errorf("log %s = %v, want %q", key, line[key], value)
				}
			}
		})
	}
}
