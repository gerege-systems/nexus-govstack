/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/gemini"
)

// What both clients promise: the copilot's request arrives in the provider's
// words, the answer comes back as gemini parts, and failures are named the way
// the gemini client names them.

type generator interface {
	GenerateContent(context.Context, gemini.Request) (gemini.Response, error)
}

// noWait makes a retry free.
func noWait(c *caller) { c.sleep = func(context.Context, time.Duration) error { return nil } }

// toolRound is the conversation after one function-calling round: the
// question, the model's call, and the result handed back.
var toolRound = gemini.Request{
	SystemInstruction: &gemini.Content{Parts: []gemini.Part{{Text: "Be brief."}}},
	Contents: []gemini.Content{
		{Role: "user", Parts: []gemini.Part{{Text: "What is new?"}}},
		{Role: "model", Parts: []gemini.Part{{FunctionCall: &gemini.FunctionCall{
			Name: "search_knowledge", Args: map[string]any{"query": "new"}}}}},
		{Role: "user", Parts: []gemini.Part{{FunctionResponse: &gemini.FunctionResponse{
			Name: "search_knowledge", Response: map[string]any{"items": []any{}}}}}},
	},
	Tools: []gemini.Tool{{FunctionDeclarations: []gemini.FunctionDeclaration{{
		Name: "search_knowledge", Description: "Search.",
		Parameters: map[string]any{"type": "object"},
	}}}},
}

// serve answers every request with answer and keeps the last body it was sent.
func serve(t *testing.T, answer any) (*httptest.Server, *map[string]any, *http.Header) {
	t.Helper()
	body, header := map[string]any{}, http.Header{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header, body = r.Header.Clone(), map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		body["path"] = r.URL.Path
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(server.Close)
	return server, &body, &header
}

func TestOpenAITranslatesAToolRoundAndReadsTheAnswer(t *testing.T) {
	server, sent, header := serve(t, map[string]any{"choices": []any{map[string]any{
		"finish_reason": "tool_calls",
		"message": map[string]any{"role": "assistant", "content": "Looking.", "tool_calls": []any{map[string]any{
			"id": "x", "type": "function",
			"function": map[string]any{"name": "search_knowledge", "arguments": `{"query":"apps"}`},
		}}},
	}}})

	resp, err := NewOpenAI(server.URL+"/", "the-key", "gpt-test").GenerateContent(context.Background(), toolRound)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if (*sent)["path"] != "/chat/completions" || header.Get("Authorization") != "Bearer the-key" {
		t.Errorf("called %v with Authorization %q", (*sent)["path"], header.Get("Authorization"))
	}
	if (*sent)["model"] != "gpt-test" {
		t.Errorf("model = %v", (*sent)["model"])
	}
	messages, _ := (*sent)["messages"].([]any)
	if len(messages) != 4 {
		t.Fatalf("sent %d messages, want system, user, assistant, tool: %v", len(messages), messages)
	}
	roles := []string{"system", "user", "assistant", "tool"}
	for i, m := range messages {
		if role := m.(map[string]any)["role"]; role != roles[i] {
			t.Errorf("message %d has role %v, want %s", i, role, roles[i])
		}
	}
	call := messages[2].(map[string]any)["tool_calls"].([]any)[0].(map[string]any)
	if id := messages[3].(map[string]any)["tool_call_id"]; id != call["id"] {
		t.Errorf("the result answers %v, the call was %v", id, call["id"])
	}
	if tools, _ := (*sent)["tools"].([]any); len(tools) != 1 {
		t.Errorf("tools = %v", (*sent)["tools"])
	}

	if resp.Text() != "Looking." {
		t.Errorf("Text() = %q", resp.Text())
	}
	calls := resp.FunctionCalls()
	if len(calls) != 1 || calls[0].Name != "search_knowledge" || calls[0].Args["query"] != "apps" {
		t.Errorf("FunctionCalls() = %v", calls)
	}
	if resp.ModelContent().Role != "model" {
		t.Errorf("ModelContent().Role = %q", resp.ModelContent().Role)
	}
}

func TestAnthropicTranslatesAToolRoundAndReadsTheAnswer(t *testing.T) {
	server, sent, header := serve(t, map[string]any{"stop_reason": "tool_use", "content": []any{
		map[string]any{"type": "text", "text": "Looking."},
		map[string]any{"type": "tool_use", "id": "toolu_1", "name": "search_knowledge", "input": map[string]any{"query": "apps"}},
	}})

	resp, err := NewAnthropic(server.URL, "the-key", "claude-test").GenerateContent(context.Background(), toolRound)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if (*sent)["path"] != "/messages" || header.Get("x-api-key") != "the-key" || header.Get("anthropic-version") != "2023-06-01" {
		t.Errorf("called %v with headers %v", (*sent)["path"], *header)
	}
	if (*sent)["system"] != "Be brief." || (*sent)["max_tokens"] == nil {
		t.Errorf("system = %v, max_tokens = %v", (*sent)["system"], (*sent)["max_tokens"])
	}
	messages, _ := (*sent)["messages"].([]any)
	if len(messages) != 3 {
		t.Fatalf("sent %d messages, want 3: %v", len(messages), messages)
	}
	use := messages[1].(map[string]any)["content"].([]any)[0].(map[string]any)
	result := messages[2].(map[string]any)["content"].([]any)[0].(map[string]any)
	if use["type"] != "tool_use" || result["type"] != "tool_result" || result["tool_use_id"] != use["id"] {
		t.Errorf("the call %v and its result %v do not pair", use, result)
	}
	tools, _ := (*sent)["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["input_schema"] == nil {
		t.Errorf("tools = %v", tools)
	}

	if resp.Text() != "Looking." {
		t.Errorf("Text() = %q", resp.Text())
	}
	calls := resp.FunctionCalls()
	if len(calls) != 1 || calls[0].Name != "search_knowledge" || calls[0].Args["query"] != "apps" {
		t.Errorf("FunctionCalls() = %v", calls)
	}
}

// clients builds both against one server, with retries made free.
func clients(url, key string) map[string]generator {
	openai, anthropic := NewOpenAI(url, key, "m"), NewAnthropic(url, key, "m")
	noWait(&openai.caller)
	noWait(&anthropic.caller)
	return map[string]generator{"openai": openai, "anthropic": anthropic}
}

func TestWithoutAKeyNothingIsSent(t *testing.T) {
	asked := false
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	t.Cleanup(server.Close)

	for name, client := range clients(server.URL, "") {
		if _, err := client.GenerateContent(context.Background(), toolRound); !errors.Is(err, ErrNotConfigured) {
			t.Errorf("%s: error is %v, want ErrNotConfigured", name, err)
		}
	}
	if asked {
		t.Error("a request was sent without a key")
	}
}

// Audio is refused before it is sent, as "not configured", which is the
// copilot's fallback rather than a provider's 400.
func TestAudioIsRefusedAsNotConfigured(t *testing.T) {
	asked := false
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	t.Cleanup(server.Close)

	spoken := gemini.Request{Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{
		{InlineData: &gemini.Blob{MimeType: "audio/webm", Data: "AAAA"}}}}}}
	for name, client := range clients(server.URL, "key") {
		_, err := client.GenerateContent(context.Background(), spoken)
		if !errors.Is(err, ErrNoAudio) || !errors.Is(err, ErrNotConfigured) {
			t.Errorf("%s: error is %v, want ErrNoAudio", name, err)
		}
	}
	if asked {
		t.Error("audio was sent")
	}
}

