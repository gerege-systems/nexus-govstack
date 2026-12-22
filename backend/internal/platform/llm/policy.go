/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package llm

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/gemini"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
)

// The data policy (settings.AIDataPolicy): what may leave the platform for a
// model. The provider says where a request goes; the policy says what may be
// in it, whichever provider that is.
const (
	// PolicyOff sends nothing.
	PolicyOff = "off"
	// PolicyBlind sends the question, the instructions and the tool
	// declarations. What a tool finds is shown to the person, never to the
	// model.
	PolicyBlind = "blind"
	// PolicyPublic is blind plus the platform's own public knowledge.
	PolicyPublic = "public"
	// PolicyLocal sends everything, to the deployment's own model only
	// (AI_LOCAL_BASE), never to the chosen provider.
	PolicyLocal = "local"
)

// Policies in order, strictest first. A move to the right loosens.
var Policies = []string{PolicyOff, PolicyBlind, PolicyPublic, PolicyLocal}

// ErrRefused is a request the policy does not let out. It wraps
// ErrNotConfigured: to a caller it is a deployment with no model for it, and
// the copilot answers with its degraded reply.
var ErrRefused = fmt.Errorf("%w: refused by the AI data policy", ErrNotConfigured)

// Policy is the data policy now. Anything not one of the four — a typo in the
// environment, a row from a later version — is off: in doubt, closed.
func Policy() string {
	p := settings.Get(settings.AIDataPolicy)
	if slices.Contains(Policies, p) {
		return p
	}
	return PolicyOff
}

// Sees reports whether the model may read the tool results of the policy
// now. Only local: under blind and public, what a tool finds goes to the
// person.
func Sees() bool { return Policy() == PolicyLocal }

// readable are the tool results a model may read under a policy that sends
// data out: use_skill hands it the person's own instructions written for it,
// platform_docs the product's own documentation shipped in the binary (no
// person's or workspace's data), search_knowledge under public the
// operator's public knowledge (the copilot searches only that then). Names are
// the copilot's.
var readable = map[string][]string{
	PolicyBlind:  {"use_skill", "platform_docs"},
	PolicyPublic: {"use_skill", "platform_docs", "search_knowledge"},
}

// Readable reports whether the model may read the result of tool under the
// policy now.
func Readable(tool string) bool {
	p := Policy()
	return p == PolicyLocal || slices.Contains(readable[p], tool)
}

// Guard is the one way a request reaches a model. Every caller wraps its
// client in it; it reads the policy on every call, so a change in /admin
// takes effect on the next request.
func Guard(inner Generator) Generator { return &Guarded{Inner: inner} }

// Guarded is a client behind the policy.
type Guarded struct {
	Inner Generator
}

func (g *Guarded) GenerateContent(ctx context.Context, req gemini.Request) (gemini.Response, error) {
	p := Policy()
	if p == PolicyOff || hasAudio(req) || (hasImage(req) && p != PolicyLocal) {
		// Voice is the person's own and cannot be redacted; there is no local
		// voice model. A picture cannot be redacted either: only the
		// deployment's own model is shown one.
		return gemini.Response{}, ErrRefused
	}
	if p == PolicyLocal {
		return localClient().GenerateContent(ctx, req)
	}
	if err := check(p, req); err != nil {
		return gemini.Response{}, err
	}
	r := &redactor{}
	out, err := g.Inner.GenerateContent(ctx, r.request(req))
	if err != nil {
		return out, err
	}
	return r.restore(out), nil
}

// localClient is the deployment's own model, OpenAI-compatible (vLLM, Ollama,
// llama.cpp). Its address is a deployment variable, not a setting (/admin): a
// screen that can change it can point every conversation somewhere else.
var localClient = sync.OnceValue(func() Generator {
	base := strings.TrimRight(os.Getenv("AI_LOCAL_BASE"), "/")
	if base == "" {
		return NewOpenAI("", "", "") // every call ErrNotConfigured
	}
	model := os.Getenv("AI_LOCAL_MODEL")
	if model == "" {
		model = "qwen3"
	}
	// A local server usually takes no key; the client wants one to send.
	key := os.Getenv("AI_LOCAL_KEY")
	if key == "" {
		key = "local"
	}
	return NewOpenAI(base, key, model)
})

func hasAudio(req gemini.Request) bool {
	if c := req.GenerationConfig; c != nil && slices.Contains(c.ResponseModalities, "AUDIO") {
		return true
	}
	for _, c := range req.Contents {
		for _, part := range c.Parts {
			if part.InlineData != nil && !IsImage(part.InlineData.MimeType) {
				return true
			}
		}
	}
	return false
}

// IsImage reports whether a mime type is an image a model may be shown.
func IsImage(mime string) bool { return strings.HasPrefix(mime, "image/") }

// hasImage reports whether a request carries a picture. A picture cannot be
// redacted, so it goes only to the deployment's own model (PolicyLocal).
func hasImage(req gemini.Request) bool {
	for _, c := range req.Contents {
		for _, part := range c.Parts {
			if part.InlineData != nil && IsImage(part.InlineData.MimeType) {
				return true
			}
		}
	}
	return false
}

// check refuses what blind and public do not send: a tool result the model
// may not read, and a model turn that is not this exchange's own tool call —
// the text of an earlier answer, which under these policies is what the
// platform showed the person, data included.
func check(p string, req gemini.Request) error {
	for _, c := range req.Contents {
		called := false
		for _, part := range c.Parts {
			if part.FunctionResponse != nil && !slices.Contains(readable[p], part.FunctionResponse.Name) {
				return fmt.Errorf("%w: the result of %s", ErrRefused, part.FunctionResponse.Name)
			}
			called = called || part.FunctionCall != nil
		}
		if c.Role == "model" && !called {
			return fmt.Errorf("%w: an earlier answer", ErrRefused)
		}
	}
	return nil
}

