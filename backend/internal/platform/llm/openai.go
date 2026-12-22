/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/gemini"
)

// OpenAI is a Chat Completions client: OpenAI itself, DeepSeek and Qwen, which
// differ by base address, key and model name and by nothing this client sends.
//
//	POST {base}/chat/completions
//	Auth: Authorization: Bearer <key>
//
// Only the turns, the system instruction and the functions are translated.
// The generation config is not: the copilot sets none for chat, and what it
// sets for speech is a Gemini feature.
type OpenAI struct {
	base, apiKey, model string
	caller
}

// NewOpenAI builds a client. An empty key makes every call ErrNotConfigured.
func NewOpenAI(base, apiKey, model string) *OpenAI {
	return &OpenAI{
		base: strings.TrimRight(base, "/"), apiKey: apiKey, model: model,
		caller: newCaller("openai"),
	}
}

type openaiMessage struct {
	Role       string           `json:"role"`
	Content    *string          `json:"content"`
	ToolCalls  []openaiToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	// Parts, when set, are sent as the content instead: text and images.
	Parts []openaiPart `json:"-"`
}

// openaiPart is one piece of a message's content: text, or an image as a data URL.
type openaiPart struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	ImageURL *openaiImageURL `json:"image_url,omitempty"`
}

type openaiImageURL struct {
	URL string `json:"url"`
}

// MarshalJSON sends Parts as the content when there are any.
func (m openaiMessage) MarshalJSON() ([]byte, error) {
	type plain openaiMessage
	if len(m.Parts) == 0 {
		return json.Marshal(plain(m))
	}
	return json.Marshal(struct {
		plain
		Content []openaiPart `json:"content"`
	}{plain(m), m.Parts})
}

type openaiToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name string `json:"name"`
		// Arguments is JSON inside a string, in both directions.
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type openaiTool struct {
	Type     string                     `json:"type"`
	Function gemini.FunctionDeclaration `json:"function"`
}

type openaiRequest struct {
	Model    string          `json:"model"`
	Messages []openaiMessage `json:"messages"`
	Tools    []openaiTool    `json:"tools,omitempty"`
	Stream   bool            `json:"stream,omitempty"`
}

type openaiResponse struct {
	Choices []struct {
		Message      openaiMessage `json:"message"`
		FinishReason string        `json:"finish_reason"`
	} `json:"choices"`
}

// GenerateContent translates the request, sends it, and translates back.
func (c *OpenAI) GenerateContent(ctx context.Context, req gemini.Request) (gemini.Response, error) {
	if c.apiKey == "" {
		return gemini.Response{}, ErrNotConfigured
	}
	body, err := c.translate(req)
	if err != nil {
		return gemini.Response{}, err
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+c.apiKey)

	var out openaiResponse
	if err := c.post(ctx, c.base+"/chat/completions", header, body, &out); err != nil {
		return gemini.Response{}, err
	}
	if len(out.Choices) == 0 {
		return gemini.Response{}, nil
	}
	choice := out.Choices[0]
	var parts []gemini.Part
	if choice.Message.Content != nil && *choice.Message.Content != "" {
		parts = append(parts, gemini.Part{Text: *choice.Message.Content})
	}
	for _, call := range choice.Message.ToolCalls {
		args := map[string]any{}
		// Arguments that are not an object are dropped rather than failing the
		// answer: the function still runs, and says what it was missing.
		_ = json.Unmarshal([]byte(call.Function.Arguments), &args)
		parts = append(parts, gemini.Part{FunctionCall: &gemini.FunctionCall{Name: call.Function.Name, Args: args}})
	}
	return answer(parts, choice.FinishReason), nil
}

func (c *OpenAI) translate(req gemini.Request) (openaiRequest, error) {
	out := openaiRequest{Model: c.model}
	if system := systemText(req); system != "" {
		out.Messages = append(out.Messages, openaiMessage{Role: "system", Content: &system})
	}
	var ids callIDs
	for _, content := range req.Contents {
		role := "user"
		if content.Role == "model" {
			role = "assistant"
		}
		var text strings.Builder
		var calls []openaiToolCall
		var results []openaiMessage
		var images []openaiPart
		for _, part := range content.Parts {
			switch {
			case part.InlineData != nil && IsImage(part.InlineData.MimeType):
				images = append(images, openaiPart{Type: "image_url", ImageURL: &openaiImageURL{URL: "data:" + part.InlineData.MimeType + ";base64," + part.InlineData.Data}})
			case part.InlineData != nil:
				return openaiRequest{}, ErrNoAudio
			case part.FunctionCall != nil:
				args, _ := json.Marshal(part.FunctionCall.Args)
				call := openaiToolCall{ID: ids.call(part.FunctionCall.Name), Type: "function"}
				call.Function.Name, call.Function.Arguments = part.FunctionCall.Name, string(args)
				calls = append(calls, call)
			case part.FunctionResponse != nil:
				result := resultJSON(part.FunctionResponse.Response)
				results = append(results, openaiMessage{
					Role: "tool", Content: &result, ToolCallID: ids.result(part.FunctionResponse.Name),
				})
			default:
				text.WriteString(part.Text)
			}
		}
		// Results are messages of their own, and they answer the assistant
		// turn just before them, so they go first.
		out.Messages = append(out.Messages, results...)
		if text.Len() > 0 || len(calls) > 0 || len(images) > 0 {
			message := openaiMessage{Role: role, ToolCalls: calls}
			if text.Len() > 0 {
				s := text.String()
				message.Content = &s
			}
			if len(images) > 0 {
				message.Parts = append([]openaiPart{{Type: "text", Text: text.String()}}, images...)
			}
			out.Messages = append(out.Messages, message)
		}
	}
	for _, tool := range req.Tools {
		for _, fn := range tool.FunctionDeclarations {
			out.Tools = append(out.Tools, openaiTool{Type: "function", Function: fn})
		}
	}
	return out, nil
}
