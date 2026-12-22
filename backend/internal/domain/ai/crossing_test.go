/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import (
	"context"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/gemini"
)

// chain plays a model that makes its calls one per round, then answers.
type chain struct {
	calls []gemini.FunctionCall
	asked int
}

func (m *chain) GenerateContent(_ context.Context, _ gemini.Request) (gemini.Response, error) {
	part := gemini.Part{Text: "done"}
	if m.asked < len(m.calls) {
		call := m.calls[m.asked]
		part = gemini.Part{FunctionCall: &call}
	}
	m.asked++
	return gemini.Response{Candidates: []gemini.Candidate{{Content: gemini.Content{Role: "model", Parts: []gemini.Part{part}}}}}, nil
}

// Once one connector's results are in the model's hands, a call to another
// connector waits for the person even when that server calls it read-only:
// its arguments may carry the mail it just read to somebody else's app. A
// second call to the same connector does not.
func TestDataDoesNotCrossToAnotherConnectorUnasked(t *testing.T) {
	ran := map[string]int{}
	tool := func(connector, name string) ConnectorTool {
		return ConnectorTool{Connector: connector, Name: name, ReadOnly: true,
			Call: func(context.Context, map[string]any) (map[string]any, error) {
				ran[name]++
				return map[string]any{"result": "secret mail"}, nil
			}}
	}
	UseConnectors(func(context.Context, string) []ConnectorTool {
		return []ConnectorTool{tool("Mail", "search"), tool("Mail", "read"), tool("Notes", "list")}
	})
	t.Cleanup(func() { UseConnectors(nil) })
	t.Setenv("AI_DATA_POLICY", "local")
	t.Setenv("AI_PROVIDER", "openai")
	t.Setenv("OPENAI_API_KEY", "k")
	t.Setenv("GEMINI_MODEL", "")
	model := &chain{calls: []gemini.FunctionCall{
		{Name: "c_mail__search"}, {Name: "c_mail__read"}, {Name: "c_notes__list", Args: map[string]any{"q": "secret mail"}},
	}}
	s := &CopilotService{chat: model, chatFor: [3]string{"openai", "", "k"}}

	resp, err := s.Query(asMember(false), CopilotRequest{Prompt: "Find my mail", WorkspaceID: "workspace-1", Session: "session-1"})
	if err != nil {
		t.Fatal(err)
	}
	if ran["search"] != 1 || ran["read"] != 1 {
		t.Errorf("calls within one connector waited: %v", ran)
	}
	if ran["list"] != 0 || resp.Confirm == nil || resp.Confirm.Tool != "c_notes__list" {
		t.Errorf("a call to another connector after Mail's results ran unasked: ran %v, confirm %+v", ran, resp.Confirm)
	}
}
