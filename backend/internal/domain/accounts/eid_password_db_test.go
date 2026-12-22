/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The derived e-ID password, against a real schema.
 *
 * In the accounts package rather than accounts_test because the digest is what the
 * tests present, and eidLinkingDigest is — rightly — not exported. A copy of
 * the HMAC here would be a test that keeps passing after the two drift apart.
 */

package accounts

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache/memo"
	kerneleid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

const legacyTestKey = "legacy-eid-test-linking-key"

func legacyEIDTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testutil.DB(t)
	// Registered before any row, so it runs after their cleanups.
	t.Cleanup(pool.Close)
	return pool
}

// seedEIDLinkedAccount opens an account with this password hash and a linked
// e-ID identity, the way a sign-in before 2026-09-13 left one — password_set_at
// NULL, as migration 00122 left most of them.
func seedEIDLinkedAccount(t *testing.T, pool *pgxpool.Pool, passwordHash string) (userID, email, civilID string) {
	t.Helper()
	ctx := context.Background()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	email = "legacy-eid-" + suffix + "@auth.test"
	civilID = "ЛГ" + suffix[:10]
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, $2, 'Legacy e-ID') RETURNING id::text`,
		email, passwordHash).Scan(&userID); err != nil {
		t.Fatalf("create the account: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, userID)
	})
	if _, err := pool.Exec(ctx,
		`INSERT INTO registry.user_eid_identities (user_id, civil_id, user_etsi) VALUES ($1::uuid, $2, $3)`,
		userID, civilID, kerneleid.UserEtsi(civilID)); err != nil {
		t.Fatalf("link the e-ID identity: %v", err)
	}
	return userID, email, civilID
}

func signIn(t *testing.T, pool *pgxpool.Pool, login, password string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"login":"` + login + `","password":"` + password + `"}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(body))
	recorder := httptest.NewRecorder()
	auth.New(auth.Deps{
		DB:              pool,
		Sessions:        auth.NewSessionStore(pool, time.Hour),
		Suspended:       memo.New[bool](auth.SuspendedTTL),
		LegacyPasswords: NewLegacyPasswords(pool),
	}).HandleLogin(recorder, request)
	return recorder
}

func storedHash(t *testing.T, pool *pgxpool.Pool, userID string) (hash string, failures int) {
	t.Helper()
	if err := pool.QueryRow(context.Background(),
		`SELECT password_hash, failed_login_attempts FROM registry.users WHERE id = $1::uuid`,
		userID).Scan(&hash, &failures); err != nil {
		t.Fatal(err)
	}
	return hash, failures
}

// The exploit, closed: the derived digest verifies against the stored hash of
// an account opened before the fix, and it is answered as a wrong password,
// counted as one, and stops verifying.
func TestADerivedEIDPasswordIsRefusedAtSignInAndRetired(t *testing.T) {
	pool := legacyEIDTestPool(t)
	t.Setenv("EID_RP_SECRET", legacyTestKey)

	// The account's address is not the synthesised one, so this is the
	// identity row being read, not the address shortcut.
	placeholder, err := auth.HashPassword("placeholder")
	if err != nil {
		t.Fatal(err)
	}
	userID, email, civilID := seedEIDLinkedAccount(t, pool, placeholder)
	digest := eidLinkingDigest(legacyTestKey, civilID)
	legacy, err := auth.HashPassword(digest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(),
		`UPDATE registry.users SET password_hash = $2 WHERE id = $1::uuid`, userID, legacy); err != nil {
		t.Fatal(err)
	}

	recorder := signIn(t, pool, email, digest)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("the derived e-ID password answered %d, want 401: %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "invalid email or password") {
		t.Errorf("the refusal is distinguishable from a wrong password: %s", recorder.Body.String())
	}
	if strings.Contains(recorder.Header().Get("Set-Cookie"), "=") {
		t.Error("a session cookie was set for a refused sign-in")
	}

	after, failures := storedHash(t, pool, userID)
	if after == legacy {
		t.Fatal("the derivable hash was left in place")
	}
	if auth.CheckPasswordHash(digest, after) {
		t.Error("the rotated hash still verifies against the derived digest")
	}
	if failures != 1 {
		t.Errorf("the refusal counted %d failed attempts, want 1", failures)
	}

	// And once rotated, the same value is simply wrong.
	if again := signIn(t, pool, email, digest); again.Code != http.StatusUnauthorized {
		t.Errorf("the derived password answered %d after rotation", again.Code)
	}
}

// The constraint the fix is built around: password_set_at is NULL for real
// people with real passwords, and an e-ID link does not make them suspects.
func TestAPasswordUserWithAnEIDAndNoPasswordSetAtStillSignsIn(t *testing.T) {
	pool := legacyEIDTestPool(t)
	t.Setenv("EID_RP_SECRET", legacyTestKey)

	const password = "a-real-password-1234"
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	userID, email, _ := seedEIDLinkedAccount(t, pool, hash)

	recorder := signIn(t, pool, email, password)
	if recorder.Code != http.StatusOK {
		t.Fatalf("a person with a chosen password was refused: %d %s", recorder.Code, recorder.Body.String())
	}
	if after, _ := storedHash(t, pool, userID); !auth.CheckPasswordHash(password, after) {
		t.Error("the person's own password no longer verifies")
	}
}

// The sweep rotates the derived hash and leaves a chosen one byte for byte,
// and a second run has nothing left to do for either.
func TestTheSweepRetiresOnlyDerivedEIDPasswords(t *testing.T) {
	pool := legacyEIDTestPool(t)
	t.Setenv("EID_RP_SECRET", legacyTestKey)
	ctx := context.Background()
	h := NewLegacyPasswords(pool)

	placeholder, err := auth.HashPassword("placeholder")
	if err != nil {
		t.Fatal(err)
	}
	legacyID, _, civilID := seedEIDLinkedAccount(t, pool, placeholder)
	digest := eidLinkingDigest(legacyTestKey, civilID)
	legacy, err := auth.HashPassword(digest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE registry.users SET password_hash = $2 WHERE id = $1::uuid`, legacyID, legacy); err != nil {
		t.Fatal(err)
	}

	// The same, as migration 00122's backfill left it for an administrator or
	// anybody with a password session: password_set_at stamped at created_at.
	backfilledID, _, backfilledCivilID := seedEIDLinkedAccount(t, pool, placeholder)
	backfilledDigest := eidLinkingDigest(legacyTestKey, backfilledCivilID)
	backfilled, err := auth.HashPassword(backfilledDigest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE registry.users SET password_hash = $2, password_set_at = created_at WHERE id = $1::uuid`,
		backfilledID, backfilled); err != nil {
		t.Fatal(err)
	}

	chosen, err := auth.HashPassword("a-real-password-1234")
	if err != nil {
		t.Fatal(err)
	}
	userID, _, _ := seedEIDLinkedAccount(t, pool, chosen)

	if _, _, err := h.RetireLegacyEIDPasswords(ctx); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	after, _ := storedHash(t, pool, legacyID)
	if after == legacy || auth.CheckPasswordHash(digest, after) {
		t.Error("the sweep left the derived hash verifying")
	}
	if got, _ := storedHash(t, pool, backfilledID); auth.CheckPasswordHash(backfilledDigest, got) {
		t.Error("the sweep skipped a derived hash whose password_set_at came from the 00122 backfill")
	}
	if kept, _ := storedHash(t, pool, userID); kept != chosen {
		t.Error("the sweep rewrote a chosen password's hash")
	}

	// Idempotent: the rotated row no longer matches.
	if _, _, err := h.RetireLegacyEIDPasswords(ctx); err != nil {
		t.Fatalf("second sweep: %v", err)
	}
	if again, _ := storedHash(t, pool, legacyID); again != after {
		t.Error("a second sweep rotated an already-retired hash again")
	}
}

// A first e-ID sign-in opens an account whose password is not the digest.
func TestANewEIDAccountsPasswordIsNotTheDerivedDigest(t *testing.T) {
	pool := legacyEIDTestPool(t)
	t.Setenv("EID_RP_SECRET", legacyTestKey)
	ctx := context.Background()

	// Provisioning is gated by the access mode, and the shared test database
	// is private. The settings store is a package global, so it is put back.
	store := settings.NewStore(pool)
	settings.UseStore(store)
	t.Cleanup(func() { settings.UseStore(nil) })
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

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	identity := &kerneleid.EIDIdentity{CivilID: "ШН" + suffix, FirstName: "Бат", LastName: "Дорж"}
	userID, _, err := New(pool, auth.New(auth.Deps{DB: pool})).ResolveOrProvisionEIDUser(ctx, identity)
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, userID)
	})

	hash, _ := storedHash(t, pool, userID)
	if auth.CheckPasswordHash(eidLinkingDigest(legacyTestKey, identity.CivilID), hash) {
		t.Fatal("a new e-ID account's password is the digest anybody holding EID_RP_SECRET can compute")
	}
}
