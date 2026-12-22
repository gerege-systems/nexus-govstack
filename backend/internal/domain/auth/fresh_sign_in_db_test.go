/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
)

// The step-up a module asks for (nexus.FreshSignIn) is the core's own rule: a
// strong sign-in, by the person, within the window, by the database's clock.
func TestSignedInWithinIsTheCoresStepUp(t *testing.T) {
	pool := openPool(t)
	userID := seedUser(t, pool)
	sessions := auth.NewSessionStore(pool, 0)
	ctx := context.Background()

	strong, _, err := sessions.Create(ctx, userID, "", "passkey", "test-agent", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	at, fresh, err := sessions.SignedInWithin(ctx, strong, 10*time.Minute)
	if err != nil || !fresh || at.IsZero() || time.Since(at) > time.Minute {
		t.Fatalf("a passkey sign-in a moment ago: at=%v fresh=%v err=%v", at, fresh, err)
	}

	// Old: the same session, its sign-in moved back an hour.
	if _, err := pool.Exec(ctx, `UPDATE workspace.sessions SET created_at = NOW() - INTERVAL '1 hour'
	                              WHERE token_hash = $1`, auth.HashSessionToken(strong)); err != nil {
		t.Fatal(err)
	}
	if at, fresh, err := sessions.SignedInWithin(ctx, strong, 10*time.Minute); err != nil || fresh || at.IsZero() {
		t.Fatalf("an hour-old sign-in: at=%v fresh=%v err=%v", at, fresh, err)
	}

	// A refreshed device grant proves nothing about the person.
	weak, _, err := sessions.Create(ctx, userID, "", "device", "test-agent", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, fresh, err := sessions.SignedInWithin(ctx, weak, 10*time.Minute); err != nil || fresh {
		t.Fatalf("a device grant counted: fresh=%v err=%v", fresh, err)
	}

	// Nobody, and a session that ended.
	if at, fresh, err := sessions.SignedInWithin(ctx, "no-such-token", time.Hour); err != nil || fresh || !at.IsZero() {
		t.Fatalf("an unknown token: at=%v fresh=%v err=%v", at, fresh, err)
	}
	if _, err := sessions.RevokeAllForUser(ctx, userID); err != nil {
		t.Fatal(err)
	}
	if _, fresh, err := sessions.SignedInWithin(ctx, strong, 24*time.Hour); err != nil || fresh {
		t.Fatalf("a revoked session counted: fresh=%v err=%v", fresh, err)
	}

}
