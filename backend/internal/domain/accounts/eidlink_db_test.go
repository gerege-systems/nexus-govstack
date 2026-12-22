/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * One e-ID is one person.
 */

package accounts_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/accounts"

	"github.com/google/uuid"

	"github.com/jackc/pgx/v5/pgxpool"

	kerneleid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
)

// Linking writes the identity and the Gerege number, and the number is the
// point: pkg/nexus.UserFeed names a person by it, so an account without one
// cannot be told anything by a supplier's module.
func TestLinkingAnEIDRecordsTheGeregeNumber(t *testing.T) {
	pool := openPool(t)
	h := handlersFor(pool)
	ctx := context.Background()
	userID := seedUser(t, pool)

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	identity := &kerneleid.EIDIdentity{
		CivilID:   "ЦТ" + suffix,
		FirstName: "Бат",
		LastName:  "Дорж",
		GeID:      770000000000 + int64(len(suffix)),
	}
	if err := h.LinkEIDIdentityStrict(ctx, userID, identity); err != nil {
		t.Fatalf("link: %v", err)
	}

	var geID *int64
	if err := pool.QueryRow(ctx, `SELECT ge_id FROM registry.users WHERE id=$1::uuid`, userID).Scan(&geID); err != nil {
		t.Fatal(err)
	}
	if geID == nil || *geID != identity.GeID {
		t.Errorf("the account's Gerege number is %v, want %d", geID, identity.GeID)
	}
	var linked bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM registry.user_eid_identities WHERE user_id=$1::uuid)`,
		userID).Scan(&linked); err != nil {
		t.Fatal(err)
	}
	if !linked {
		t.Error("the e-ID identity was not recorded")
	}
}

// A second account cannot claim the same citizen.
//
// The refusal is the unique index on person_etsi, and this asserts it arrives
// as something a screen can say rather than as a driver error. Splitting one
// person's signing history across two accounts is the failure it prevents —
// and it is the failure a profile screen invites, because that is where
// somebody would press the button twice from two accounts they hold.
func TestASecondAccountCannotClaimTheSameEID(t *testing.T) {
	pool := openPool(t)
	h := handlersFor(pool)
	ctx := context.Background()
	first, second := seedUser(t, pool), seedUser(t, pool)

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	identity := &kerneleid.EIDIdentity{CivilID: "ЦТ" + suffix, FirstName: "Бат", LastName: "Дорж"}

	if err := h.LinkEIDIdentityStrict(ctx, first, identity); err != nil {
		t.Fatalf("the first link failed: %v", err)
	}
	err := h.LinkEIDIdentityStrict(ctx, second, identity)
	if err == nil {
		t.Fatal("two accounts hold the same e-ID identity")
	}
	if !errors.Is(err, accounts.ErrEIDBelongsToSomebodyElse) {
		t.Errorf("refused for an unexpected reason: %v", err)
	}
}

// Linking twice from the same account is not a conflict — it is a refresh.
//
// Somebody who links, changes their name at the registry and links again
// should end up with what e-ID says today, not an error.
func TestRelinkingTheSameAccountRefreshesIt(t *testing.T) {
	pool := openPool(t)
	h := handlersFor(pool)
	ctx := context.Background()
	userID := seedUser(t, pool)

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	identity := &kerneleid.EIDIdentity{CivilID: "ЦТ" + suffix, FirstName: "Бат", LastName: "Дорж"}
	if err := h.LinkEIDIdentityStrict(ctx, userID, identity); err != nil {
		t.Fatal(err)
	}
	identity.FirstName = "Батбаяр"
	if err := h.LinkEIDIdentityStrict(ctx, userID, identity); err != nil {
		t.Fatalf("relinking the same account failed: %v", err)
	}

	var given string
	if err := pool.QueryRow(ctx,
		`SELECT given_name FROM registry.user_eid_identities WHERE user_id=$1::uuid`, userID).Scan(&given); err != nil {
		t.Fatal(err)
	}
	if given != "Батбаяр" {
		t.Errorf("the linked identity still says %q", given)
	}
}

// An account that is one citizen's is not made another's by a second link.
//
// The profile's link used to be a rebind: whoever approved the session became
// the account's citizen, and rememberGeID wrote their Gerege number onto it.
// This is the attack — one account, two citizens' approvals — refused with a
// reason a screen can say, and with the first citizen still on the row.
func TestLinkingCannotRebindAnAccountToAnotherCitizen(t *testing.T) {
	pool := openPool(t)
	h := handlersFor(pool)
	ctx := context.Background()
	userID := seedUser(t, pool)

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	first := &kerneleid.EIDIdentity{CivilID: "НЭГ" + suffix, RegNumber: "АА" + suffix, FirstName: "Бат", GeID: 780000000001}
	if err := h.LinkEIDIdentityStrict(ctx, userID, first); err != nil {
		t.Fatal(err)
	}
	second := &kerneleid.EIDIdentity{CivilID: "ХОЁ" + suffix, RegNumber: "ББ" + suffix, FirstName: "Дорж", GeID: 780000000002}
	err := h.LinkEIDIdentityStrict(ctx, userID, second)
	if !errors.Is(err, accounts.ErrEIDAlreadyLinkedToAnotherCitizen) {
		t.Fatalf("a second citizen's approval rebound the account: %v", err)
	}

	var civil string
	var geID *int64
	if err := pool.QueryRow(ctx,
		`SELECT i.civil_id, u.ge_id FROM registry.user_eid_identities i
		   JOIN registry.users u ON u.id = i.user_id WHERE i.user_id=$1::uuid`, userID).Scan(&civil, &geID); err != nil {
		t.Fatal(err)
	}
	if civil != first.CivilID {
		t.Errorf("the row now says %q; the first citizen was overwritten", civil)
	}
	if geID == nil || *geID != first.GeID {
		t.Errorf("the account's Gerege number is %v; the second citizen's was written", geID)
	}
}

// The same citizen, keyed differently, is still a refresh: a row written from
// the registration number on a day e-ID sent no civil id is upgraded, not
// refused, when the civil id arrives.
func TestRelinkingTheSameCitizenUnderANewKeyRefreshesIt(t *testing.T) {
	pool := openPool(t)
	h := handlersFor(pool)
	ctx := context.Background()
	userID := seedUser(t, pool)

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	byRegNumber := &kerneleid.EIDIdentity{RegNumber: "РД" + suffix, FirstName: "Бат"}
	if err := h.LinkEIDIdentityStrict(ctx, userID, byRegNumber); err != nil {
		t.Fatal(err)
	}
	withCivilID := &kerneleid.EIDIdentity{CivilID: "ИБД" + suffix, RegNumber: "РД" + suffix, FirstName: "Бат"}
	if err := h.LinkEIDIdentityStrict(ctx, userID, withCivilID); err != nil {
		t.Fatalf("the same citizen, now with a civil id, was refused: %v", err)
	}
	var civil, etsi string
	if err := pool.QueryRow(ctx,
		`SELECT civil_id, user_etsi FROM registry.user_eid_identities WHERE user_id=$1::uuid`, userID).Scan(&civil, &etsi); err != nil {
		t.Fatal(err)
	}
	if civil != withCivilID.CivilID || etsi != kerneleid.UserEtsi(withCivilID.CivilID) {
		t.Errorf("the row was not upgraded to the civil id: civil_id=%q user_etsi=%q", civil, etsi)
	}
}

// A civil id on both sides that differs is never the same citizen, whatever
// else matches — a shared registration number does not argue otherwise.
func TestADifferentCivilIDIsNeverTheSameCitizen(t *testing.T) {
	pool := openPool(t)
	h := handlersFor(pool)
	ctx := context.Background()
	userID := seedUser(t, pool)

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	first := &kerneleid.EIDIdentity{CivilID: "ЭХН" + suffix, RegNumber: "РГ" + suffix}
	if err := h.LinkEIDIdentityStrict(ctx, userID, first); err != nil {
		t.Fatal(err)
	}
	sameNumberOtherCivilID := &kerneleid.EIDIdentity{CivilID: "ӨӨР" + suffix, RegNumber: "РГ" + suffix}
	if err := h.LinkEIDIdentityStrict(ctx, userID, sameNumberOtherCivilID); !errors.Is(err, accounts.ErrEIDAlreadyLinkedToAnotherCitizen) {
		t.Fatalf("a different civil id behind the same registration number was accepted: %v", err)
	}
}

// A first e-ID sign-in opens an account with what e-ID handed over.
//
// Before this it opened one under a synthesised address and kept the citizen's
// own email and telephone number only inside the claims blob, where no screen
// and no query reaches them: somebody signing in for the first time landed on a
// profile that knew their name and nothing else they had just been asked to
// share.
func TestAFirstEIDSignInKeepsWhatEIDGave(t *testing.T) {
	pool := openPool(t)
	h := handlersFor(pool)
	ctx := context.Background()
	t.Setenv("EID_RP_SECRET", "test-linking-key")
	openPlatform(t, pool)

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	identity := &kerneleid.EIDIdentity{
		CivilID:   "ШИН" + suffix,
		FirstName: "Сарантуяа",
		LastName:  "Ганбат",
		Email:     "saran-" + suffix + "@example.mn",
		Phone:     "99112233",
	}
	userID, workspaceID, err := h.ResolveOrProvisionEIDUser(ctx, identity)
	if err != nil {
		t.Fatalf("a first e-ID sign-in did not open an account: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, userID) })

	var email, phone, name string
	if err := pool.QueryRow(ctx,
		`SELECT email, phone, name FROM registry.users WHERE id = $1::uuid`,
		userID).Scan(&email, &phone, &name); err != nil {
		t.Fatal(err)
	}
	if email != identity.Email {
		t.Errorf("the account was opened under %q, not the address e-ID gave", email)
	}
	if phone != identity.Phone {
		t.Errorf("the telephone number e-ID gave was dropped: %q", phone)
	}
	if name != "Ганбат Сарантуяа" {
		t.Errorf("the name is %q", name)
	}
	// And it lands somewhere: a first-time citizen belongs to no workspace,
	// so the workspace opened for them is their own.
	var kind string
	if err := pool.QueryRow(ctx,
		`SELECT type FROM registry.workspaces WHERE id = $1::uuid`, workspaceID).Scan(&kind); err != nil {
		t.Fatalf("a first e-ID sign-in opened a workspace that is not there: %v", err)
	}
	if kind != "personal" {
		t.Errorf("a first e-ID sign-in opened a %q workspace", kind)
	}
}

// e-ID's email opens an account; it never claims one.
//
// The address e-ID hands over is what the citizen told the civil registry, not
// proof they control that mailbox today. Matching on it would let anybody
// holding an e-ID walk into an account opened by whoever once used the same
// address — so a taken address is left with its owner and the new account gets
// the synthesised one instead.
func TestEIDsEmailNeverClaimsSomebodyElsesAccount(t *testing.T) {
	pool := openPool(t)
	h := handlersFor(pool)
	ctx := context.Background()
	t.Setenv("EID_RP_SECRET", "test-linking-key")
	openPlatform(t, pool)

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	shared := "shared-" + suffix + "@example.mn"
	var incumbent string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1,'x','Эзэн') RETURNING id::text`,
		shared).Scan(&incumbent); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, incumbent) })

	identity := &kerneleid.EIDIdentity{
		CivilID: "ДАВ" + suffix, FirstName: "Дорж", LastName: "Бат", Email: shared,
	}
	userID, _, err := h.ResolveOrProvisionEIDUser(ctx, identity)
	if err != nil {
		t.Fatalf("the sign-in failed instead of falling back: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, userID) })

	if userID == incumbent {
		t.Fatal("an e-ID sign-in took over an account that merely shared an address")
	}
	var email string
	if err := pool.QueryRow(ctx, `SELECT email FROM registry.users WHERE id=$1::uuid`, userID).Scan(&email); err != nil {
		t.Fatal(err)
	}
	if email == shared {
		t.Errorf("two accounts hold %q", shared)
	}
}

// openPlatform lets strangers in for the length of one test.
//
// Provisioning through e-ID is gated by the access mode, and the shared test
// database is private — correctly, since that is the safe default. The
// settings store is a package-level global, so this is set and put back
// rather than left; tests in this package run one at a time, which is what
// makes that safe.
func openPlatform(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	store := settings.NewStore(pool)
	settings.UseStore(store)
	t.Cleanup(func() { settings.UseStore(nil) })

	ctx := context.Background()
	if _, err := pool.Exec(ctx,
		`INSERT INTO registry.platform_settings (key, value) VALUES ($1, $2)
		 ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`,
		settings.AccessMode, settings.AccessPublic); err != nil {
		t.Fatalf("open the platform: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(),
			`DELETE FROM registry.platform_settings WHERE key = $1`, settings.AccessMode)
	})
	if err := store.Load(ctx); err != nil {
		t.Fatalf("load the settings: %v", err)
	}
}
