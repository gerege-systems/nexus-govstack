/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Who somebody is, asked without asking where they work.
 *
 * This repository has made the same mistake four times. A sign-in path looks an
 * account up with `JOIN workspace.memberships`, so an account belonging to no
 * workspace matches no row — and is then treated not as a person with no
 * workspace but as a person who does not exist. What happens next depends on
 * the path: HandleLogin said "invalid email or password", the e-ID paths fell
 * through to provisioning and were refused on a private deployment, the SSO
 * path the same. Every one of them looked like a different bug.
 *
 * It is one bug, and it is a category error. Identity is answered by identity —
 * an address, a Gerege number, a provider subject. Where somebody stands is a
 * second question with exactly one answer, LandingWorkspaceFor, and joining the two
 * makes the first depend on the second.
 *
 * It is worth saying that this is not about whether a person gets a workspace of
 * their own. They do. The bug bites while they have none *yet* — the moment
 * between an administrator removing their last membership and their next
 * sign-in — and in that moment the lookup could not see them at all.
 *
 * The first three were found on production, twice by a person unable to sign
 * in. This is the test that was missing: it asserts the property directly, on
 * an account deliberately left with no membership at all.
 */

package accounts_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/accounts"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	kerneleid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid"
	"github.com/google/uuid"
)

// An account with no membership is still found by its Gerege number.
//
// Asserted through ResolveOrProvisionEIDUser rather than through the query,
// because the query was never wrong on its own terms: it found accounts that
// had a membership, which is what it asked for. What was wrong was asking.
func TestAnEIDSignInFindsAnAccountThatBelongsNowhere(t *testing.T) {
	pool := openPool(t)
	ctx := context.Background()
	h := accounts.New(pool, auth.New(auth.Deps{DB: pool}))
	// Checked before the lookups even though they do not use it, so without it
	// the branches under test are unreachable.
	t.Setenv("EID_RP_SECRET", "test-linking-key")

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	// A Gerege number nothing else in the test database carries.
	geID := int64(9_000_000_000) + int64(uuid.New().ID()%1_000_000)

	var userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name, ge_id)
		 VALUES ($1,'x',$2,$3) RETURNING id::text`,
		"nomember-"+suffix+"@example.mn", "Иргэн "+suffix, geID).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, userID) })

	// Said out loud: the whole test rests on this account belonging nowhere.
	var members int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM workspace.members WHERE user_id = $1::uuid`, userID).
		Scan(&members); err != nil {
		t.Fatal(err)
	}
	if members != 0 {
		t.Fatalf("the account under test has %d membership(s); the test proves nothing", members)
	}

	found, workspaceID, err := h.ResolveOrProvisionEIDUser(ctx, &kerneleid.EIDIdentity{
		CivilID:        "ИД" + suffix,
		RegNumber:      "ИД" + suffix,
		GeID:           geID,
		FirstName:      "Сарантуяа",
		LastName:       "Ганбат",
		VerifiedStatus: true,
	})
	if err != nil {
		// This is the production failure, in the form it arrived in: the
		// account exists, the sign-in cannot see it, and the error is about
		// opening a new one.
		t.Fatalf("an e-ID sign-in could not find an account that belongs to no workspace: %v", err)
	}
	if found != userID {
		t.Errorf("the sign-in resolved to %s, want the existing account %s — a second copy of "+
			"the same citizen was opened instead of finding them", found, userID)
	}
	// And they are put somewhere, rather than left standing in nothing.
	if workspaceID == "" {
		t.Error("the sign-in opened no workspace at all")
	}
}

// An account that merely holds `<number>@gemail.com` is not the citizen with
// that number.
//
// This test used to assert the opposite: that such an account, with no ge_id,
// was found by its address. gemail.com is a real public domain, so that lookup
// let whoever registered or was invited under the address receive the citizen's
// sign-in — and their e-ID link. Accounts this platform opened under that form
// carry ge_id and are found by it (the test above); the invented
// identity.invalid address, which nobody else can hold, is still looked up
// without a membership (geid_adoption_db_test.go).
func TestAnAddressAtTheGeregeDomainDoesNotAdoptAnAccount(t *testing.T) {
	pool := openPool(t)
	ctx := context.Background()
	h := accounts.New(pool, auth.New(auth.Deps{DB: pool}))
	t.Setenv("EID_RP_SECRET", "test-linking-key")

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	geID := int64(9_500_000_000) + int64(uuid.New().ID()%1_000_000)
	// Somebody else's account under the address the number would derive,
	// with no ge_id.
	email := accounts.GeIDEmail(geID)

	var userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1,'x',$2) RETURNING id::text`,
		email, "Бусад "+suffix).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, userID) })

	found, _, err := h.ResolveOrProvisionEIDUser(ctx, &kerneleid.EIDIdentity{
		CivilID:        "АД" + suffix,
		RegNumber:      "АД" + suffix,
		GeID:           geID,
		FirstName:      "Батаа",
		LastName:       "Дорж",
		VerifiedStatus: true,
	})
	if err == nil {
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, found) })
	}
	// Refused on a private deployment, or by the INSERT's conflict guard on a
	// public one; either way not that account.
	if found == userID {
		t.Fatalf("the citizen with Gerege number %d was signed into the account that only holds %s", geID, email)
	}
	var refused auth.SignInError
	if !errors.As(err, &refused) && !errors.Is(err, accounts.ErrEIDAddressTaken) {
		t.Fatalf("want the private-mode refusal or ErrEIDAddressTaken, got %v", err)
	}
}
