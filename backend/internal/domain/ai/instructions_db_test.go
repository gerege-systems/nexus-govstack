/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/gemini"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// The person's own instructions reach the prompt they are answered with, after
// the platform's rules and framed as a wish; nobody else's answers carry them.
func TestThePersonsInstructionsReachTheirPrompt(t *testing.T) {
	db := testutil.DB(t)
	ctx := context.Background()
	tag := uuid.NewString()[:8]
	var workspace, user, other string
	if err := db.QueryRow(ctx, `INSERT INTO registry.workspaces (slug, name, type) VALUES ($1, $1, 'team') RETURNING id::text`, "instr-"+tag).Scan(&workspace); err != nil {
		t.Fatal(err)
	}
	for _, u := range []*string{&user, &other} {
		if err := db.QueryRow(ctx, `INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'I') RETURNING id::text`,
			"instr-"+uuid.NewString()[:8]+"@example.mn").Scan(u); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1::uuid`, workspace)
		_, _ = db.Exec(context.Background(), `DELETE FROM registry.users WHERE id::text = ANY($1)`, []string{user, other})
	})
	if _, err := db.Exec(ctx, `INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid, $2::uuid), ($1::uuid, $3::uuid)`, workspace, user, other); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO workspace.member_instructions (workspace_id, user_id, content) VALUES ($1::uuid, $2::uuid, 'Call me Bat.')`, workspace, user); err != nil {
		t.Fatal(err)
	}
	as := func(id string) string {
		wctx, pool := testutil.AsWorkspace(t, workspace, id)
		return NewCopilotService(pool).systemPrompt(nexus.WithUser(wctx, nexus.UserClaims{UserID: id, WorkspaceID: workspace}), workspace, "en")
	}
	mine := as(user)
	at := strings.Index(mine, "Call me Bat.")
	if at < 0 || !strings.Contains(mine, "<person_instructions>") || at < strings.Index(mine, "Rules you always follow") {
		t.Fatalf("the person's instructions are missing or come before the rules:\n%s", mine)
	}
	if strings.Contains(as(other), "Call me Bat.") {
		t.Fatal("a colleague is answered with someone else's instructions")
	}
}

// A workspace's own instructions are added after the rules; they never replace
// the deployment's instructions.
func TestTheWorkspacesInstructionsComeAfterTheRules(t *testing.T) {
	db := testutil.DB(t)
	ctx := context.Background()
	var workspace string
	if err := db.QueryRow(ctx, `INSERT INTO registry.workspaces (slug, name, type) VALUES ($1, $1, 'team') RETURNING id::text`, "winstr-"+uuid.NewString()[:8]).Scan(&workspace); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1::uuid`, workspace)
	})
	if _, err := db.Exec(ctx, `INSERT INTO workspace.ai_prompts (workspace_id, prompt_key, content) VALUES ($1::uuid, 'workspace', 'We sell tractors.')`, workspace); err != nil {
		t.Fatal(err)
	}
	other := uuid.NewString()
	octx, pool := testutil.AsWorkspace(t, other, uuid.NewString())
	before := NewCopilotService(pool).systemPrompt(octx, other, "en")
	wctx, pool := testutil.AsWorkspace(t, workspace, uuid.NewString())
	prompt := NewCopilotService(pool).systemPrompt(wctx, workspace, "en")
	at := strings.Index(prompt, "We sell tractors.")
	if at < strings.Index(prompt, "Rules you always follow") || !strings.HasPrefix(prompt, before[:strings.Index(before, "Rules you always follow")]) {
		t.Fatalf("the workspace's instructions are misplaced or replaced the defaults:\n%s", prompt)
	}
}

// search_my_files finds the caller's own documents and cites them; a
// colleague's and a picture are never found.
func TestTheAssistantSearchesOnlyThePersonsOwnFiles(t *testing.T) {
	db := testutil.DB(t)
	ctx := context.Background()
	tag := uuid.NewString()[:8]
	var workspace, user, colleague string
	if err := db.QueryRow(ctx, `INSERT INTO registry.workspaces (slug, name, type) VALUES ($1, $1, 'team') RETURNING id::text`, "files-"+tag).Scan(&workspace); err != nil {
		t.Fatal(err)
	}
	for _, u := range []*string{&user, &colleague} {
		if err := db.QueryRow(ctx, `INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'F') RETURNING id::text`,
			"files-"+uuid.NewString()[:8]+"@example.mn").Scan(u); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1::uuid`, workspace)
		_, _ = db.Exec(context.Background(), `DELETE FROM registry.users WHERE id::text = ANY($1)`, []string{user, colleague})
	})
	if _, err := db.Exec(ctx, `INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid, $2::uuid), ($1::uuid, $3::uuid)`, workspace, user, colleague); err != nil {
		t.Fatal(err)
	}
	attach := func(owner, name, mime, content string) string {
		var conversation, message string
		if err := db.QueryRow(ctx, `INSERT INTO workspace.conversations (workspace_id, user_id, title) VALUES ($1::uuid, $2::uuid, 't') RETURNING id::text`, workspace, owner).Scan(&conversation); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow(ctx, `INSERT INTO workspace.messages (conversation_id, workspace_id, user_id, role, content) VALUES ($1::uuid, $2::uuid, $3::uuid, 'user', 'q') RETURNING id::text`, conversation, workspace, owner).Scan(&message); err != nil {
			t.Fatal(err)
		}
		var text *string
		if content != "" {
			text = &content
		}
		if _, err := db.Exec(ctx, `INSERT INTO workspace.message_files (message_id, workspace_id, user_id, name, mime, size, data, content) VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, 1, '\x00', $6)`,
			message, workspace, owner, name, mime, text); err != nil {
			t.Fatal(err)
		}
		return conversation
	}
	mine := attach(user, "plan.md", "text/markdown", "In January we sell forty tractors and in February fifty-five tractors.")
	attach(colleague, "secret.md", "text/markdown", "The colleague's tractors are confidential.")
	attach(user, "tractor.png", "image/png", "")

	wctx, pool := testutil.AsWorkspace(t, workspace, user)
	wctx = nexus.WithUser(wctx, nexus.UserClaims{UserID: user, WorkspaceID: workspace})
	got := NewCopilotService(pool).executeTool(wctx, workspace, gemini.FunctionCall{Name: myFiles, Args: map[string]any{"query": "tractors"}})
	items, ok := asItems(got["items"])
	if !ok || len(items) != 1 {
		t.Fatalf("found %#v", got)
	}
	if items[0]["title"] != "plan.md" || items[0]["source_url"] != "/c/"+mine || !strings.Contains(fmt.Sprint(items[0]["content"]), "**tractors**") {
		t.Fatalf("item %#v", items[0])
	}
}
