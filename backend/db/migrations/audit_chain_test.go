/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package migrations_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// An audit row that was edited, or removed from the middle of the trail, is
// found by recomputing the chain (00117).
//
// The rows are written as the workspace role, the way a request writes them, so
// the trigger is proven to chain an INSERT that row-level security admitted —
// not only one the owner made. The tampering is done the only way it still can
// be: a superuser stepping outside the triggers.
func TestTheAuditChainFindsATamperedRow(t *testing.T) {
	pool := migrationsPool(t)
	ctx := context.Background()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var workspace string
	if err := tx.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1, 'chain') RETURNING id::text`,
		fmt.Sprintf("audit-chain-%d", time.Now().UnixNano())).Scan(&workspace); err != nil {
		t.Fatalf("set up: %v", err)
	}

	if _, err := tx.Exec(ctx, `SET LOCAL ROLE gerege_nexus_workspace`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('app.current_workspace', $1, true)`, workspace); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		if _, err := tx.Exec(ctx,
			`INSERT INTO workspace.audit_events (workspace_id, user_id, action, resource, details)
			 VALUES ($1::uuid, 'chain-test', $2, 'test', jsonb_build_object('n', $3::int, 'b', 'x'))`,
			workspace, fmt.Sprintf("chain.check.%d", i), i); err != nil {
			t.Fatalf("the workspace role could not write audit row %d: %v", i, err)
		}
	}
	if _, err := tx.Exec(ctx, `RESET ROLE`); err != nil {
		t.Fatal(err)
	}

	broken := func() (string, int64, string, bool) {
		t.Helper()
		var id, reason string
		var seq int64
		err := tx.QueryRow(ctx,
			`SELECT event_id::text, chain_seq, reason FROM workspace.audit_chain_verify($1::uuid)`, workspace).
			Scan(&id, &seq, &reason)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", 0, "", false
		}
		if err != nil {
			t.Fatalf("verify the chain: %v", err)
		}
		return id, seq, reason, true
	}

	rows, err := tx.Query(ctx,
		`SELECT chain_seq FROM workspace.audit_events WHERE workspace_id = $1::uuid ORDER BY chain_seq`, workspace)
	if err != nil {
		t.Fatal(err)
	}
	seqs, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		t.Fatal(err)
	}
	if len(seqs) != 3 || seqs[0] != 1 || seqs[2] != 3 {
		t.Fatalf("the rows were not chained 1..3: %v", seqs)
	}
	if id, seq, reason, bad := broken(); bad {
		t.Fatalf("an untouched chain reports row %s (seq %d) as broken: %s", id, seq, reason)
	}

	// Rewrite the second row's details, the edit an attacker would make.
	if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE workspace.audit_events SET details = '{"n": 2, "b": "y"}'::jsonb
		  WHERE workspace_id = $1::uuid AND chain_seq = 2`, workspace); err != nil {
		t.Fatal(err)
	}
	_, seq, reason, bad := broken()
	if !bad || seq != 2 || reason != "hash mismatch" {
		t.Fatalf("an edited row was not found: bad=%v seq=%d reason=%q", bad, seq, reason)
	}

	// Put it back, then remove it: the gap is found at the row after it.
	if _, err := tx.Exec(ctx,
		`UPDATE workspace.audit_events SET details = '{"n": 2, "b": "x"}'::jsonb
		  WHERE workspace_id = $1::uuid AND chain_seq = 2`, workspace); err != nil {
		t.Fatal(err)
	}
	if _, _, _, bad := broken(); bad {
		t.Fatal("restoring the original details did not restore the chain")
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM workspace.audit_events WHERE workspace_id = $1::uuid AND chain_seq = 2`, workspace); err != nil {
		t.Fatal(err)
	}
	_, seq, reason, bad = broken()
	if !bad || seq != 3 || reason != "sequence gap" {
		t.Fatalf("a removed row was not found: bad=%v seq=%d reason=%q", bad, seq, reason)
	}
}

// The workspace role may not run the verification: it would read the platform's
// chain, which belongs to nobody it acts for.
func TestTheWorkspaceRoleCannotVerifyTheAuditChain(t *testing.T) {
	pool := migrationsPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE gerege_nexus_workspace`); err != nil {
		t.Fatal(err)
	}
	var n int
	err = tx.QueryRow(ctx, `SELECT count(*) FROM workspace.audit_chain_verify(NULL)`).Scan(&n)
	if err == nil {
		t.Fatal("the workspace role ran workspace.audit_chain_verify")
	}
}
