/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package sse reads a model's answer as it is written: a POST whose response
// is a stream of Server-Sent Events, which Gemini, the OpenAI-compatible APIs
// and Anthropic all answer a streamed request with.
//
// Retrying is the caller's, and only before the first event: once a word has
// reached the person, sending the question again would say it twice.
package sse

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	// maxLine bounds one event's line; maxBytes the whole answer.
	maxLine  = 1 << 20
	maxBytes = 32 << 20
	// Timeout bounds a whole stream, which a long answer needs more of than
	// one request does. The caller's context still ends it sooner.
	Timeout = 3 * time.Minute
)

// Client is the HTTP client a stream is read with: no per-request timeout
// beyond Timeout, since an answer is still arriving.
var Client = &http.Client{Timeout: Timeout}

// Post sends body to url and hands every event to each, in order: its name
// ("" when the stream names none) and its data. started reports whether any
// event was handed over, so the caller knows whether trying again is safe;
// retryable whether it could help. The key travels in header and nowhere
// else: no error here quotes the request.
func Post(ctx context.Context, name, url string, header http.Header, body []byte,
	each func(event, data string) error) (started, retryable bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return false, false, fmt.Errorf("%s: build the request: %w", name, err)
	}
	req.Header = header.Clone()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := Client.Do(req)
	if err != nil {
		return false, ctx.Err() == nil, fmt.Errorf("%s: http: %w", name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		retry := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return false, retry, fmt.Errorf("%s: status %d: %s", name, resp.StatusCode, snippet(raw))
	}
	err = Read(io.LimitReader(resp.Body, maxBytes), func(event, data string) error {
		started = true
		return each(event, data)
	})
	if err != nil {
		return started, !started && ctx.Err() == nil, fmt.Errorf("%s: read the answer: %w", name, err)
	}
	return started, false, nil
}

// ErrStop ends a stream early without an error: each returns it once the
// answer is complete.
var ErrStop = errors.New("sse: stop")

// Read parses an event stream: "event:" names the next event, "data:" lines
// are joined with newlines, and a blank line dispatches it. Comments and
// other fields are skipped.
func Read(r io.Reader, each func(event, data string) error) error {
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 64<<10), maxLine)
	var event string
	var data []string
	dispatch := func() error {
		if len(data) == 0 {
			event = ""
			return nil
		}
		err := each(event, strings.Join(data, "\n"))
		event, data = "", nil
		return err
	}
	for scan.Scan() {
		line := scan.Text()
		switch {
		case line == "":
			if err := dispatch(); err != nil {
				if errors.Is(err, ErrStop) {
					return nil
				}
				return err
			}
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if err := scan.Err(); err != nil {
		return err
	}
	if err := dispatch(); err != nil && !errors.Is(err, ErrStop) {
		return err
	}
	return nil
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if runes := []rune(s); len(runes) > 200 {
		return string(runes[:200])
	}
	return s
}
