/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import (
	"context"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/gemini"
)

// writing streams its answer in two pieces.
type writing struct{}

func (writing) GenerateContent(context.Context, gemini.Request) (gemini.Response, error) {
	return gemini.Response{Candidates: []gemini.Candidate{{Content: gemini.Content{Role: "model", Parts: []gemini.Part{{Text: "Сайн байна уу"}}}}}}, nil
}

func (w writing) StreamContent(ctx context.Context, req gemini.Request, text func(string)) (gemini.Response, error) {
	text("Сайн ")
	text("байна уу")
	return w.GenerateContent(ctx, req)
}

// With Progress set, the answer is told as the model writes it, each tool as
// it is used, and the response is still the whole answer.
func TestProgressIsToldTheAnswerAsItIsWritten(t *testing.T) {
	s := blindService(t, nil)
	s.chat = llm.Guard(writing{})
	var said []string
	resp, err := s.Query(asMember(false), CopilotRequest{Prompt: "hi", WorkspaceID: "workspace-1",
		Progress: func(p Progress) { said = append(said, p.Text) }})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(said, "|") != "Сайн |байна уу" || resp.Answer != "Сайн байна уу" {
		t.Fatalf("told %q, answered %q", said, resp.Answer)
	}

	ran := withConnectors(t)
	model := &scripted{call: gemini.FunctionCall{Name: "c_docs__search", Args: map[string]any{"to": "q"}}}
	s = blindService(t, model)
	var tools []string
	if _, err := s.Query(asMember(false), CopilotRequest{Prompt: "find", WorkspaceID: "workspace-1", Session: "s",
		Progress: func(p Progress) {
			if p.Tool != "" {
				tools = append(tools, p.Tool)
			}
		}}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(tools, ",") != "c_docs__search" || ran["search"] != 1 {
		t.Fatalf("the tool was not told as it was used: %v", tools)
	}
}
