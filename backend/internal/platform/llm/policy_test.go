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
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/gemini"
)

// sent records what reached the provider and answers with reply.
type sent struct {
	got   []gemini.Request
	reply gemini.Response
}

func (s *sent) GenerateContent(_ context.Context, req gemini.Request) (gemini.Response, error) {
	s.got = append(s.got, req)
	return s.reply, nil
}

func ask(t *testing.T, policy string, req gemini.Request) (*sent, gemini.Response, error) {
	t.Helper()
	t.Setenv("AI_DATA_POLICY", policy)
	inner := &sent{reply: gemini.Response{Candidates: []gemini.Candidate{{Content: gemini.Content{Role: "model", Parts: []gemini.Part{{Text: "ok"}}}}}}}
	out, err := Guard(inner).GenerateContent(context.Background(), req)
	return inner, out, err
}

func user(parts ...gemini.Part) gemini.Content { return gemini.Content{Role: "user", Parts: parts} }

func result(name string) gemini.Part {
	return gemini.Part{FunctionResponse: &gemini.FunctionResponse{Name: name, Response: map[string]any{"v": "CANARY"}}}
}

// What each policy lets out, request by request.
func TestThePolicyDecidesWhatLeaves(t *testing.T) {
	question := gemini.Request{Contents: []gemini.Content{user(gemini.Part{Text: "hello"})}}
	call := gemini.Content{Role: "model", Parts: []gemini.Part{{FunctionCall: &gemini.FunctionCall{Name: "x"}}}}
	cases := []struct {
		name, policy string
		req          gemini.Request
		leaves       bool
	}{
		{"off sends nothing", "off", question, false},
		{"blind sends a question", "blind", question, true},
		{"blind keeps an app's result", "blind", gemini.Request{Contents: []gemini.Content{user(), call, user(result("erp_summary"))}}, false},
		{"blind keeps knowledge", "blind", gemini.Request{Contents: []gemini.Content{user(), call, user(result("search_knowledge"))}}, false},
		{"blind sends a skill", "blind", gemini.Request{Contents: []gemini.Content{user(), call, user(result("use_skill"))}}, true},
		{"public sends knowledge", "public", gemini.Request{Contents: []gemini.Content{user(), call, user(result("search_knowledge"))}}, true},
		{"public keeps an app's result", "public", gemini.Request{Contents: []gemini.Content{user(), call, user(result("erp_summary"))}}, false},
		{"an earlier answer stays", "blind", gemini.Request{Contents: []gemini.Content{{Role: "model", Parts: []gemini.Part{{Text: "CANARY"}}}, user(gemini.Part{Text: "and?"})}}, false},
		{"a picture stays under blind", "blind", gemini.Request{Contents: []gemini.Content{user(gemini.Part{Text: "what is this?"}, gemini.Part{InlineData: &gemini.Blob{MimeType: "image/png", Data: "AA=="}})}}, false},
		{"a picture stays under public", "public", gemini.Request{Contents: []gemini.Content{user(gemini.Part{InlineData: &gemini.Blob{MimeType: "image/jpeg", Data: "AA=="}})}}, false},
		{"voice stays", "blind", gemini.Request{Contents: []gemini.Content{user(gemini.Part{InlineData: &gemini.Blob{MimeType: "audio/wav", Data: "AA=="}})}}, false},
		{"speech stays", "public", gemini.Request{Contents: []gemini.Content{user(gemini.Part{Text: "hi"})}, GenerationConfig: &gemini.GenerationConfig{ResponseModalities: []string{"AUDIO"}}}, false},
	}
	for _, c := range cases {
		inner, _, err := ask(t, c.policy, c.req)
		if c.leaves && (err != nil || len(inner.got) != 1) {
			t.Errorf("%s: refused (%v)", c.name, err)
		}
		if !c.leaves && (len(inner.got) != 0 || !errors.Is(err, ErrRefused)) {
			t.Errorf("%s: it left (err %v)", c.name, err)
		}
	}
}

// local never asks the chosen provider; with no AI_LOCAL_BASE it asks nobody.
func TestLocalNeverAsksTheProvider(t *testing.T) {
	inner, _, err := ask(t, "local", gemini.Request{Contents: []gemini.Content{user(result("erp_summary"))}})
	if len(inner.got) != 0 || !errors.Is(err, ErrNotConfigured) {
		t.Errorf("local asked the provider %d times (err %v)", len(inner.got), err)
	}
}

// Register numbers, e-mail and long numbers leave as placeholders and come
// back as themselves, in the text and in the tool's arguments.
func TestIdentifiersAreKeptBackAndPutBack(t *testing.T) {
	q := "УБ99112233, уб99112233 ба 9911 2233, a@b.mn — 2026 онд 1 250 000 ₮"
	t.Setenv("AI_DATA_POLICY", "blind")
	inner := &sent{}
	g := Guard(inner)
	inner.reply = gemini.Response{Candidates: []gemini.Candidate{{Content: gemini.Content{Role: "model", Parts: []gemini.Part{
		{Text: "‹РД_1› ‹ИМЭЙЛ_3›"},
		{FunctionCall: &gemini.FunctionCall{Name: "find", Args: map[string]any{"q": []any{"‹ДУГААР_4›"}}}},
	}}}}}
	out, err := g.GenerateContent(context.Background(), gemini.Request{Contents: []gemini.Content{user(gemini.Part{Text: q})}})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(inner.got)
	for _, secret := range []string{"99112233", "9911 2233", "a@b.mn"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("%q left: %s", secret, raw)
		}
	}
	for _, kept := range []string{"2026", "1 250 000"} {
		if !strings.Contains(string(raw), kept) {
			t.Errorf("%q was taken out; it identifies nobody: %s", kept, raw)
		}
	}
	if got := out.Text(); got != "УБ99112233 a@b.mn" {
		t.Errorf("answer = %q", got)
	}
	if got := out.FunctionCalls()[0].Args["q"].([]any)[0]; got != "9911 2233" {
		t.Errorf("argument = %q", got)
	}
}
