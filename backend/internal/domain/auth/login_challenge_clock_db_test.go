/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

import (
	"context"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
)

// A second-factor challenge expires on the database's clock, the one
// HandleLoginSecondFactor compares it with. As for a session
// (TestASessionExpiresOnTheDatabasesClock): created_at defaults to NOW() in
// the same statement, so an expiry from the same clock is that instant plus
// the lifetime to the microsecond, and one computed in this process never is.
func TestALoginChallengeExpiresOnTheDatabasesClock(t *testing.T) {
	pool := loginTestPool(t)
	userID := lockoutUser(t, pool)
	ctx := context.Background()

	token, reported, err := openLoginChallenge(ctx, pool, userID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(),
			`DELETE FROM registry.login_challenges WHERE token_hash = $1`, secrethash.Hex(token))
	})
	var exact bool
	var stored time.Time
	if err := pool.QueryRow(ctx,
		`SELECT expires_at = created_at + $2::interval, expires_at FROM registry.login_challenges WHERE token_hash = $1`,
		secrethash.Hex(token), loginChallengeTTL.String()).Scan(&exact, &stored); err != nil {
		t.Fatal(err)
	}
	if !exact {
		t.Error("the expiry is not the row's own created_at plus the lifetime: it came from another clock")
	}
	if !reported.Equal(stored) {
		t.Errorf("the challenge was reported to expire at %v, the row holds %v", reported, stored)
	}
}
