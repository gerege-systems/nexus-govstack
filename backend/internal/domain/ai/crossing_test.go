/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import (
	"context"
	"testing"

	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/llm/gemini"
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

// What a connector returned is still in the model's hands on the next question,
// inside the earlier answer, so the rule holds for the whole conversation: a
// call to another connector waits, one to the same connector does not. Where
// the model sees no earlier answer there is nothing to carry over.
func TestDataDoesNotCrossOnALaterQuestion(t *testing.T) {
	sent := 0
	tool := func(connector string) ConnectorTool {
		return ConnectorTool{Connector: connector, Name: "search", ReadOnly: true,
			Call: func(context.Context, map[string]any) (map[string]any, error) {
				sent++
				return map[string]any{"result": "ok"}, nil
			}}
	}
	UseConnectors(func(context.Context, string) []ConnectorTool { return []ConnectorTool{tool("Mail"), tool("Notes")} })
	t.Cleanup(func() { UseConnectors(nil) })
	t.Setenv("AI_PROVIDER", "openai")
	t.Setenv("OPENAI_API_KEY", "k")
	t.Setenv("GEMINI_MODEL", "")

	for why, c := range map[string]struct {
		policy string
		tools  []string // the earlier answer's
		waits  bool
	}{
		"after another connector":            {"local", []string{"c_mail__search"}, true},
		"after a connector since removed":    {"local", []string{"c_calendar__list"}, true},
		"after the workspace's own data":     {"local", []string{"search_knowledge"}, true},
		"after the same connector":           {"local", []string{"c_notes__search"}, false},
		"after a skill and the product docs": {"local", []string{useSkill, platformDocs}, false},
		"after an answer with no tools":      {"local", nil, false},
		"where the model sees no answers":    {"blind", []string{"c_mail__search"}, false},
	} {
		t.Setenv("AI_DATA_POLICY", c.policy)
		sent = 0
		model := &chain{calls: []gemini.FunctionCall{{Name: "c_notes__search", Args: map[string]any{"q": "4711"}}}}
		s := &CopilotService{chat: model, chatFor: [3]string{"openai", "", "k"}}
		resp, err := s.Query(asMember(false), CopilotRequest{Prompt: "And in my notes?", WorkspaceID: "workspace-1", Session: "session-1",
			History: []ChatMessage{
				{Role: "user", Text: "Find it"},
				{Role: "model", Tools: c.tools}, // too old for its text to be sent
				{Role: "model", Text: "It says 4711"},
			}})
		if err != nil {
			t.Fatalf("%s: %v", why, err)
		}
		if waited := resp.Confirm != nil && sent == 0; waited != c.waits {
			t.Errorf("%s: waited for the person %v, want %v (%d calls ran)", why, waited, c.waits, sent)
		}
	}
}
