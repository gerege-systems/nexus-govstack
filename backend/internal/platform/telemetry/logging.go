/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Putting the request back into the log line.
 */

package telemetry

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"go.opentelemetry.io/otel/trace"
)

// ContextHandler adds request_id and workspace_id to every record written while a
// request is being served.
//
// Without it, a log line in Loki can be searched by its text and by nothing
// else: the four lines a failing request produced are scattered among the
// thousand lines the other requests produced at the same moment, and nothing
// says which workspace any of them belonged to. Passing the two through by
// hand would have meant editing several hundred slog calls and would have been
// missed by the next one written.
//
// The attributes are read from the context slog already carries. Neither is put
// on the record when it is absent, which is every log line outside a request —
// startup, the housekeeping sweeps, the shutdown.
type ContextHandler struct {
	slog.Handler
}

// NewContextHandler wraps an existing handler.
func NewContextHandler(inner slog.Handler) *ContextHandler {
	return &ContextHandler{Handler: inner}
}

func (h *ContextHandler) Handle(ctx context.Context, record slog.Record) error {
	if id := chimiddleware.GetReqID(ctx); id != "" {
		record.AddAttrs(slog.String("request_id", id))
	}
	if workspaceID, err := nexus.WorkspaceID(ctx); err == nil && !hasAttr(record, "workspace_id") {
		record.AddAttrs(slog.String("workspace_id", workspaceID))
	}
	// The trace, when there is one. This is the join between the two halves of
	// an investigation: Grafana's Loki datasource is configured with a derived
	// field on `trace_id`, so the log line grows a button that opens the trace
	// it belongs to, and Tempo's view links back to the logs.
	//
	// Deliberately not the otelslog bridge. That is a handler which *ships logs
	// over OTLP* — a second delivery path for something Alloy already carries
	// to Loki, and one that would put log delivery on the tracing endpoint's
	// availability. Two attributes on a record is the part that was wanted.
	if span := trace.SpanContextFromContext(ctx); span.IsValid() {
		record.AddAttrs(
			slog.String("trace_id", span.TraceID().String()),
			slog.String("span_id", span.SpanID().String()),
		)
	}
	return h.Handler.Handle(ctx, record)
}

// hasAttr says whether the record names the key itself, so that a call that
// passes workspace_id does not get a second one in the same JSON object.
func hasAttr(record slog.Record, key string) bool {
	found := false
	record.Attrs(func(attr slog.Attr) bool {
		found = attr.Key == key
		return !found
	})
	return found
}

// WithAttrs and WithGroup have to return a *ContextHandler too. Promoting the
// embedded handler's versions would hand back the inner handler and drop the
// context attributes for every logger derived with slog.With — which is most of
// them.
func (h *ContextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &ContextHandler{Handler: h.Handler.WithAttrs(attrs)}
}

func (h *ContextHandler) WithGroup(name string) slog.Handler {
	return &ContextHandler{Handler: h.Handler.WithGroup(name)}
}

// SetupLogging installs the process-wide logger and returns it.
//
// JSON in every environment, which is what this process has always emitted and
// what Alloy ships to Loki without a parsing stage. A text handler for local
// work was considered and rejected: the one thing worse than JSON in a terminal
// is a production incident investigated against a log format nobody has seen
// since development.
func SetupLogging(level slog.Level) *slog.Logger {
	handler := NewContextHandler(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level, ReplaceAttr: utcTime}))
	logger := slog.New(handler)
	slog.SetDefault(logger)
	return logger
}

// utcTime writes a record's time in UTC, whatever zone the process runs in, so
// that logs of several services line up (GovStack govstack-cfr-data#req-2).
func utcTime(groups []string, attr slog.Attr) slog.Attr {
	if len(groups) == 0 && attr.Key == slog.TimeKey && attr.Value.Kind() == slog.KindTime {
		attr.Value = slog.TimeValue(attr.Value.Time().UTC())
	}
	return attr
}

// RequestLogger writes one structured line per request.
//
// It replaces chi's middleware.Logger, which wrote a coloured human line
// straight to stdout: a second, unparseable format in the middle of a JSON
// stream, carrying no request id, no workspace and no route pattern, and printing
// the raw path — which for a request that includes a token in the query is a
// credential written to the log.
//
// The route pattern is logged rather than the URL, for the same reason the
// metrics middleware labels by it.
func RequestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := chimiddleware.NewWrapResponseWriter(w, r.ProtoMajor)

		next.ServeHTTP(ww, r)

		status := responseStatus(r, ww)

		level := slog.LevelInfo
		if status >= http.StatusInternalServerError {
			level = slog.LevelError
		}
		// r.Context() rather than context.Background(): that is what carries
		// the request id and the workspace for ContextHandler to pick up.
		slog.Log(r.Context(), level, "http_request",
			"method", r.Method,
			"route", routePattern(r),
			"status", status,
			"duration_ms", time.Since(start).Milliseconds(),
			"bytes", ww.BytesWritten(),
		)
	})
}
