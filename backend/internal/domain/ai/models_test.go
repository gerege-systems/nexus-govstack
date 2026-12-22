/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import "testing"

// The default comes first; an offered model whose provider has no key, an
// unknown provider, a repeat and a malformed entry are left out.
func TestOnlyModelsThatCanAnswerAreOffered(t *testing.T) {
	t.Setenv("AI_PROVIDER", "openai")
	t.Setenv("AI_MODEL", "gpt-4o-mini")
	t.Setenv("OPENAI_API_KEY", "k")
	t.Setenv("ANTHROPIC_API_KEY", "k")
	t.Setenv("QWEN_API_KEY", "")
	t.Setenv("AI_MODELS", "anthropic:claude-sonnet-5-5, qwen:qwen-plus, nobody:x, openai:gpt-4o-mini, broken, openai:gpt-4.1")

	got := Models()
	want := []string{"openai:gpt-4o-mini", "anthropic:claude-sonnet-5-5", "openai:gpt-4.1"}
	if len(got) != len(want) {
		t.Fatalf("models = %+v", got)
	}
	for i, m := range got {
		if m.ID != want[i] || m.Default != (i == 0) {
			t.Fatalf("model %d = %+v, want %s", i, m, want[i])
		}
	}
	if _, ok := offered("openai:gpt-4o-mini"); ok {
		t.Error("the default is offered as a pick")
	}
	if _, ok := offered("qwen:qwen-plus"); ok {
		t.Error("a model without a key is offered")
	}
	if m, ok := offered("anthropic:claude-sonnet-5-5"); !ok || m.Provider != "anthropic" {
		t.Errorf("an offered model is refused: %+v", m)
	}
}

// A picture is refused before anything is asked when the data policy would
// send it off the platform, with a code the person can be told about.
func TestAPictureStaysUnderAPolicyThatSendsDataOut(t *testing.T) {
	t.Setenv("AI_DATA_POLICY", "blind")
	t.Setenv("AI_PROVIDER", "openai")
	t.Setenv("OPENAI_API_KEY", "k")
	_, err := NewCopilotService(nil).Query(t.Context(), CopilotRequest{Prompt: "what is this?", Images: []Audio{{Mime: "image/png", Data: "AA=="}}})
	status, code, _ := Failure(t.Context(), err)
	if status != 400 || code != CodeImagesOff {
		t.Fatalf("answered %d %s (%v)", status, code, err)
	}
}
