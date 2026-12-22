/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/gemini"
)

// serve answers every request with events, and counts the requests.
func serveEvents(t *testing.T, status int, events ...string) (*httptest.Server, *int) {
	t.Helper()
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if status != http.StatusOK {
			http.Error(w, `{"error":"busy"}`, status)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range events {
			_, _ = fmt.Fprint(w, e+"\n\n")
			w.(http.Flusher).Flush()
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

var hello = gemini.Request{Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{{Text: "hi"}}}}}

func collect(t *testing.T, g Generator) ([]string, gemini.Response) {
	t.Helper()
	var said []string
	out, err := Stream(context.Background(), g, hello, func(s string) { said = append(said, s) })
	if err != nil {
		t.Fatal(err)
	}
	return said, out
}

// The OpenAI format: text in pieces, a call's arguments in pieces too.
func TestAnOpenAIAnswerIsSaidAsItComes(t *testing.T) {
	srv, _ := serveEvents(t, http.StatusOK,
		`data: {"choices":[{"delta":{"content":"Hel"}}]}`,
		`data: {"choices":[{"delta":{"content":"lo"}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"find","arguments":"{\"q\":"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"x\"}"}}]},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`)
	pieces, out := collect(t, NewOpenAI(srv.URL, "k", "m"))
	if strings.Join(pieces, "|") != "Hel|lo" || out.Text() != "Hello" {
		t.Fatalf("said %q, answered %q", pieces, out.Text())
	}
	calls := out.FunctionCalls()
	if len(calls) != 1 || calls[0].Name != "find" || calls[0].Args["q"] != "x" {
		t.Fatalf("the call was not put back together: %+v", calls)
	}
}

// The Anthropic format: named events, text and tool input in blocks.
func TestAnAnthropicAnswerIsSaidAsItComes(t *testing.T) {
	srv, _ := serveEvents(t, http.StatusOK,
		"event: message_start\ndata: {\"type\":\"message_start\"}",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\"}}",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Sain \"}}",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"uu\"}}",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"tool_use\",\"name\":\"find\"}}",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"q\\\": \\\"y\\\"}\"}}",
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"}}",
		"event: message_stop\ndata: {\"type\":\"message_stop\"}")
	pieces, out := collect(t, NewAnthropic(srv.URL, "k", "m"))
	if strings.Join(pieces, "|") != "Sain |uu" || out.Text() != "Sain uu" {
		t.Fatalf("said %q, answered %q", pieces, out.Text())
	}
	if calls := out.FunctionCalls(); len(calls) != 1 || calls[0].Args["q"] != "y" {
		t.Fatalf("the call was not put back together: %+v", calls)
	}
}

// Gemini's format: every event a Response.
func TestAGeminiAnswerIsSaidAsItComes(t *testing.T) {
	srv, _ := serveEvents(t, http.StatusOK,
		`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"A"}]}}]}`,
		`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"B"}]},"finishReason":"STOP"}]}`)
	pieces, out := collect(t, gemini.NewClient(srv.URL, "k", "m"))
	if strings.Join(pieces, "|") != "A|B" || out.Text() != "AB" {
		t.Fatalf("said %q, answered %q", pieces, out.Text())
	}
}

// A refusal nothing was said for is retried, a rejected key is not.
func TestAStreamIsRetriedOnlyWhenItCouldHelp(t *testing.T) {
	busy, n := serveEvents(t, http.StatusServiceUnavailable)
	c := NewOpenAI(busy.URL, "k", "m")
	c.sleep = func(context.Context, time.Duration) error { return nil }
	if _, err := Stream(context.Background(), c, hello, func(string) {}); err == nil || *n != maxAttempts {
		t.Fatalf("a busy provider was asked %d times (%v); want %d", *n, err, maxAttempts)
	}
	refused, m := serveEvents(t, http.StatusUnauthorized)
	if _, err := Stream(context.Background(), NewOpenAI(refused.URL, "k", "m"), hello, func(string) {}); err == nil || *m != 1 {
		t.Fatalf("a refused key was asked %d times (%v); want once", *m, err)
	}
}

// pieces streams a fixed answer in the pieces given.
type inPieces []string

func (p inPieces) GenerateContent(context.Context, gemini.Request) (gemini.Response, error) {
	return answer([]gemini.Part{{Text: strings.Join(p, "")}}, "STOP"), nil
}

func (p inPieces) StreamContent(_ context.Context, req gemini.Request, text func(string)) (gemini.Response, error) {
	for _, s := range p {
		text(s)
	}
	return answer([]gemini.Part{{Text: strings.Join(p, "")}}, "STOP"), nil
}

// A redacted value comes back restored even when its placeholder arrives in
// pieces, and nothing of the placeholder is said on the way.
func TestAStreamedAnswerIsRestoredAcrossPieces(t *testing.T) {
	t.Setenv("AI_DATA_POLICY", "blind")
	req := gemini.Request{Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{{Text: "write to bat@example.mn"}}}}}
	model := inPieces{"Mail ‹ИМ", "ЭЙЛ_1", "› today"}
	var said []string
	out, err := Guard(model).(Streamer).StreamContent(context.Background(), req, func(s string) { said = append(said, s) })
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(said, "")
	if joined != "Mail bat@example.mn today" || strings.Contains(joined, "‹") || out.Text() != joined {
		t.Fatalf("said %q, answered %q", said, out.Text())
	}
}
