/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package llm

import (
	"context"
	"net/http"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/gemini"
)

// Anthropic is a Messages API client.
//
//	POST {base}/messages
//	Auth: x-api-key: <key>, anthropic-version: 2023-06-01
type Anthropic struct {
	base, apiKey, model string
	caller
}

// anthropicMaxTokens is the answer's ceiling, which this API requires and the
// others do not. The copilot's answers are a few paragraphs; this is room for
// a long one, not a target.
const anthropicMaxTokens = 4096

// NewAnthropic builds a client. An empty key makes every call ErrNotConfigured.
func NewAnthropic(base, apiKey, model string) *Anthropic {
	return &Anthropic{
		base: strings.TrimRight(base, "/"), apiKey: apiKey, model: model,
		caller: newCaller("anthropic"),
	}
}

type anthropicBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
	// Input is any rather than a map so that an empty object is still sent:
	// omitempty drops an empty map, and tool_use requires the field.
	Input     any    `json:"input,omitempty"`
	ToolUseID string `json:"tool_use_id,omitempty"`
	Content   string `json:"content,omitempty"`
}

type anthropicMessage struct {
	Role    string           `json:"role"`
	Content []anthropicBlock `json:"content"`
}

type anthropicTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema"`
}

type anthropicRequest struct {
	Model     string             `json:"model"`
	MaxTokens int                `json:"max_tokens"`
	System    string             `json:"system,omitempty"`
	Messages  []anthropicMessage `json:"messages"`
	Tools     []anthropicTool    `json:"tools,omitempty"`
	Stream    bool               `json:"stream,omitempty"`
}

type anthropicResponse struct {
	Content    []anthropicBlock `json:"content"`
	StopReason string           `json:"stop_reason"`
}

// GenerateContent translates the request, sends it, and translates back.
func (c *Anthropic) GenerateContent(ctx context.Context, req gemini.Request) (gemini.Response, error) {
	if c.apiKey == "" {
		return gemini.Response{}, ErrNotConfigured
	}
	body, err := c.translate(req)
	if err != nil {
		return gemini.Response{}, err
	}
	header := http.Header{}
	header.Set("x-api-key", c.apiKey)
	header.Set("anthropic-version", "2023-06-01")

	var out anthropicResponse
	if err := c.post(ctx, c.base+"/messages", header, body, &out); err != nil {
		return gemini.Response{}, err
	}
	var parts []gemini.Part
	for _, block := range out.Content {
		switch block.Type {
		case "text":
			parts = append(parts, gemini.Part{Text: block.Text})
		case "tool_use":
			args, _ := block.Input.(map[string]any)
			parts = append(parts, gemini.Part{FunctionCall: &gemini.FunctionCall{Name: block.Name, Args: args}})
		}
	}
	return answer(parts, out.StopReason), nil
}

func (c *Anthropic) translate(req gemini.Request) (anthropicRequest, error) {
	out := anthropicRequest{Model: c.model, MaxTokens: anthropicMaxTokens, System: systemText(req)}
	var ids callIDs
	for _, content := range req.Contents {
		role := "user"
		if content.Role == "model" {
			role = "assistant"
		}
		var blocks []anthropicBlock
		for _, part := range content.Parts {
			switch {
			case part.InlineData != nil:
				return anthropicRequest{}, ErrNoAudio
			case part.FunctionCall != nil:
				input := part.FunctionCall.Args
				if input == nil {
					input = map[string]any{}
				}
				blocks = append(blocks, anthropicBlock{
					Type: "tool_use", ID: ids.call(part.FunctionCall.Name),
					Name: part.FunctionCall.Name, Input: input,
				})
			case part.FunctionResponse != nil:
				blocks = append(blocks, anthropicBlock{
					Type: "tool_result", ToolUseID: ids.result(part.FunctionResponse.Name),
					Content: resultJSON(part.FunctionResponse.Response),
				})
			case part.Text != "":
				// An empty text block is refused, so none is sent.
				blocks = append(blocks, anthropicBlock{Type: "text", Text: part.Text})
			}
		}
		if len(blocks) > 0 {
			out.Messages = append(out.Messages, anthropicMessage{Role: role, Content: blocks})
		}
	}
	for _, tool := range req.Tools {
		for _, fn := range tool.FunctionDeclarations {
			schema := fn.Parameters
			if schema == nil {
				schema = map[string]any{"type": "object"}
			}
			out.Tools = append(out.Tools, anthropicTool{Name: fn.Name, Description: fn.Description, InputSchema: schema})
		}
	}
	return out, nil
}
