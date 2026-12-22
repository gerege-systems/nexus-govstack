/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The Gerege domain is a public one: an address there is not proof of anything.
 */

package accounts

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"

	kerneleid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
	"github.com/google/uuid"
)

// On a public deployment a first e-ID sign-in reaches the INSERT, and its
// ON CONFLICT(email) arm used to adopt whatever row held the address. A real
// account at `<number>@gemail.com` must not become the citizen's.
func TestProvisioningDoesNotAdoptAnotherAccountsAddress(t *testing.T) {
	server, pool := accessModeServer(t, settings.AccessPublic)
	t.Setenv("EID_RP_SECRET", "test-linking-key")
	ctx := context.Background()

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	geID := int64(9_600_000_000) + int64(uuid.New().ID()%1_000_000)
	var otherID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1,'x','Бусад') RETURNING id::text`,
		GeIDEmail(geID)).Scan(&otherID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, otherID) })

	found, _, err := server.ResolveOrProvisionEIDUser(ctx, &kerneleid.EIDIdentity{
		CivilID: "АЖ" + suffix, RegNumber: "АЖ" + suffix, GeID: geID,
		FirstName: "Бат", LastName: "Дорж", VerifiedStatus: true,
	})
	if err == nil {
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, found) })
	}
	if found == otherID {
		t.Fatal("provisioning adopted an account that only shared the derived address")
	}
	// Refused by the conflict guard, and not by anything else that could
	// leave found empty.
	if !errors.Is(err, ErrEIDAddressTaken) {
		t.Fatalf("want ErrEIDAddressTaken, got %v", err)
	}
	var name string
	var stored *int64
	if err := pool.QueryRow(ctx,
		`SELECT name, ge_id FROM registry.users WHERE id=$1::uuid`, otherID).Scan(&name, &stored); err != nil {
		t.Fatal(err)
	}
	if name != "Бусад" || stored != nil {
		t.Fatalf("the other account was written to: name=%q ge_id=%v", name, stored)
	}
}

// The invented identity.invalid address is still how an account opened before
// the Gerege number existed is found — with no membership, as the address
// lookup's own regression demands.
func TestAnInventedAddressStillFindsAnAccountWithNoMember(t *testing.T) {
	pool := accountsPool(t)
	server := New(pool, auth.New(auth.Deps{DB: pool}))
	const key = "test-linking-key"
	t.Setenv("EID_RP_SECRET", key)
	ctx := context.Background()

	subject := "АИ" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	invented := "eid+" + eidLinkingDigest(key, subject)[:32] + "@identity.invalid"
	var userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1,'x','Иргэн') RETURNING id::text`,
		invented).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, userID) })

	found, _, err := server.ResolveOrProvisionEIDUser(ctx, &kerneleid.EIDIdentity{
		CivilID: subject, RegNumber: subject, FirstName: "Бат", LastName: "Дорж", VerifiedStatus: true,
	})
	if err != nil {
		t.Fatalf("the invented address did not find its account: %v", err)
	}
	if found != userID {
		t.Fatalf("resolved to %s, want %s", found, userID)
	}
}

