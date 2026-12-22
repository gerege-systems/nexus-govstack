/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A first e-ID sign-in opens the account and its e-ID link together, or neither.
 */

package accounts

import (
	"context"
	"strings"
	"testing"

	kerneleid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
	"github.com/google/uuid"
)

// The link used to be written after the commit, best effort, so an account
// could exist with nothing pointing at it — and the next sign-in opened a
// second one. Provisioning alone now leaves exactly one of each.
func TestAFirstEIDSignInOpensTheAccountAndItsLinkTogether(t *testing.T) {
	server, pool := accessModeServer(t, settings.AccessPublic)
	t.Setenv("EID_RP_SECRET", "test-linking-key")
	ctx := context.Background()

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	geID := int64(9_500_000_000) + int64(uuid.New().ID()%1_000_000)
	civil := "АП" + suffix
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE ge_id=$1`, geID) })

	identity := &kerneleid.EIDIdentity{
		CivilID: civil, RegNumber: civil, GeID: geID,
		FirstName: "Бат", LastName: "Дорж", VerifiedStatus: true,
	}
	userID, _, err := server.ResolveOrProvisionEIDUser(ctx, identity)
	if err != nil {
		t.Fatalf("provision: %v", err)
	}

	var users, links int
	var linkedTo string
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM registry.users WHERE ge_id=$1`, geID).Scan(&users); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`SELECT count(*), coalesce(max(user_id::text), '') FROM registry.user_eid_identities WHERE user_etsi=$1`,
		"PNOMN-"+civil).Scan(&links, &linkedTo); err != nil {
		t.Fatal(err)
	}
	if users != 1 || links != 1 || linkedTo != userID {
		t.Fatalf("want one account and one link to it, got users=%d links=%d linked_to=%q account=%q",
			users, links, linkedTo, userID)
	}

	// The second sign-in finds that account by its link, not a new one.
	again, _, err := server.ResolveOrProvisionEIDUser(ctx, identity)
	if err != nil || again != userID {
		t.Fatalf("the second sign-in resolved to %q (%v), want %q", again, err, userID)
	}
}

// A link that cannot be written takes the account with it. reg_number is
// varchar(32) and not a column of registry.users, so a longer one fails only
// the link — which used to leave the account behind.
func TestAFailedEIDLinkLeavesNoAccountBehind(t *testing.T) {
	server, pool := accessModeServer(t, settings.AccessPublic)
	t.Setenv("EID_RP_SECRET", "test-linking-key")
	ctx := context.Background()

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	geID := int64(9_400_000_000) + int64(uuid.New().ID()%1_000_000)
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE ge_id=$1`, geID) })

	_, _, err := server.ResolveOrProvisionEIDUser(ctx, &kerneleid.EIDIdentity{
		CivilID: "АР" + suffix, RegNumber: strings.Repeat("Р", 40), GeID: geID,
		FirstName: "Бат", LastName: "Дорж", VerifiedStatus: true,
	})
	if err == nil {
		t.Fatal("a link that could not be written still signed the citizen in")
	}
	var users int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM registry.users WHERE ge_id=$1`, geID).Scan(&users); err != nil {
		t.Fatal(err)
	}
	if users != 0 {
		t.Fatalf("the failed link left %d account(s) behind", users)
	}
}
