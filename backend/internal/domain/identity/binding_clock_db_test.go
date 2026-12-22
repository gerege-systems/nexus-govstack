/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package identity

import (
	"context"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/federation"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// A parked identity expires on the database's clock, the one every read of the
// row compares it with. created_at defaults to NOW() in the same statement, so
// an expiry from the same clock is that instant plus bindingTTL to the
// microsecond; one computed in this process never is.
func TestAParkedIdentityExpiresOnTheDatabasesClock(t *testing.T) {
	pool := testutil.DB(t)
	ctx := context.Background()

	token, err := New(Deps{DB: pool}).startIdentityBinding(ctx, "clock-test",
		&federation.Identity{Subject: "clock-probe-" + secrethash.Hex(t.Name())[:8], Name: "Бат"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(),
			`DELETE FROM registry.identity_binding_sessions WHERE token_hash = $1`, secrethash.Hex(token))
	})
	var exact bool
	if err := pool.QueryRow(ctx,
		`SELECT expires_at = created_at + $2::interval FROM registry.identity_binding_sessions WHERE token_hash = $1`,
		secrethash.Hex(token), bindingTTL.String()).Scan(&exact); err != nil {
		t.Fatal(err)
	}
	if !exact {
		t.Error("the expiry is not the row's own created_at plus bindingTTL: it came from another clock")
	}
}
