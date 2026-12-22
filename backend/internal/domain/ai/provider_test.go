/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import (
	"context"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/gemini"
)

// The provider an administrator names is the one asked, with that provider's key,
// and switching it rebuilds the client on the next call.
func TestTheChosenProviderIsAsked(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "gemini-key")
	t.Setenv("ANTHROPIC_API_KEY", "anthropic-key")
	var s CopilotService

	t.Setenv("AI_PROVIDER", "")
	if _, ok := s.chatClient().(*observed).inner.(*llm.Guarded).Inner.(*gemini.Client); !ok || s.chatFor[2] != "gemini-key" {
		t.Errorf("with no provider set the copilot asks %T with %q", s.chatClient().(*observed).inner, s.chatFor[2])
	}

	t.Setenv("AI_PROVIDER", "anthropic")
	if _, ok := s.chatClient().(*observed).inner.(*llm.Guarded).Inner.(*llm.Anthropic); !ok || s.chatFor[2] != "anthropic-key" {
		t.Errorf("with anthropic chosen the copilot asks %T with %q", s.chatClient().(*observed).inner, s.chatFor[2])
	}

	// DeepSeek and Qwen speak OpenAI's format at their own addresses.
	for _, provider := range []string{"openai", "deepseek", "qwen"} {
		t.Setenv("AI_PROVIDER", provider)
		if _, ok := s.chatClient().(*observed).inner.(*llm.Guarded).Inner.(*llm.OpenAI); !ok {
			t.Errorf("with %s chosen the copilot asks %T", provider, s.chatClient().(*observed).inner.(*llm.Guarded).Inner)
		}
	}
}

// A provider with no key answers with the fallback, not an error.
func TestAChosenProviderWithNoKeyFallsBack(t *testing.T) {
	t.Setenv("AI_PROVIDER", "openai")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "gemini-key")

	resp, err := NewCopilotService(nil).Query(context.Background(), CopilotRequest{Prompt: "hi"})
	if err != nil || !resp.Degraded {
		t.Errorf("Query = %v, %v; want the degraded answer", resp, err)
	}
}

// GEMINI_MODEL is set on every deployment, so it reaches ai.model whichever
// provider is chosen; only Gemini may be asked for it.
func TestAGeminiModelNameIsNotSentElsewhere(t *testing.T) {
	cases := []struct{ provider, model, want string }{
		{"gemini", "", ""},
		{"gemini", "gemini-2.5-pro", "gemini-2.5-pro"},
		{"openai", "gemini-2.5-flash", "gpt-4o-mini"},
		{"openai", "", "gpt-4o-mini"},
		{"openai", "gpt-4.1", "gpt-4.1"},
		{"anthropic", "", "claude-sonnet-5-5"},
		{"deepseek", "", "deepseek-chat"},
		{"qwen", "gemini-2.5-flash", "qwen-plus"},
	}
	for _, c := range cases {
		if got := llm.ChatModel(c.provider, c.model); got != c.want {
			t.Errorf("llm.ChatModel(%q, %q) = %q, want %q", c.provider, c.model, got, c.want)
		}
	}
}
