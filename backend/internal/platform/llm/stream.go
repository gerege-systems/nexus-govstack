/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/gemini"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/sse"
)

// Streamer is a Generator that can say its answer as it is written. text is
// called with each new piece of the answer's text, in order; the Response
// returned is the whole answer, as GenerateContent would have answered it.
type Streamer interface {
	StreamContent(ctx context.Context, req gemini.Request, text func(string)) (gemini.Response, error)
}

// Stream asks g, saying the text as it comes when g can stream, and otherwise
// all at once when the answer is in. An answer that calls tools is still said:
// a model may explain what it is about to look up.
func Stream(ctx context.Context, g Generator, req gemini.Request, text func(string)) (gemini.Response, error) {
	if s, ok := g.(Streamer); ok && text != nil {
		return s.StreamContent(ctx, req, text)
	}
	out, err := g.GenerateContent(ctx, req)
	if err == nil && text != nil {
		if t := out.Text(); t != "" {
			text(t)
		}
	}
	return out, err
}

// stream is post for an answer read as it arrives, retried like post but only
// while nothing has been said.
func (c caller) stream(ctx context.Context, url string, header http.Header, body any,
	each func(event, data string) error) error {
	buf, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("%s: encode the request: %w", c.name, err)
	}
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			if err := c.sleep(ctx, initialBackoff<<(attempt-1)); err != nil {
				return fmt.Errorf("%s: waiting to retry: %w", c.name, err)
			}
		}
		_, retryable, err := sse.Post(ctx, c.name, url, header, buf, each)
		if err == nil {
			return nil
		}
		lastErr = err
		if !retryable {
			return err
		}
	}
	return fmt.Errorf("%w: %d attempts failed: %w", ErrUnavailable, maxAttempts, lastErr)
}

// StreamContent is GenerateContent, said as it is written.
func (c *OpenAI) StreamContent(ctx context.Context, req gemini.Request, text func(string)) (gemini.Response, error) {
	if c.apiKey == "" {
		return gemini.Response{}, ErrNotConfigured
	}
	body, err := c.translate(req)
	if err != nil {
		return gemini.Response{}, err
	}
	body.Stream = true
	header := http.Header{}
	header.Set("Authorization", "Bearer "+c.apiKey)

	// Each attempt starts again: a retry happens only before anything was said.
	var said strings.Builder
	var finish string
	type pending struct{ name, args strings.Builder }
	var calls map[int]*pending
	err = c.stream(ctx, c.base+"/chat/completions", header, body, func(_, data string) error {
		if data == "[DONE]" {
			return sse.ErrStop
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    int `json:"index"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return fmt.Errorf("decode a piece of the answer: %w", err)
		}
		for _, choice := range chunk.Choices {
			if choice.Delta.Content != "" {
				said.WriteString(choice.Delta.Content)
				text(choice.Delta.Content)
			}
			for _, call := range choice.Delta.ToolCalls {
				if calls == nil {
					calls = map[int]*pending{}
				}
				p := calls[call.Index]
				if p == nil {
					p = &pending{}
					calls[call.Index] = p
				}
				p.name.WriteString(call.Function.Name)
				p.args.WriteString(call.Function.Arguments)
			}
			if choice.FinishReason != nil {
				finish = *choice.FinishReason
			}
		}
		return nil
	})
	if err != nil {
		return gemini.Response{}, err
	}
	var parts []gemini.Part
	if said.Len() > 0 {
		parts = append(parts, gemini.Part{Text: said.String()})
	}
	indexes := make([]int, 0, len(calls))
	for i := range calls {
		indexes = append(indexes, i)
	}
	sort.Ints(indexes)
	for _, i := range indexes {
		args := map[string]any{}
		_ = json.Unmarshal([]byte(calls[i].args.String()), &args)
		parts = append(parts, gemini.Part{FunctionCall: &gemini.FunctionCall{Name: calls[i].name.String(), Args: args}})
	}
	return answer(parts, finish), nil
}

// StreamContent is GenerateContent, said as it is written.
func (c *Anthropic) StreamContent(ctx context.Context, req gemini.Request, text func(string)) (gemini.Response, error) {
	if c.apiKey == "" {
		return gemini.Response{}, ErrNotConfigured
	}
	body, err := c.translate(req)
	if err != nil {
		return gemini.Response{}, err
	}
	body.Stream = true
	header := http.Header{}
	header.Set("x-api-key", c.apiKey)
	header.Set("anthropic-version", "2023-06-01")

	type block struct {
		kind, name string
		text, json strings.Builder
	}
	var blocks []*block
	var stop string
	err = c.stream(ctx, c.base+"/messages", header, body, func(_, data string) error {
		var e struct {
			Type         string `json:"type"`
			Index        int    `json:"index"`
			ContentBlock struct {
				Type string `json:"type"`
				Name string `json:"name"`
			} `json:"content_block"`
			Delta struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				PartialJSON string `json:"partial_json"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
			Error struct {
				Type string `json:"type"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			return fmt.Errorf("decode a piece of the answer: %w", err)
		}
		at := func(i int) *block {
			for len(blocks) <= i {
				blocks = append(blocks, &block{})
			}
			return blocks[i]
		}
		switch e.Type {
		case "content_block_start":
			b := at(e.Index)
			b.kind, b.name = e.ContentBlock.Type, e.ContentBlock.Name
		case "content_block_delta":
			b := at(e.Index)
			switch e.Delta.Type {
			case "text_delta":
				b.text.WriteString(e.Delta.Text)
				text(e.Delta.Text)
			case "input_json_delta":
				b.json.WriteString(e.Delta.PartialJSON)
			}
		case "message_delta":
			if e.Delta.StopReason != "" {
				stop = e.Delta.StopReason
			}
		case "message_stop":
			return sse.ErrStop
		case "error":
			// Only the kind: the message is the provider's words.
			return fmt.Errorf("the stream ended with %s", e.Error.Type)
		}
		return nil
	})
	if err != nil {
		return gemini.Response{}, err
	}
	var parts []gemini.Part
	for _, b := range blocks {
		switch b.kind {
		case "text":
			if b.text.Len() > 0 {
				parts = append(parts, gemini.Part{Text: b.text.String()})
			}
		case "tool_use":
			args := map[string]any{}
			_ = json.Unmarshal([]byte(b.json.String()), &args)
			parts = append(parts, gemini.Part{FunctionCall: &gemini.FunctionCall{Name: b.name, Args: args}})
		}
	}
	return answer(parts, stop), nil
}
