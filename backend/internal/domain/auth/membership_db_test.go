/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
)

// A deactivated membership stops working on the next request, not at expiry.
func TestADeactivatedMembershipNoLongerResolves(t *testing.T) {
	pool := openPool(t)
	userID, workspaceID := seedMember(t, pool)
	store := auth.NewSessionStore(pool, 12*time.Hour)
	ctx := context.Background()
	token, _, err := store.Create(ctx, userID, workspaceID, "password", "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	deactivate(t, pool, userID, workspaceID)
	if _, err := store.Resolve(ctx, token); !errors.Is(err, auth.ErrSessionInvalid) {
		t.Fatalf("err=%v want=%v", err, auth.ErrSessionInvalid)
	}
}

func TestSwitchingIntoADeactivatedMembershipIsRefused(t *testing.T) {
	pool := openPool(t)
	userID, first := seedMember(t, pool)
	second := seedWorkspace(t, pool, userID, true)
	deactivate(t, pool, userID, second)
	store := auth.NewSessionStore(pool, 12*time.Hour)
	ctx := context.Background()
	token, _, err := store.Create(ctx, userID, first, "password", "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.SwitchWorkspace(ctx, token, second); !errors.Is(err, auth.ErrNotAMember) {
		t.Fatalf("err=%v want=%v", err, auth.ErrNotAMember)
	}
}

// The read set is re-checked on every request: a workspace that deactivated
// somebody after they ticked it drops out of what they read.
func TestADeactivatedWorkspaceDropsOutOfTheReadSet(t *testing.T) {
	pool := openPool(t)
	userID, first := seedMember(t, pool)
	second := seedWorkspace(t, pool, userID, true)
	store := auth.NewSessionStore(pool, 12*time.Hour)
	ctx := context.Background()
	token, _, err := store.Create(ctx, userID, first, "password", "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetActiveWorkspaces(ctx, token, []string{second}); err != nil {
		t.Fatal(err)
	}
	deactivate(t, pool, userID, second)
	claims, err := store.Resolve(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(claims.AllowedWorkspaceIDs, second) {
		t.Fatalf("the deactivated workspace is still readable: %v", claims.AllowedWorkspaceIDs)
	}
}

func deactivate(t *testing.T, pool *pgxpool.Pool, userID, workspaceID string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`UPDATE workspace.members SET active = false, deactivated_at = NOW()
		  WHERE user_id = $1 AND workspace_id = $2`, userID, workspaceID); err != nil {
		t.Fatal(err)
	}
}
