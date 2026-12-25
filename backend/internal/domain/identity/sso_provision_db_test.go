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

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/federation"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/settings"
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

// Only an address the provider says it verified becomes the account's: blocks
// and invitations know a person by it. One it did not verify opens the account
// under a synthetic address, leaves the address to whoever proves it, and is
// put in place the day the provider vouches for it.
func TestAnAddressTheProviderDidNotVerifyIsNotTheAccounts(t *testing.T) {
	server, _, pool := ssoModeServer(t, settings.AccessPublic)
	ctx := context.Background()
	stamp := time.Now().UnixNano()
	config := federation.Config{Issuer: "https://provider.example"}
	signIn := func(subject, email string, verified bool) (userID, accountEmail string) {
		t.Helper()
		userID, _, err := server.resolveOrProvisionSSOUser(ctx, config, &federation.Identity{
			Subject: fmt.Sprintf("%s-%d", subject, stamp), Email: email, EmailVerified: verified, Name: "Somebody"})
		if err != nil {
			t.Fatalf("%s could not sign in: %v", subject, err)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, userID)
		})
		if err := pool.QueryRow(ctx,
			`SELECT email FROM registry.users WHERE id = $1::uuid`, userID).Scan(&accountEmail); err != nil {
			t.Fatal(err)
		}
		return userID, accountEmail
	}

	address := fmt.Sprintf("clerk-%d@agency.example", stamp)
	typed, got := signIn("typed-it", address, false)
	if !strings.HasSuffix(got, "@identity.invalid") {
		t.Errorf("an unverified address opened an account under %q, want the synthetic address", got)
	}
	owner, got := signIn("proved-it", address, true)
	if owner == typed || got != address {
		t.Errorf("the address's owner landed in %s under %q, want an account of their own under %q", owner, got, address)
	}

	later := fmt.Sprintf("later-%d@agency.example", stamp)
	before, _ := signIn("verified-later", later, false)
	after, got := signIn("verified-later", later, true)
	if after != before || got != later {
		t.Errorf("once verified, the address of %s is %q on %s, want %q", before, got, after, later)
	}
}

// The address this platform made up for an e-ID account is not the citizen's
// mailbox. Whoever a provider verifies it for gets an account of their own.
func TestAnInventedAddressLeadsNobodyToItsAccount(t *testing.T) {
	server, _, pool := ssoModeServer(t, settings.AccessPublic)
	ctx := context.Background()
	geID := time.Now().UnixNano() % 1e12
	invented := fmt.Sprintf("%d@gemail.com", geID)
	var citizenID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name, ge_id) VALUES ($1, 'x', 'Citizen', $2) RETURNING id::text`,
		invented, geID).Scan(&citizenID); err != nil {
		t.Fatalf("seed the e-ID account: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, citizenID)
	})

	userID, _, err := server.resolveOrProvisionSSOUser(ctx, federation.Config{Issuer: "https://provider.example"},
		&federation.Identity{Subject: fmt.Sprintf("mailbox-%d", geID), Email: invented, EmailVerified: true, Name: "The Mailbox"})
	if err != nil {
		t.Fatalf("the mailbox's holder could not sign in: %v", err)
	}
	if userID == citizenID {
		t.Fatal("the holder of the mailbox was signed in as the citizen")
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, userID)
	})
}
