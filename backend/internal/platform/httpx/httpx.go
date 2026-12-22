/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The two response helpers moved to `backend/pkg/nexus`, where an app module in
 * another repository can reach them. These forward, so the platform's own
 * handlers did not all have to change on the same day — and so there is one
 * implementation rather than two that could answer differently.
 */

package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// JSON writes value as the whole response body.
func JSON(w http.ResponseWriter, status int, value any) { nexus.JSON(w, status, value) }

// Error answers with {"error": message}.
func Error(w http.ResponseWriter, status int, message string) { nexus.Error(w, status, message) }

// ErrorCode answers with {"error": message, "code": code}.
//
// message stays under "error", which is what every client reads and renders
// as it is — so it is written in the language the screen shows. code is a
// stable machine-readable reason a client can branch on or translate.
func ErrorCode(w http.ResponseWriter, status int, code, message string) {
	nexus.JSON(w, status, map[string]string{"error": message, "code": code})
}

// ServerError logs err against the request and answers 500 with
// {"error": message}, exactly as Error would.
//
// A 500 whose cause was dropped can only be diagnosed by reproducing it: the
// access log has the status and the route, never the reason, and error
// tracking sees panics alone. A third of the handlers answered that way. The
// request's context is what puts request_id and workspace_id on the line
// (telemetry.ContextHandler), so the cause is found from the access-log line
// of the same request.
//
// message is the fixed sentence the client reads, and it is the log line's
// text too; err goes to the log and nowhere else. Hand it the error and
// nothing about the request — no token, password, code or address.
func ServerError(w http.ResponseWriter, r *http.Request, err error, message string) {
	LogFailure(r, message, err)
	Error(w, http.StatusInternalServerError, message)
}

// LogFailure logs err against the request, at Error — unless the client has
// gone away, and then at Info.
//
// A request the client cancelled fails wherever its context is next looked at:
// a query, a pool acquire, a call out. That is the client's doing and nothing
// to act on, and logged at Error every closed tab and every navigation away
// counts as a server failure. Only cancellation is read that way. A deadline
// that ran out is ours — something was too slow — and stays an Error.
func LogFailure(r *http.Request, message string, err error) {
	level := slog.LevelError
	if errors.Is(r.Context().Err(), context.Canceled) {
		level = slog.LevelInfo
	}
	slog.Log(r.Context(), level, message, "error", err)
}

// DecodeLimited reads a JSON request body no larger than max bytes.
//
// A handler that decodes an unbounded body is a handler that can be handed a
// gigabyte, and the cost is paid before any check the handler makes. Every
// caller names its own ceiling because the honest size differs by two orders of
// magnitude across them — a PIN, a pasted document, a base64 recording.
//
// It lived in ai_handlers.go as an unexported helper until 2026-08-23, which is
// where it was first needed rather than where it belonged. When the assistant
// left for internal/apps/ai it turned out nine platform handlers used it, and
// when the connectors left too there would have been three copies. A helper
// this many callers share is part of the request vocabulary, which is what this
// package is.
func DecodeLimited(r *http.Request, dst any, max int64) error {
	if r.Body == nil {
		return io.EOF
	}
	decoder := json.NewDecoder(http.MaxBytesReader(nil, r.Body, max))
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	// Require the whole body to fit and contain exactly one JSON value.
	// LimitReader alone makes the size limit look like a successful EOF.
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		if err != nil {
			return err
		}
		return errors.New("request body must contain a single JSON value")
	}
	return nil
}
