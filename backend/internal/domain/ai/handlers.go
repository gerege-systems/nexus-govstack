/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import (
	"context"
	"net/http"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// RequestTimeout bounds one assistant request, whole: every round the model
// takes, every retry of a call, and every tool and connector it asks for.
//
// It has to end before the server's write deadline (internal/server
// writeTimeout, 40 s). An answer can be maxToolRounds model calls, each tried
// three times at a minute an attempt, with connectors in between: unbounded,
// that is minutes, and past the write deadline Go closes the connection with
// nothing written. The write deadline does not cancel the request's context
// either, so the handler went on asking the provider — and spending its tokens
// — for an answer nobody could receive. Thirty seconds leaves the handler room
// to say so instead. internal/server's timeouts test holds the two against
// each other.
//
// If answers ever need longer than this, the shape is a streamed response with
// its own write deadline, not a larger number here.
const RequestTimeout = 30 * time.Second

// Service provides the platform's AI capabilities.
type Service struct {
	db      nexus.DB
	copilot *CopilotService
	// budget is RequestTimeout when zero. A test sets it, because a test cannot
	// wait half a minute for a model that never answers.
	budget time.Duration
}

// NewService builds the AI service.
func NewService(db nexus.DB) *Service {
	return &Service{
		db:      db,
		copilot: NewCopilotService(db),
	}
}

// bounded is the request's context with the assistant's budget on it. A handler
// takes it before anything else, so reading the body spends the same budget.
func (s *Service) bounded(r *http.Request) (context.Context, context.CancelFunc) {
	budget := s.budget
	if budget <= 0 {
		budget = RequestTimeout
	}
	return context.WithTimeout(r.Context(), budget)
}

func (s *Service) HandleAISTT(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.bounded(r)
	defer cancel()
	telemetry.RecordAIRequest("stt")
	s.recordAIUse(r, "stt")
	var req struct {
		Audio Audio `json:"audio"`
	}
	if err := httpx.DecodeLimited(r, &req, 1<<20); err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid audio request")
		return
	}
	text, err := s.copilot.Transcribe(ctx, req.Audio)
	if err != nil {
		fail(ctx, w, err, "transcribe audio")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"text": text})
}

func (s *Service) HandleAITTS(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.bounded(r)
	defer cancel()
	telemetry.RecordAIRequest("tts")
	s.recordAIUse(r, "tts")
	var req struct {
		Text string `json:"text"`
	}
	if err := httpx.DecodeLimited(r, &req, 16<<10); err != nil || req.Text == "" {
		httpx.Error(w, http.StatusBadRequest, "text is required")
		return
	}
	audio, err := s.copilot.Speak(ctx, req.Text)
	if err != nil {
		fail(ctx, w, err, "speak an answer")
		return
	}
	httpx.JSON(w, http.StatusOK, audio)
}

// The assistant's shared prompts and its knowledge are the deployment's
// rather than any one workspace's, so no route here writes them. What stays
// here is the reading side: the copilot still takes the shared row first and an
// workspace's own after it.

func (s *Service) recordAIUse(r *http.Request, kind string) {
	claims, err := auth.UserFromContext(r.Context())
	if err != nil {
		return
	}
	audit.Record(r.Context(), claims.WorkspaceID, claims.UserID, "ai."+kind, kind, nil)
}
