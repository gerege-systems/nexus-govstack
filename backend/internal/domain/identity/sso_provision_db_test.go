/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Provisioning opens a new account for a federated identity and never hands
 * out an existing one. An address the provider did not say it verified is
 * not a claim on the account that already uses it: the person signs in, under
 * a synthetic address, and the account holding the real one is untouched.
 */

package identity

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/federation"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
)

func TestProvisioningNeverTakesOverAnAccountByItsAddress(t *testing.T) {
	server, _, pool := ssoModeServer(t, settings.AccessPublic)
	ctx := context.Background()
	stamp := time.Now().UnixNano()

	slug := fmt.Sprintf("sso-collide-%d", stamp)
	var workspaceID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`, slug).
		Scan(&workspaceID); err != nil {
		t.Fatalf("create the provisioning workspace: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1::uuid`, workspaceID)
	})

	// The account somebody already has, under the address the provider is
	// about to repeat.
	victimEmail := fmt.Sprintf("victim-%d@example.mn", stamp)
	var victimID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'The Owner') RETURNING id::text`,
		victimEmail).Scan(&victimID); err != nil {
		t.Fatalf("seed the existing account: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, victimID)
	})

	config := federation.Config{Issuer: "https://provider.example", WorkspaceSlug: slug}
	identity := &federation.Identity{
		Subject:       fmt.Sprintf("collider-%d", stamp),
		Email:         strings.ToUpper(victimEmail),
		EmailVerified: false,
		Name:          "Somebody Else",
	}

	userID, gotWorkspace, err := server.resolveOrProvisionSSOUser(ctx, config, identity)
	if err != nil {
		t.Fatalf("the new person could not sign in: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, userID)
	})
	if userID == victimID {
		t.Fatal("provisioning returned the existing account for a colliding, unverified address")
	}
	if gotWorkspace != workspaceID {
		t.Errorf("landed in %q, want the provisioning workspace %q", gotWorkspace, workspaceID)
	}

	var victimName string
	if err := pool.QueryRow(ctx,
		`SELECT name FROM registry.users WHERE id = $1::uuid`, victimID).Scan(&victimName); err != nil {
		t.Fatal(err)
	}
	if victimName != "The Owner" {
		t.Errorf("the existing account's name was overwritten: %q", victimName)
	}

	var newEmail, linkedTo string
	if err := pool.QueryRow(ctx,
		`SELECT email FROM registry.users WHERE id = $1::uuid`, userID).Scan(&newEmail); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(newEmail, "@identity.invalid") {
		t.Errorf("the new account was opened under %q, want the synthetic address", newEmail)
	}
	if err := pool.QueryRow(ctx,
		`SELECT user_id::text FROM registry.user_sso_identities WHERE issuer = $1 AND subject = $2`,
		config.Issuer, identity.Subject).Scan(&linkedTo); err != nil {
		t.Fatal(err)
	}
	if linkedTo != userID {
		t.Errorf("the provider identity is linked to %q, want the new account %q", linkedTo, userID)
	}

	// And the second sign-in finds the same new account by its subject, not
	// the existing one by the address.
	again, _, err := server.resolveOrProvisionSSOUser(ctx, config, identity)
	if err != nil || again != userID {
		t.Fatalf("the second sign-in resolved to %q (%v), want %q", again, err, userID)
	}
}
