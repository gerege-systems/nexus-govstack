/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import (
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/go-chi/chi/v5"
)

// Routes are AI Copilot, Speech, Translation & Forecasting, inside the
// authenticated group.
//
// The lines are as they were in service.go, one nexus.RateLimit call per route.
// Which bucket that is belongs to the platform's limiter, not to this file:
// The platform rate limiter (internal/server/app) hands out one bucket per budget, so the five share it.
func (s *Service) Routes(r chi.Router, permissions nexus.PermissionStore) {
	// The store that also says which app tools a caller holds the permission
	// for (CopilotService.callerTools). Set here, before any request is served.
	s.copilot.permissions = permissions
	r.Route("/ai", func(air chi.Router) {
		air.With(nexus.RequirePermission(permissions, "ai.read")).Get("/models", s.HandleModels)
		air.With(nexus.RequirePermission(permissions, "ai.read"), nexus.RateLimit(20, 10), nexus.QuotaGate("ai")).Post("/stt", s.HandleAISTT)
		air.With(nexus.RequirePermission(permissions, "ai.read"), nexus.RateLimit(20, 10), nexus.QuotaGate("ai")).Post("/tts", s.HandleAITTS)
	})

	// No route writes the assistant's shared prompts or its knowledge,
	// for the same reason: the model, its instructions and the corpus
	// belong to the deployment, and a workspace editing the shared
	// prompt would be editing what every other workspace is answered
	// with. A workspace's administrators write only that workspace's own
	// "workspace" row (internal/domain/chat, PUT /workspace/instructions),
	// which is added after the platform's rules and cannot replace them.
}
