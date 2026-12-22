/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A federated Nexus provider vouches for an e-ID citizen by their Gerege
 * number. Their address here is <ge_id>@gemail.com, which no provider calls
 * verified, so without the number a private deployment refused them and a
 * public one opened them twice.
 */

package identity

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/federation"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
)

func TestAFederatedCitizenIsFoundByTheirGeregeNumber(t *testing.T) {
	server, _, pool := ssoModeServer(t, settings.AccessPrivate)
	ctx := context.Background()
	stamp := time.Now().UnixNano()
	geID := stamp%1_000_000_000 + 1_000_000_000

	seed := func(g int64) string {
		var id string
		if err := pool.QueryRow(ctx,
			`INSERT INTO registry.users (email, password_hash, name, ge_id) VALUES ($1, 'x', 'Citizen', $2) RETURNING id::text`,
			fmt.Sprintf("%d@gemail.com", g), g).Scan(&id); err != nil {
			t.Fatalf("seed the e-ID account: %v", err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, id) })
		return id
	}
	citizen := seed(geID)

	config := federation.Config{Issuer: fmt.Sprintf("https://provider-%d.example", stamp)}
	identity := &federation.Identity{
		Subject: fmt.Sprintf("subject-%d", stamp), Email: fmt.Sprintf("%d@gemail.com", geID),
		EmailVerified: false, Claims: map[string]any{"ge_id": float64(geID)},
	}
	userID, _, err := server.resolveOrProvisionSSOUser(ctx, config, identity)
	if err != nil || userID != citizen {
		t.Fatalf("resolved to %q (%v), want the citizen's account %q", userID, err, citizen)
	}
	var linked string
	if err := pool.QueryRow(ctx,
		`SELECT user_id::text FROM registry.user_sso_identities WHERE issuer = $1 AND subject = $2`,
		config.Issuer, identity.Subject).Scan(&linked); err != nil || linked != citizen {
		t.Fatalf("the identity is linked to %q (%v), want %q", linked, err, citizen)
	}

	// Another subject of the same issuer naming the same number does not take
	// over an account that issuer already reaches through its own subject.
	other := &federation.Identity{
		Subject: identity.Subject + "-other", Claims: map[string]any{"ge_id": float64(geID)},
	}
	if got, _, err := server.resolveOrProvisionSSOUser(ctx, config, other); err == nil || got == citizen {
		t.Fatalf("a second subject resolved to %q (%v); want a refusal in private mode", got, err)
	}
}

func TestClaimGeIDReadsOnlyAPositiveInteger(t *testing.T) {
	for _, c := range []struct {
		in   any
		want int64
	}{
		{float64(10000001), 10000001}, {"10000001", 10000001},
		{float64(1.5), 0}, {float64(-3), 0}, {"abc", 0}, {nil, 0}, {true, 0},
	} {
		if got := claimGeID(map[string]any{"ge_id": c.in}); got != c.want {
			t.Errorf("claimGeID(%v) = %d, want %d", c.in, got, c.want)
		}
	}
}
