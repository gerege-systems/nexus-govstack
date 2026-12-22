/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * nexus.Organisations: which workspaces an app may offer to write to.
 */

package me_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/me"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

func setWorkspace(t *testing.T, pool *pgxpool.Pool, id, set string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `UPDATE registry.workspaces SET `+set+` WHERE id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
}

// Only a workspace a citizen could ask to join is findable; everything the
// directory hides stays hidden here, and a person's home is never one.
func TestFindListsOnlyOpenWorkspaces(t *testing.T) {
	pool := openPool(t)
	orgs := me.AsWorkspaces(me.New(pool))
	ctx := context.Background()

	openID, openSlug := openWorkspace(t, pool)
	got, err := orgs.Find(ctx, openSlug)
	if err != nil || got.ID != openID || got.Slug != openSlug {
		t.Fatalf("Find(open) = %+v, %v", got, err)
	}

	hidden := map[string]string{
		"suspended": "suspended_at = now()",
		"deleting":  "deletion_scheduled_at = now()",
	}
	for name, set := range hidden {
		id, slug := openWorkspace(t, pool)
		setWorkspace(t, pool, id, set)
		if _, err := orgs.Find(ctx, slug); !errors.Is(err, nexus.ErrListedWorkspaceNotFound) {
			t.Errorf("%s workspace: Find err = %v, want ErrListedWorkspaceNotFound", name, err)
		}
		if _, err := orgs.ByID(ctx, id); !errors.Is(err, nexus.ErrListedWorkspaceNotFound) {
			t.Errorf("%s workspace: ByID err = %v, want ErrListedWorkspaceNotFound", name, err)
		}
	}

	_, userID := seedUser(t, pool)
	var homeID, homeSlug string
	if err := pool.QueryRow(ctx, `INSERT INTO registry.workspaces (slug, name, type, owner_user_id)
		VALUES ('home-'||replace($1,'-',''), 'Home', 'personal', $1::uuid) RETURNING id::text, slug`, userID).Scan(&homeID, &homeSlug); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM registry.workspaces WHERE id=$1::uuid`, homeID) })
	if _, err := orgs.Find(ctx, homeSlug); !errors.Is(err, nexus.ErrListedWorkspaceNotFound) {
		t.Errorf("a home: Find err = %v", err)
	}
}

func TestSearchMatchesNameAndSlug(t *testing.T) {
	pool := openPool(t)
	orgs := me.AsWorkspaces(me.New(pool))
	ctx := context.Background()

	_, a := openWorkspace(t, pool) // name = slug
	_, b := openWorkspace(t, pool)
	closedID, closed := openWorkspace(t, pool)
	setWorkspace(t, pool, closedID, "suspended_at = now()")

	got, err := orgs.Search(ctx, a, 10)
	if err != nil || len(got) != 1 || got[0].Slug != a {
		t.Fatalf("Search(slug) = %+v, %v", got, err)
	}
	if got, _ := orgs.Search(ctx, closed, 10); len(got) != 0 {
		t.Errorf("Search found a closed workspace: %+v", got)
	}
	setWorkspace(t, pool, closedID, "name = 'Zzz Nameonly'")
	// name match: rename one open workspace.
	var id string
	_ = pool.QueryRow(ctx, `SELECT id::text FROM registry.workspaces WHERE slug=$1`, b).Scan(&id)
	setWorkspace(t, pool, id, "name = 'Qwxy Uniquename'")
	if got, _ := orgs.Search(ctx, "uniquename", 10); len(got) != 1 || got[0].Slug != b {
		t.Errorf("Search(name) = %+v", got)
	}

	// limit is clamped to 1..50: 0 and -1 mean the default, never "everything".
	for _, limit := range []int{0, -1, 1000} {
		got, err := orgs.Search(ctx, "", limit)
		if err != nil || len(got) == 0 || len(got) > 50 {
			t.Errorf("Search(limit %d) = %d rows, %v", limit, len(got), err)
		}
	}
	if got, _ := orgs.Search(ctx, "", 1); len(got) != 1 {
		t.Errorf("limit 1 returned %d", len(got))
	}
}

func TestByID(t *testing.T) {
	pool := openPool(t)
	orgs := me.AsWorkspaces(me.New(pool))
	id, slug := openWorkspace(t, pool)
	got, err := orgs.ByID(context.Background(), id)
	if err != nil || got.Slug != slug || got.ID != id {
		t.Fatalf("ByID = %+v, %v", got, err)
	}
	if _, err := orgs.ByID(context.Background(), "not-a-uuid"); !errors.Is(err, nexus.ErrListedWorkspaceNotFound) {
		t.Errorf("a bad id: err = %v", err)
	}
}
