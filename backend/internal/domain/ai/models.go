/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import (
	"net/http"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/credentials"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
)

// Model is one a person may pick for a conversation. ID is "provider:model".
type Model struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Default  bool   `json:"default,omitempty"`
}

var providers = map[string]bool{
	settings.AIProviderGemini: true, settings.AIProviderOpenAI: true, settings.AIProviderAnthropic: true,
	settings.AIProviderDeepSeek: true, settings.AIProviderQwen: true,
}

// Models are the deployment's default model and the others its
// administrator offers (settings.AIModels), each only while its provider has
// a key. The default comes first.
func Models() []Model {
	provider := settings.Get(settings.AIProvider)
	name := llm.ChatModel(provider, settings.Get(settings.AIModel))
	if name == "" {
		name = provider
	}
	out := []Model{{ID: provider + ":" + name, Provider: provider, Name: name, Default: true}}
	seen := map[string]bool{out[0].ID: true}
	for _, entry := range strings.Split(settings.Get(settings.AIModels), ",") {
		p, m, ok := strings.Cut(strings.TrimSpace(entry), ":")
		id := p + ":" + m
		if !ok || m == "" || !providers[p] || seen[id] || credentials.Get(credentials.AIKeyFor(p)) == "" {
			continue
		}
		seen[id] = true
		out = append(out, Model{ID: id, Provider: p, Name: m})
	}
	return out
}

// offered reports whether id is one of Models, and not the default.
func offered(id string) (Model, bool) {
	for _, m := range Models() {
		if m.ID == id {
			return m, !m.Default
		}
	}
	return Model{}, false
}

// modelClient is the guarded client for a model other than the default,
// built once per model and key.
func (s *CopilotService) modelClient(m Model) generator {
	key := credentials.Get(credentials.AIKeyFor(m.Provider))
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	if s.picked == nil {
		s.picked = map[string]picked{}
	}
	if held, ok := s.picked[m.ID]; ok && held.key == key {
		return held.client
	}
	client := observe(llm.Guard(llm.Chat(m.Provider, s.base, key, m.Name)), "generate")
	s.picked[m.ID] = picked{key: key, client: client}
	return client
}

type picked struct {
	key    string
	client generator
}

// HandleModels answers GET /ai/models: the models a person may pick.
func (s *Service) HandleModels(w http.ResponseWriter, _ *http.Request) {
	httpx.JSON(w, http.StatusOK, map[string]any{"models": Models()})
}
