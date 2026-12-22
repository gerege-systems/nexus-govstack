/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/gemini"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// provider plays the model: it calls erp_summary once, then answers, and
// keeps every request it was sent.
type provider struct{ got []string }

func (p *provider) GenerateContent(_ context.Context, req gemini.Request) (gemini.Response, error) {
	raw, _ := json.Marshal(req)
	p.got = append(p.got, string(raw))
	part := gemini.Part{Text: "done"}
	if len(p.got) == 1 {
		part = gemini.Part{FunctionCall: &gemini.FunctionCall{Name: "erp_summary"}}
	}
	return gemini.Response{Candidates: []gemini.Candidate{{Content: gemini.Content{Role: "model", Parts: []gemini.Part{part}}}}}, nil
}

// The canary: a workspace's record, an earlier answer and a register
// number in the question never reach the provider under blind; the person
// still reads the record.
func TestUnderBlindNoDataReachesTheModel(t *testing.T) {
	const canary = "CANARY-7f3a"
	const appID = "io.example.canary"
	t.Cleanup(func() { nexus.ProvideAssistant(appID, nil) })
	nexus.ProvideAssistant(appID, source{tools: []nexus.AssistantTool{{
		Name: "erp_summary", Description: "Totals.",
		Call: func(context.Context, string, map[string]any) (map[string]any, error) {
			return map[string]any{"customer": canary}, nil
		},
	}}})

	t.Setenv("AI_DATA_POLICY", "blind")
	t.Setenv("AI_PROVIDER", "openai")
	t.Setenv("OPENAI_API_KEY", "k")
	t.Setenv("GEMINI_MODEL", "")
	model := &provider{}
	s := &CopilotService{chat: llm.Guard(model), chatFor: [3]string{"openai", "", "k"}, appsOf: installedHere(appID)}

	resp, err := s.Query(asMember(false), CopilotRequest{
		Prompt:      "УБ99112233 хэний дугаар вэ?",
		WorkspaceID: "workspace-1",
		History:     []ChatMessage{{Role: "user", Text: "өмнөх"}, {Role: "model", Text: canary}},
	})
	if err != nil || resp.Degraded {
		t.Fatalf("Query = %+v, %v", resp, err)
	}
	for _, req := range model.got {
		for _, secret := range []string{canary, "99112233"} {
			if strings.Contains(req, secret) {
				t.Errorf("%s reached the model: %s", secret, req)
			}
		}
	}
	if len(model.got) != 1 {
		t.Errorf("the model was asked %d times; under blind the record ends the exchange", len(model.got))
	}
	if !strings.Contains(resp.Answer, canary) {
		t.Errorf("the person does not see what was found: %q", resp.Answer)
	}
}
