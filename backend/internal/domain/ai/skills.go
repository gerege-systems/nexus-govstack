/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import (
	"context"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/gemini"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// SkillCard is one skill the person asking has on: the model sees the name and
// when it fits, and reads the instructions only when it calls use_skill.
type SkillCard struct {
	Name         string
	Description  string
	Instructions string
}

// useSkill is the tool that hands the model a skill's instructions.
const useSkill = "use_skill"

// skillsOf finds the skills of the person asking; nil until the server wires
// the person plane in (UseSkills), and then the assistant has none.
var skillsOf func(ctx context.Context, userID string) []SkillCard

// UseSkills tells the assistant where a person's skills are
// (internal/domain/me.Store.AssistantSkills).
func UseSkills(source func(ctx context.Context, userID string) []SkillCard) { skillsOf = source }

// callerSkills are the skills of the person behind this request.
func callerSkills(ctx context.Context) []SkillCard {
	if skillsOf == nil {
		return nil
	}
	claims, err := nexus.UserFromContext(ctx)
	if err != nil || claims.UserID == "" {
		return nil
	}
	return skillsOf(ctx, claims.UserID)
}

// skillsPrompt tells the model which skills it has and how to use them.
func skillsPrompt(skills []SkillCard) string {
	if len(skills) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nSkills: the person has taught you these. When the task matches one, call " + useSkill +
		" with its name before answering and follow what it returns. Do not mention a skill you did not use.\n")
	for _, k := range skills {
		b.WriteString("- " + k.Name + ": " + k.Description + "\n")
	}
	return b.String()
}

func skillDeclaration() gemini.FunctionDeclaration {
	return gemini.FunctionDeclaration{
		Name:        useSkill,
		Description: "Load the instructions of one of the person's skills by its name.",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{
			"name": map[string]any{"type": "string", "description": "The skill's name, exactly as listed."},
		}, "required": []string{"name"}},
	}
}

// loadSkill answers use_skill.
func loadSkill(skills []SkillCard, call gemini.FunctionCall) map[string]any {
	name, _ := call.Args["name"].(string)
	for _, k := range skills {
		if strings.EqualFold(k.Name, strings.TrimSpace(name)) {
			return map[string]any{"name": k.Name, "instructions": k.Instructions}
		}
	}
	return map[string]any{"error": "no such skill"}
}