func TestATemporaryFailureIsRetriedAndThenNamed(t *testing.T) {
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(server.Close)

	for name, client := range clients(server.URL, "key") {
		attempts = 0
		if _, err := client.GenerateContent(context.Background(), toolRound); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: error is %v, want ErrUnavailable", name, err)
		}
		if attempts != maxAttempts {
			t.Errorf("%s: tried %d times, want %d", name, attempts, maxAttempts)
		}
	}
}

func TestARejectedKeyIsNotRetriedAndNotQuoted(t *testing.T) {
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)

	for name, client := range clients(server.URL, "sk-secret") {
		attempts = 0
		_, err := client.GenerateContent(context.Background(), toolRound)
		if err == nil || errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: a 401 was reported as %v", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "sk-secret") {
			t.Errorf("%s: the error quotes the key: %v", name, err)
		}
		if attempts != 1 {
			t.Errorf("%s: tried %d times, want 1", name, attempts)
		}
	}
}

// An OpenAI-compatible model (the deployment's own, under local) is shown a
// picture as an image_url part beside the question's text.
func TestOpenAIIsShownAPictureBesideTheText(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"a cat"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(server.Close)
	req := gemini.Request{Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{
		{Text: "what is this?"}, {InlineData: &gemini.Blob{MimeType: "image/png", Data: "iVBORw0K"}}}}}}
	out, err := NewOpenAI(server.URL, "key", "m").GenerateContent(context.Background(), req)
	if err != nil || out.Text() != "a cat" {
		t.Fatalf("answer %q (%v)", out.Text(), err)
	}
	messages, _ := body["messages"].([]any)
	last, _ := messages[len(messages)-1].(map[string]any)
	content, _ := last["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("content = %#v", last["content"])
	}
	text, _ := content[0].(map[string]any)
	image, _ := content[1].(map[string]any)
	url, _ := image["image_url"].(map[string]any)
	if text["text"] != "what is this?" || image["type"] != "image_url" || url["url"] != "data:image/png;base64,iVBORw0K" {
		t.Fatalf("content = %#v", content)
	}
}
