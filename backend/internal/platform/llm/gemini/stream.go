/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package gemini

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/sse"
)

// StreamContent is GenerateContent, said as it is written
// (:streamGenerateContent?alt=sse): every event is a Response holding the next
// piece. Text arrives in pieces; a function call arrives whole.
func (c *Client) StreamContent(ctx context.Context, req Request, text func(string)) (Response, error) {
	if c.apiKey == "" {
		return Response{}, ErrNotConfigured
	}
	buf, err := json.Marshal(req)
	if err != nil {
		return Response{}, fmt.Errorf("gemini: encode the request: %w", err)
	}
	header := http.Header{}
	header.Set("x-goog-api-key", c.apiKey)
	endpoint := fmt.Sprintf("%s/models/%s:streamGenerateContent?alt=sse", c.base, c.model)

	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			if err := c.sleep(ctx, initialBackoff<<(attempt-1)); err != nil {
				return Response{}, fmt.Errorf("gemini: waiting to retry: %w", err)
			}
		}
		var said strings.Builder
		var parts []Part
		finish := ""
		_, retryable, err := sse.Post(ctx, "gemini", endpoint, header, buf, func(_, data string) error {
			var chunk Response
			if err := json.Unmarshal([]byte(data), &chunk); err != nil {
				return fmt.Errorf("decode a piece of the answer: %w", err)
			}
			if len(chunk.Candidates) == 0 {
				return nil
			}
			cand := chunk.Candidates[0]
			for _, part := range cand.Content.Parts {
				switch {
				case part.FunctionCall != nil:
					parts = append(parts, part)
				case part.Text != "":
					said.WriteString(part.Text)
					text(part.Text)
				}
			}
			if cand.FinishReason != "" {
				finish = cand.FinishReason
			}
			return nil
		})
		if err == nil {
			if said.Len() > 0 {
				parts = append([]Part{{Text: said.String()}}, parts...)
			}
			return Response{Candidates: []Candidate{{Content: Content{Role: "model", Parts: parts}, FinishReason: finish}}}, nil
		}
		lastErr = err
		if !retryable {
			return Response{}, err
		}
	}
	return Response{}, fmt.Errorf("%w: %d attempts failed: %w", ErrUnavailable, maxAttempts, lastErr)
}
