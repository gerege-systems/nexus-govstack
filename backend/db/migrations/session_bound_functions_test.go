/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package migrations_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// What 00124 did: the two SECURITY DEFINER functions that cross a boundary
// believe the session's binding rather than the arguments they are handed.
//
// Every call below is made after SET LOCAL ROLE gerege_nexus_workspace with the
// GUCs dbguard sets. As the superuser TEST_DATABASE_URL connects as, the
// functions see the platform path and — deliberately — check nothing, so a test
// that skipped the role would pass with the checks deleted.

// bindSession sets what dbguard's bindStatement sets, transaction-local.
func bindSession(t *testing.T, tx pgx.Tx, workspaceID, userID string) {
	t.Helper()
	allowed := ""
	if workspaceID != "" {
		allowed = "{" + workspaceID + "}"
	}
	if _, err := tx.Exec(context.Background(),
		`SELECT set_config('app.current_workspace', $1, true), set_config('app.allowed_workspaces', $2, true),
		        set_config('app.current_user', $3, true)`, workspaceID, allowed, userID); err != nil {
		t.Fatalf("bind: %v", err)
	}
}

func twoPeople(t *testing.T, tx pgx.Tx) (string, string) {
	t.Helper()
	stamp := time.Now().UnixNano()
	var first, second string
	for i, into := range []*string{&first, &second} {
		if err := tx.QueryRow(context.Background(),
			`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Session bound') RETURNING id::text`,
			fmt.Sprintf("session-bound-%d-%d@example.test", stamp, i)).Scan(into); err != nil {
			t.Fatalf("set up: %v", err)
		}
	}
	return first, second
}

// A workspace publishes into a citizen's list in its own name or in
// nobody's; a person publishes into their own list; neither rewrites an item
// another workspace answers for.
func TestPublishUserItemWritesOnlyInTheSessionsName(t *testing.T) {
	pool := schemaPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	provider, other := twoWorkspaces(t, tx)
	citizen, staff := twoPeople(t, tx)
	ref := fmt.Sprintf("session-bound-%d", time.Now().UnixNano())

	if _, err := tx.Exec(ctx, `SET LOCAL ROLE gerege_nexus_workspace`); err != nil {
		t.Fatalf("become the workspace role: %v", err)
	}
	const publish = `SELECT registry.publish_user_item($1::uuid, $2::uuid, 'io.test.app', $3::text, 'code', 'PENDING', '')`

	// A provider's staff, acting in the provider.
	bindSession(t, tx, provider, staff)
	if !denied(t, tx, publish, citizen, other, ref+"-a") {
		t.Error("a workspace published into a citizen's list in another workspace's name")
	}
	if _, err := tx.Exec(ctx, publish, citizen, provider, ref+"-a"); err != nil {
		t.Fatalf("a workspace could not publish in its own name: %v", err)
	}
	if _, err := tx.Exec(ctx, publish, citizen, nil, ref+"-b"); err != nil {
		t.Fatalf("a workspace could not publish an item nobody has picked up: %v", err)
	}

	// The other workspace cannot take the provider's item over.
	bindSession(t, tx, other, staff)
	if !denied(t, tx, publish, citizen, other, ref+"-a") {
		t.Error("a workspace rewrote an item another workspace answers for")
	}

	// A person with no workspace writes only their own list.
	bindSession(t, tx, "", staff)
	if !denied(t, tx, publish, citizen, nil, ref+"-c") {
		t.Error("a person's session published into somebody else's list")
	}
	bindSession(t, tx, "", citizen)
	if _, err := tx.Exec(ctx, publish, citizen, other, ref+"-c"); err != nil {
		t.Fatalf("a person could not record their own request: %v", err)
	}

	// Read back as the citizen (person_isolation): the item kept its owner.
	var owner string
	if err := tx.QueryRow(ctx,
		`SELECT provider_workspace_id::text FROM registry.user_items WHERE user_id = $1::uuid AND source_ref = $2`,
		citizen, ref+"-a").Scan(&owner); err != nil {
		t.Fatalf("read the item back: %v", err)
	}
	if owner != provider {
		t.Errorf("the item is answered for by %s, want %s", owner, provider)
	}
}
