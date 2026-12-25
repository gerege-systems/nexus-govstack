/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/ai"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/chat"
)

// assistant lends the AI service to kept conversations (internal/domain/chat),
// which name what they need instead of importing a sibling feature.
type assistant struct{ ai *ai.Service }

func (a assistant) Answer(r *http.Request, ask chat.Ask, progress func(chat.Progress)) (chat.Reply, error) {
	req := ai.CopilotRequest{Prompt: ask.Prompt, Lang: r.URL.Query().Get("lang"), Model: ask.Model}
	for _, p := range ask.Pictures {
		req.Images = append(req.Images, ai.Audio{Mime: p.Mime, Data: p.Data})
	}
	req.History = historyOf(ask.History)
	if len(ask.Confirm) > 0 {
		var pending ai.PendingCall
		if err := json.Unmarshal(ask.Confirm, &pending); err != nil {
			return chat.Reply{}, ai.BadRequest("the confirmation is not one the assistant sent")
		}
		req.Confirm = &pending
	}
	if progress != nil {
		req.Progress = func(p ai.Progress) { progress(chat.Progress(p)) }
	}
	res, err := a.ai.Converse(r, req)
	if err != nil {
		return chat.Reply{}, err
	}
	reply := chat.Reply{Text: res.Reply, Degraded: res.Degraded, Model: res.Model}
	for _, w := range res.Widgets {
		reply.Widgets = append(reply.Widgets, chat.Widget(w))
	}
	if reply.Text == "" {
		reply.Text = res.Answer
	}
	for _, step := range res.Steps {
		reply.Tools = append(reply.Tools, step.Tool)
	}
	if res.Confirm != nil {
		encoded, err := json.Marshal(res.Confirm)
		if err != nil {
			slog.WarnContext(r.Context(), "a proposed change could not be passed on", "error", err)
		} else {
			reply.Confirm = encoded
		}
	}
	return reply, nil
}

// historyOf is a conversation's steps as the assistant takes them.
func historyOf(turns []chat.Turn) []ai.ChatMessage {
	var history []ai.ChatMessage
	for _, t := range turns {
		role := t.Role
		if role == "assistant" {
			role = "model"
		}
		history = append(history, ai.ChatMessage{Role: role, Text: t.Text, Tools: t.Tools})
	}
	return history
}

func (a assistant) Failure(ctx context.Context, err error) (int, string, string) {
	return ai.Failure(ctx, err)
}

func (a assistant) Title(ctx context.Context, question, answer string) (string, error) {
	return a.ai.Title(ctx, question, answer)
}
