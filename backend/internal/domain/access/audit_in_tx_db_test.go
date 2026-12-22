/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A change to who may do what and its row on the workspace's audit trail
 * commit together or not at all. Run through the guarded pool, so the handler
 * writes as gerege_nexus_workspace under tenant_isolation — the role it writes as
 * in production — and no audit.UseDatabase: the row is the transaction's, not
 * the best-effort writer's.
 */

package access

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache"
)

func TestARoleChangeAndItsAuditRowCommitTogether(t *testing.T) {
	plain := joinPool(t)
	guarded := guardedJoinPool(t)
	ctx := context.Background()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]

	var orgID, actor string
	if err := plain.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`,
		"auditx-"+suffix).Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	// The workspace's audit rows go with it: the append-only trigger lets the
	// workspace cascade through.
	t.Cleanup(func() { _, _ = plain.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id=$1`, orgID) })
	if err := plain.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1,'x','Admin') RETURNING id::text`,
		"auditx-"+suffix+"@example.mn").Scan(&actor); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = plain.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, actor) })

	h := New(guarded, cache.NewBus(ctx, nil), auth.New(auth.Deps{DB: guarded}))
	create := func(ctx context.Context, code string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/roles", strings.NewReader(`{"code":"`+code+`","name":"Auditor"}`))
		rec := httptest.NewRecorder()
		h.HandleCreateRole(rec, req.WithContext(ctx))
		return rec
	}
	count := func(sql string, args ...any) int {
		t.Helper()
		var n int
		if err := plain.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	audited := func(code string) int {
		t.Helper()
		return count(`SELECT count(*) FROM workspace.audit_events a JOIN workspace.roles r ON r.id::text = a.details->>'resource_id'
			 WHERE a.workspace_id = $1::uuid AND a.action = 'access.role.create' AND a.user_id = $2 AND r.code = $3`,
			orgID, actor, code)
	}
	chainBreaks := func() int {
		t.Helper()
		return count(`SELECT count(*) FROM workspace.audit_chain_verify($1::uuid)`, orgID)
	}

	// The change and exactly one row for it, chained.
	if res := create(actingIn(actor, orgID, orgID), "auditor-"+suffix); res.Code != http.StatusCreated {
		t.Fatalf("creating a role answered %d: %s", res.Code, res.Body.String())
	}
	if n := audited("auditor-" + suffix); n != 1 {
		t.Fatalf("%d audit rows for the role, want 1", n)
	}
	if n := count(`SELECT count(*) FROM workspace.audit_events WHERE workspace_id = $1::uuid AND chain_seq IS NULL`, orgID); n != 0 {
		t.Fatalf("%d of the workspace's audit rows are outside the chain", n)
	}
	if n := chainBreaks(); n != 0 {
		t.Fatalf("the workspace's chain does not verify (%d break)", n)
	}

	// The row cannot be written: another transaction holds the workspace's
	// chain lock — the contention under which the best-effort writer used to
	// drop rows — and the request's deadline passes while it waits. Then the
	// role is not created either.
	blocked := "blocked-" + suffix
	holdChainLock(t, plain, orgID, func() {
		deadline, cancel := context.WithTimeout(actingIn(actor, orgID, orgID), 2*time.Second)
		defer cancel()
		if res := create(deadline, blocked); res.Code != http.StatusInternalServerError {
			t.Fatalf("creating a role whose audit row could not be written answered %d, want 500: %s", res.Code, res.Body.String())
		}
	})
	if n := count(`SELECT count(*) FROM workspace.roles WHERE workspace_id = $1::uuid AND code = $2`, orgID, blocked); n != 0 {
		t.Fatalf("the role was created without its audit row")
	}
	if n := count(`SELECT count(*) FROM workspace.access_change_events WHERE workspace_id = $1::uuid AND action = 'role.create'`, orgID); n != 1 {
		t.Fatalf("%d access-change rows, want only the first role's", n)
	}
	if n := chainBreaks(); n != 0 {
		t.Fatalf("the chain does not verify after the refused change (%d break)", n)
	}
}

// holdChainLock runs fn while another transaction holds the advisory lock the
// audit_events chain trigger takes for the workspace (00169_baseline,
// workspace.audit_events_chain).
func holdChainLock(t *testing.T, pool *pgxpool.Pool, workspaceID string, fn func()) {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('workspace.audit_events:' || $1::uuid::text, 0))`, workspaceID); err != nil {
		t.Fatalf("take the chain lock: %v", err)
	}
	fn()
}
