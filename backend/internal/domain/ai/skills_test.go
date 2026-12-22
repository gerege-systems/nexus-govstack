/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import (
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/gemini"
)

// The model is told the names and when they fit, and reads a skill's
// instructions only by asking for it.
func TestTheAssistantLoadsASkillByItsName(t *testing.T) {
	skills := []SkillCard{{Name: "ux-designer", Description: "UX help", Instructions: "Start from the user."}}
	prompt := skillsPrompt(skills)
	if !strings.Contains(prompt, "ux-designer: UX help") || strings.Contains(prompt, "Start from the user") {
		t.Fatalf("the prompt should list the skill, not its instructions: %q", prompt)
	}
	if skillsPrompt(nil) != "" {
		t.Fatal("no skills, no word about them")
	}
	got := loadSkill(skills, gemini.FunctionCall{Name: useSkill, Args: map[string]any{"name": "UX-Designer"}})
	if got["instructions"] != "Start from the user." {
		t.Fatalf("use_skill: %v", got)
	}
	if got := loadSkill(skills, gemini.FunctionCall{Name: useSkill, Args: map[string]any{"name": "seo"}}); got["error"] == nil {
		t.Fatalf("an unknown skill: %v", got)
	}
}
