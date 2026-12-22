/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package llm is the copilot's way to the models that are not Gemini.
//
// Two clients, because two wire formats cover the four providers an operator
// can choose besides Gemini: OpenAI's Chat Completions, which DeepSeek and
// Qwen (DashScope's compatible mode) speak too, and Anthropic's Messages.
//
// Both take and return the gemini package's Request and Response. That is the
// shape the copilot already builds — the system instruction, the turns, the
// declared functions, the calls the model makes and the results handed back —
// and translating it at the wire is a smaller change than teaching the copilot
// a second vocabulary.
//
// What is not translated is what only Gemini does here: audio in, and speech
// out. Audio is refused with ErrNoAudio before anything is sent; speech stays
// on the Gemini client, which is why that key is kept whatever is chosen.
//
// Errors follow the gemini package: ErrNotConfigured for a missing key,
// ErrUnavailable once a transient failure outlasted the retries.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/gemini"
)

// ErrNotConfigured is a provider chosen with no key for it.
var ErrNotConfigured = errors.New("llm: no API key is configured for the chosen provider")

// ErrUnavailable is a temporary failure that outlasted every retry.
var ErrUnavailable = errors.New("llm: service unavailable")

// ErrNoAudio is audio sent to a provider that is not asked for it. It wraps
// ErrNotConfigured, because that is what it is to the caller: this deployment
// has no model for the request, and the answer is the fallback, not a 4xx from
// somebody else's API about a part it did not recognise.
var ErrNoAudio = fmt.Errorf("%w: the chosen provider does not take audio", ErrNotConfigured)

// Where each provider answers.
const (
	OpenAIBase    = "https://api.openai.com/v1"
	DeepSeekBase  = "https://api.deepseek.com/v1"
	QwenBase      = "https://dashscope-intl.aliyuncs.com/compatible-mode/v1"
	AnthropicBase = "https://api.anthropic.com/v1"
	// HubAPIBase is Token Hub's OpenAI-compatible API (tokenhub.mn): what a workspace that
	// connected Token Hub is answered through, with its own key (workspace/ai, TenantAIKey).
	HubAPIBase = "https://api.tokenhub.mn/v1"
)

// The same budget as the gemini client: one attempt and two retries, 500ms
// then 1s, a minute per attempt, and a bound on what is read.
const (
	maxAttempts    = 3
	initialBackoff = 500 * time.Millisecond
	httpTimeout    = 60 * time.Second
	maxRespBytes   = 8 << 20
)

// caller is the HTTP half both clients share: a POST of JSON, retried when
// retrying could help, decoded into out.
type caller struct {
	name string // the provider, for error messages
	http *http.Client
	// sleep is replaced in tests, so a retry does not cost a second.
	sleep func(ctx context.Context, d time.Duration) error
}

func newCaller(name string) caller {
	return caller{name: name, http: &http.Client{Timeout: httpTimeout}, sleep: sleepCtx}
}

func (c caller) post(ctx context.Context, url string, header http.Header, body, out any) error {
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
		retryable, err := c.once(ctx, url, header, buf, out)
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

// once is one attempt. The key travels in header and nowhere else: no error
// below quotes the request.
func (c caller) once(ctx context.Context, url string, header http.Header, buf []byte, out any) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(buf))
	if err != nil {
		return false, fmt.Errorf("%s: build the request: %w", c.name, err)
	}
	req.Header = header.Clone()
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return false, fmt.Errorf("%s: http: %w", c.name, err)
		}
		return true, fmt.Errorf("%s: http: %w", c.name, err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if err != nil {
		return ctx.Err() == nil, fmt.Errorf("%s: read the answer: %w", c.name, err)
	}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return true, fmt.Errorf("%s: status %d: %s", c.name, resp.StatusCode, snippet(raw))
	case resp.StatusCode >= 300:
		return false, fmt.Errorf("%s: status %d: %s", c.name, resp.StatusCode, snippet(raw))
	}
	if len(raw) >= maxRespBytes {
		return false, fmt.Errorf("%s: the answer exceeded %d bytes and was truncated", c.name, maxRespBytes)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return false, fmt.Errorf("%s: decode the answer: %w", c.name, err)
	}
	return false, nil
}

// callIDs names function calls, which the gemini shape leaves unnamed and both
// wire formats require. A call gets its id when the model's turn is written,
// and the result handed back for it takes the oldest id waiting under its
// name — the order the copilot answers them in.
type callIDs struct {
	next    int
	pending map[string][]string
}

func (c *callIDs) call(name string) string {
	c.next++
	id := fmt.Sprintf("call_%d", c.next)
	if c.pending == nil {
		c.pending = map[string][]string{}
	}
	c.pending[name] = append(c.pending[name], id)
	return id
}

func (c *callIDs) result(name string) string {
	ids := c.pending[name]
	if len(ids) == 0 {
		// A result with no call before it. Still a well-formed request; the
		// provider decides what it makes of it.
		c.next++
		return fmt.Sprintf("call_%d", c.next)
	}
	c.pending[name] = ids[1:]
	return ids[0]
}

// systemText is the system instruction as one string.
func systemText(req gemini.Request) string {
	if req.SystemInstruction == nil {
		return ""
	}
	var out strings.Builder
	for _, part := range req.SystemInstruction.Parts {
		out.WriteString(part.Text)
	}
	return out.String()
}

// resultJSON is a function's result as the text both formats carry it in.
func resultJSON(response map[string]any) string {
	buf, err := json.Marshal(response)
	if err != nil {
		return `{"error":"the result could not be encoded"}`
	}
	return string(buf)
}

// answer wraps a model's parts as the one candidate the copilot reads.
func answer(parts []gemini.Part, finish string) gemini.Response {
	return gemini.Response{Candidates: []gemini.Candidate{{
		Content: gemini.Content{Role: "model", Parts: parts}, FinishReason: finish,
	}}}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if runes := []rune(s); len(runes) > 200 {
		return string(runes[:200])
	}
	return s
}