// What is taken out of every request that leaves: national register numbers,
// e-mail addresses, and runs of eight digits or more (phones, accounts,
// cards). Each becomes a placeholder, the same value the same one, and is put
// back in what the model answers.
//
// ponytail: patterns, not names. A person's name passes; matching against the
// workspace's members needs the workspace here, add it when blind is the
// everyday policy for workspaces with named records.
var (
	reRegister = regexp.MustCompile(`(?i)[А-ЯЁӨҮ]{2}[0-9]{8}`)
	reEmail    = regexp.MustCompile(`[\p{L}0-9._%+-]+@[\p{L}0-9-]+(\.[\p{L}0-9-]+)+`)
	reDigits   = regexp.MustCompile(`\+?[0-9][0-9 \-]{6,}[0-9]`)
)

type redactor struct {
	real []string // index i is placeholder i+1
	kind []string
}

func (r *redactor) placeholder(kind, value string) string {
	for i, v := range r.real {
		if v == value {
			return fmt.Sprintf("‹%s_%d›", r.kind[i], i+1)
		}
	}
	r.real = append(r.real, value)
	r.kind = append(r.kind, kind)
	return fmt.Sprintf("‹%s_%d›", kind, len(r.real))
}

func (r *redactor) text(s string) string {
	s = reRegister.ReplaceAllStringFunc(s, func(m string) string { return r.placeholder("РД", m) })
	s = reEmail.ReplaceAllStringFunc(s, func(m string) string { return r.placeholder("ИМЭЙЛ", m) })
	return reDigits.ReplaceAllStringFunc(s, func(m string) string {
		digits := 0
		for _, c := range m {
			if unicode.IsDigit(c) {
				digits++
			}
		}
		if digits < 8 {
			return m
		}
		return r.placeholder("ДУГААР", m)
	})
}

func (r *redactor) content(c gemini.Content) gemini.Content {
	parts := make([]gemini.Part, len(c.Parts))
	for i, part := range c.Parts {
		part.Text = r.text(part.Text)
		if part.FunctionCall != nil {
			call := *part.FunctionCall
			call.Args = mapStrings(call.Args, r.text)
			part.FunctionCall = &call
		}
		// A tool result the model may read is redacted like the rest.
		if part.FunctionResponse != nil {
			response := *part.FunctionResponse
			response.Response = mapStrings(response.Response, r.text)
			part.FunctionResponse = &response
		}
		parts[i] = part
	}
	return gemini.Content{Role: c.Role, Parts: parts}
}

// request is req with every text it carries redacted, req itself untouched.
func (r *redactor) request(req gemini.Request) gemini.Request {
	if req.SystemInstruction != nil {
		system := r.content(*req.SystemInstruction)
		req.SystemInstruction = &system
	}
	contents := make([]gemini.Content, len(req.Contents))
	for i, c := range req.Contents {
		contents[i] = r.content(c)
	}
	req.Contents = contents
	return req
}

func (r *redactor) back(s string) string {
	for i := len(r.real) - 1; i >= 0; i-- { // ‹…_12› before ‹…_1›
		s = strings.ReplaceAll(s, fmt.Sprintf("‹%s_%d›", r.kind[i], i+1), r.real[i])
	}
	return s
}

// restore puts the real values back in the answer: its text and the
// arguments of the tools it calls, which run here.
func (r *redactor) restore(out gemini.Response) gemini.Response {
	if len(r.real) == 0 {
		return out
	}
	for i, cand := range out.Candidates {
		parts := make([]gemini.Part, len(cand.Content.Parts))
		for j, part := range cand.Content.Parts {
			part.Text = r.back(part.Text)
			if part.FunctionCall != nil {
				call := *part.FunctionCall
				call.Args = mapStrings(call.Args, r.back)
				part.FunctionCall = &call
			}
			parts[j] = part
		}
		out.Candidates[i].Content.Parts = parts
	}
	return out
}

// mapStrings is m with f applied to every string in it, at any depth.
func mapStrings(m map[string]any, f func(string) string) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = mapValue(v, f)
	}
	return out
}

func mapValue(v any, f func(string) string) any {
	switch v := v.(type) {
	case string:
		return f(v)
	case map[string]any:
		return mapStrings(v, f)
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = mapValue(e, f)
		}
		return out
	}
	return v
}

// StreamContent is GenerateContent behind the same policy, said as it is
// written. A placeholder can arrive split across pieces, so text from an
// unclosed ‹ on is held until it closes, and every piece is said restored.
func (g *Guarded) StreamContent(ctx context.Context, req gemini.Request, text func(string)) (gemini.Response, error) {
	p := Policy()
	if p == PolicyOff || hasAudio(req) || (hasImage(req) && p != PolicyLocal) {
		return gemini.Response{}, ErrRefused
	}
	if p == PolicyLocal {
		return Stream(ctx, localClient(), req, text)
	}
	if err := check(p, req); err != nil {
		return gemini.Response{}, err
	}
	r := &redactor{}
	sent := r.request(req)
	var held strings.Builder
	say := func(piece string) {
		if len(r.real) == 0 {
			text(piece)
			return
		}
		held.WriteString(piece)
		s := held.String()
		cut := len(s)
		if open := strings.LastIndex(s, "‹"); open >= 0 && !strings.Contains(s[open:], "›") {
			cut = open
		}
		if cut > 0 {
			text(r.back(s[:cut]))
		}
		held.Reset()
		held.WriteString(s[cut:])
	}
	out, err := Stream(ctx, g.Inner, sent, say)
	if err != nil {
		return out, err
	}
	if held.Len() > 0 {
		text(r.back(held.String()))
	}
	return r.restore(out), nil
}
