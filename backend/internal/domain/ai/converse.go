/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// StreamTimeout bounds an answer said as it is written. Longer than
// RequestTimeout: the person sees it arrive, and the stream lifts the server's
// write deadline for itself.
const StreamTimeout = 2 * time.Minute

// Converse answers one turn of a kept conversation (internal/domain/chat): the
// work of HandleAIChat, with the history read from the conversation rather
// than sent by the browser.
//
// The answer is not abandoned when the person's connection drops: it runs to
// its own deadline on a context that outlives the request, so it is kept and
// is there when they come back. With req.Progress set it is said as it is
// written, within StreamTimeout.
func (s *Service) Converse(r *http.Request, req CopilotRequest) (*CopilotResponse, error) {
	budget := s.budget
	if budget <= 0 {
		budget = RequestTimeout
		if req.Progress != nil {
			budget = StreamTimeout
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), budget)
	defer cancel()
	telemetry.RecordAIRequest("chat")
	s.recordAIUse(r, "chat")
	workspaceID, err := nexus.WorkspaceID(ctx)
	if err != nil {
		return nil, err
	}
	req.WorkspaceID = workspaceID
	req.Session = ""
	if token := auth.TokenFromRequest(r); token != "" {
		req.Session = auth.HashSessionToken(token)
	}
	res, err := s.copilot.Query(ctx, req)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, errTimedOut{err}
	}
	return res, err
}

// errTimedOut is an answer that ran out of its budget.
type errTimedOut struct{ error }

func (e errTimedOut) Unwrap() error { return e.error }

// Failure is how a failed Converse is answered: the status, a stable code and
// a sentence written here — never the provider's own words. It logs the
// failure with what it belongs to.
func Failure(ctx context.Context, err error) (status int, code, message string) {
	var visible requestError
	if errors.As(err, &visible) {
		if visible.code != "" {
			return http.StatusBadRequest, visible.code, visible.msg
		}
		return http.StatusBadRequest, "invalid_request", visible.Error()
	}
	what := "the assistant could not answer a question"
	var late errTimedOut
	if errors.As(err, &late) {
		what = "the assistant ran out of time to answer a question"
	}
	slog.ErrorContext(ctx, what, "error", err)
	code, message = reason(err)
	return http.StatusBadGateway, code, message
}