// Audit №30: an account known only by its invented address is still found after
// the RP secret rotates, as long as EID_ACCOUNT_KEY holds the old one.
func TestAnInventedAddressSurvivesAnRPSecretRotation(t *testing.T) {
	pool := accountsPool(t)
	server := New(pool, auth.New(auth.Deps{DB: pool}))
	const oldSecret = "test-linking-key"
	ctx := context.Background()

	subject := "АИ" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	invented := "eid+" + eidLinkingDigest(oldSecret, subject)[:32] + "@identity.invalid"
	var userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1,'x','Иргэн') RETURNING id::text`,
		invented).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, userID) })

	t.Setenv("EID_RP_SECRET", "a-rotated-secret")
	t.Setenv(EIDAccountKeyEnv, oldSecret)
	found, _, err := server.ResolveOrProvisionEIDUser(ctx, &kerneleid.EIDIdentity{
		CivilID: subject, RegNumber: subject, FirstName: "Бат", LastName: "Дорж", VerifiedStatus: true,
	})
	if err != nil {
		t.Fatalf("after the rotation the invented address did not find its account: %v", err)
	}
	if found != userID {
		t.Fatalf("resolved to %s, want %s", found, userID)
	}
}

// The Gerege number is not signed by the citizen's key, so it must not hand
// over an account that another citizen's e-ID already owns.
func TestAGeregeNumberDoesNotAdoptAnotherCitizensEIDAccount(t *testing.T) {
	pool := accountsPool(t)
	server := New(pool, auth.New(auth.Deps{DB: pool}))
	t.Setenv("EID_RP_SECRET", "test-linking-key")
	ctx := context.Background()

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	geID := int64(9_700_000_000) + int64(uuid.New().ID()%1_000_000)
	var victimID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name, ge_id) VALUES ($1,'x','Хохирогч',$2) RETURNING id::text`,
		"victim-"+suffix+"@example.invalid", geID).Scan(&victimID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, victimID) })
	victimEtsi := "PNOMN-АВ" + suffix
	if _, err := pool.Exec(ctx,
		`INSERT INTO registry.user_eid_identities (user_id, user_etsi, claims) VALUES ($1,$2,'{}')`,
		victimID, victimEtsi); err != nil {
		t.Fatal(err)
	}

	found, _, err := server.ResolveOrProvisionEIDUser(ctx, &kerneleid.EIDIdentity{
		CivilID: "АС" + suffix, RegNumber: "АС" + suffix, GeID: geID,
		FirstName: "Бат", LastName: "Дорж", VerifiedStatus: true,
	})
	if found == victimID {
		t.Fatal("a Gerege number from the unsigned person block adopted another citizen's e-ID account")
	}
	if !errors.Is(err, ErrEIDGeIDBelongsToSomebodyElse) {
		t.Fatalf("want ErrEIDGeIDBelongsToSomebodyElse, got %v", err)
	}
	var etsi string
	if err := pool.QueryRow(ctx,
		`SELECT user_etsi FROM registry.user_eid_identities WHERE user_id=$1::uuid`, victimID).Scan(&etsi); err != nil || etsi != victimEtsi {
		t.Fatalf("the victim's e-ID link changed: %q %v", etsi, err)
	}
}

