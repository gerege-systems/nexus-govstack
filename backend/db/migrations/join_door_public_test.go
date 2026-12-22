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
)

// the_door_is_public, asserted as gerege_nexus_public: a team
// workspace's door — its slug and name — is readable
// before anybody signs in; a person's own home is not a workspace's door,
// and no other column of registry.workspaces is anybody's business.
func TestTheDoorIsPublicAndNothingElse(t *testing.T) {
	pool := registryPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	stamp := time.Now().UnixNano()
	org, home := fmt.Sprintf("door-org-%d", stamp), fmt.Sprintf("door-home-%d", stamp)
	var owner string
	if err := tx.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Door Person') RETURNING id::text`,
		fmt.Sprintf("door-%d@example.test", stamp)).Scan(&owner); err != nil {
		t.Fatalf("set up the person: %v", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO registry.workspaces (slug, name, type, owner_user_id)
		 VALUES ($1, 'Door Org', 'team', NULL), ($2, 'Door Home', 'personal', $3::uuid)`, org, home, owner); err != nil {
		t.Fatalf("set up the workspaces: %v", err)
	}

	if _, err := tx.Exec(ctx, `SET LOCAL ROLE gerege_nexus_public`); err != nil {
		t.Fatalf("become the public role: %v", err)
	}

	var name string
	if err := tx.QueryRow(ctx,
		`SELECT name FROM registry.workspaces WHERE slug = $1`, org).Scan(&name); err != nil {
		t.Fatalf("the public role cannot read a workspace's door: %v", err)
	}
	if name != "Door Org" {
		t.Fatalf("door = %q", name)
	}

	var homes int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM registry.workspaces WHERE slug = $1`, home).Scan(&homes); err != nil {
		t.Fatalf("count homes: %v", err)
	}
	if homes != 0 {
		t.Error("the public role reads a person's home")
	}

	if _, err := tx.Exec(ctx, `SAVEPOINT other_columns`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT created_at FROM registry.workspaces WHERE slug = $1`, org); err == nil {
		t.Error("the public role reads a column of registry.workspaces it was not granted")
	}
	if _, err := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT other_columns`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE registry.workspaces SET name = 'x' WHERE slug = $1`, org); err == nil {
		t.Error("the public role may change a workspace")
	}
}