// A matching registration number does not outrank a differing civil id: the
// civil id is what the certificate binds, the registration number rides in the
// unsigned person block. A citizen with a valid e-ID of their own (civil C2)
// arriving with somebody else's registration and Gerege numbers is refused.
func TestAGeregeNumberWithSomebodyElsesRegistrationNumberIsRefusedWhenTheCivilIDDiffers(t *testing.T) {
	pool := accountsPool(t)
	server := New(pool, auth.New(auth.Deps{DB: pool}))
	t.Setenv("EID_RP_SECRET", "test-linking-key")
	ctx := context.Background()

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	geID := int64(9_600_000_000) + int64(uuid.New().ID()%1_000_000)
	reg := "АР" + suffix
	var victimID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name, ge_id) VALUES ($1,'x','Хохирогч',$2) RETURNING id::text`,
		"victim2-"+suffix+"@example.invalid", geID).Scan(&victimID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, victimID) })
	if _, err := pool.Exec(ctx,
		`INSERT INTO registry.user_eid_identities (user_id, civil_id, reg_number, user_etsi, claims) VALUES ($1,$2,$3,$4,'{}')`,
		victimID, "1"+suffix[:9], reg, "PNOMN-1"+suffix[:9]); err != nil {
		t.Fatal(err)
	}

	found, _, err := server.ResolveOrProvisionEIDUser(ctx, &kerneleid.EIDIdentity{
		CivilID: "2" + suffix[:9], RegNumber: reg, GeID: geID,
		FirstName: "Бат", LastName: "Дорж", VerifiedStatus: true,
	})
	if found == victimID {
		t.Fatal("a differing civil id with the victim's registration number opened the victim's account")
	}
	if !errors.Is(err, ErrEIDGeIDBelongsToSomebodyElse) {
		t.Fatalf("want ErrEIDGeIDBelongsToSomebodyElse, got %v", err)
	}
}

// The same citizen linked earlier under the registration number (e-ID sent no
// civil id then) is still this citizen when the stored civil id matches.
func TestAGeregeNumberStillFindsTheSameCitizenLinkedByRegNumber(t *testing.T) {
	pool := accountsPool(t)
	server := New(pool, auth.New(auth.Deps{DB: pool}))
	t.Setenv("EID_RP_SECRET", "test-linking-key")
	ctx := context.Background()

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	geID := int64(9_800_000_000) + int64(uuid.New().ID()%1_000_000)
	civil := "1" + suffix[:9]
	var userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name, ge_id) VALUES ($1,'x','Иргэн',$2) RETURNING id::text`,
		"same-"+suffix+"@example.invalid", geID).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, userID) })
	if _, err := pool.Exec(ctx,
		`INSERT INTO registry.user_eid_identities (user_id, civil_id, reg_number, user_etsi, claims) VALUES ($1,$2,$3,$4,'{}')`,
		userID, civil, "АР"+suffix, "PNOMN-АР"+suffix); err != nil {
		t.Fatal(err)
	}

	found, _, err := server.ResolveOrProvisionEIDUser(ctx, &kerneleid.EIDIdentity{
		CivilID: civil, RegNumber: "АР" + suffix, GeID: geID,
		FirstName: "Бат", LastName: "Дорж", VerifiedStatus: true,
	})
	if err != nil || found != userID {
		t.Fatalf("the same citizen was locked out of their account: found=%s err=%v", found, err)
	}
}

// A row written from the registration number alone — e-ID sent no civil id
// that day, so civil_id is NULL and person_etsi is PNOMN-<registration number>
// — is still this citizen once e-ID starts sending the civil id beside the
// Gerege number. The number-first lookup used to match on person_etsi and the
// stored civil id only, and such a row failed both on every sign-in.
func TestAGeregeNumberStillFindsTheSameCitizenLinkedWithoutACivilID(t *testing.T) {
	for name, regNumberStored := range map[string]bool{
		"registration number stored": true,
		"user_etsi only":             false,
	} {
		t.Run(name, func(t *testing.T) {
			pool := accountsPool(t)
			server := New(pool, auth.New(auth.Deps{DB: pool}))
			t.Setenv("EID_RP_SECRET", "test-linking-key")
			ctx := context.Background()

			suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
			geID := int64(9_900_000_000) + int64(uuid.New().ID()%1_000_000)
			reg := "АР" + suffix
			var userID string
			if err := pool.QueryRow(ctx,
				`INSERT INTO registry.users (email, password_hash, name, ge_id) VALUES ($1,'x','Иргэн',$2) RETURNING id::text`,
				"regonly-"+suffix+"@example.invalid", geID).Scan(&userID); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, userID) })
			var storedReg *string
			if regNumberStored {
				storedReg = &reg
			}
			if _, err := pool.Exec(ctx,
				`INSERT INTO registry.user_eid_identities (user_id, reg_number, user_etsi, claims) VALUES ($1,$2,$3,'{}')`,
				userID, storedReg, "PNOMN-"+reg); err != nil {
				t.Fatal(err)
			}

			found, _, err := server.ResolveOrProvisionEIDUser(ctx, &kerneleid.EIDIdentity{
				CivilID: "1" + suffix[:9], RegNumber: reg, GeID: geID,
				FirstName: "Бат", LastName: "Дорж", VerifiedStatus: true,
			})
			if err != nil || found != userID {
				t.Fatalf("the citizen linked by registration number was locked out: found=%s err=%v", found, err)
			}
		})
	}
}
