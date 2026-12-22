/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package totp

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"

	pqtotp "github.com/pquerna/otp/totp"
)

// rfc6238Secret is the ASCII string "12345678901234567890" in base32 — the
// shared secret every test vector in RFC 6238 Appendix B is computed against.
// Checking against the specification rather than against our own output is the
// point: a home-grown implementation that agrees with itself would pass a test
// written from its own results and still be unable to read a code from anyone's
// telephone.
const rfc6238Secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

func TestVerifyAcceptsTheSpecificationsVectors(t *testing.T) {
	// Appendix B gives eight digits; an authenticator shows the last six, which
	// is what this platform asks for.
	cases := []struct {
		at   int64
		code string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
	}
	for _, c := range cases {
		step, ok := Verify(rfc6238Secret, c.code, time.Unix(c.at, 0))
		if !ok {
			t.Errorf("code %s at %d was refused", c.code, c.at)
			continue
		}
		if want := c.at / Period; step != want {
			t.Errorf("code %s at %d reported step %d, want %d", c.code, c.at, step, want)
		}
	}
}

func TestVerifyRefusesTheWrongCode(t *testing.T) {
	if _, ok := Verify(rfc6238Secret, "000000", time.Unix(59, 0)); ok {
		t.Fatal("a wrong code was accepted")
	}
	if _, ok := Verify(rfc6238Secret, "", time.Unix(59, 0)); ok {
		t.Fatal("an empty code was accepted")
	}
	if _, ok := Verify("", "287082", time.Unix(59, 0)); ok {
		t.Fatal("an account with no secret accepted a code")
	}
}

// The previous step is accepted, and it reports the step it actually belongs
// to. Both halves matter: the tolerance is what makes a second factor usable with a
// telephone whose clock has drifted, and the reported step is what stops that
// tolerance from becoming a replay window — sign-in refuses a step it has
// already seen.
func TestVerifyToleratesOneStepAndNamesIt(t *testing.T) {
	const previous = "287082" // step 1
	step, ok := Verify(rfc6238Secret, previous, time.Unix(89, 0))
	if !ok {
		t.Fatal("the previous step's code was refused")
	}
	if step != 1 {
		t.Fatalf("the previous step's code reported step %d, want 1", step)
	}

	// Two steps away is outside the window.
	if _, ok := Verify(rfc6238Secret, previous, time.Unix(119, 0)); ok {
		t.Fatal("a code two steps old was accepted")
	}
}

func withEncryptionKey(t *testing.T, key string) {
	t.Helper()
	t.Setenv(security.EncryptionKeyEnv, key)
	security.ResetEncryptionKeyForTest()
	t.Cleanup(security.ResetEncryptionKeyForTest)
}

// A sealed secret is not the secret, and opens back to it.
func TestSecretIsSealedAtRest(t *testing.T) {
	withEncryptionKey(t, "a passphrase long enough for a test")
	secret, _, err := NewSecret("Test", "op@example.test")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := Seal(secret)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if !strings.HasPrefix(stored, SealedPrefix) || strings.Contains(stored, secret) {
		t.Fatalf("the stored value carries the secret: %q", stored)
	}
	// The column is varchar(128) (migration 00103).
	if len(stored) > 128 {
		t.Fatalf("the sealed value is %d characters, the column holds 128", len(stored))
	}
	opened, legacy, err := Open(stored)
	if err != nil || legacy || opened != secret {
		t.Fatalf("open: %q legacy=%v err=%v", opened, legacy, err)
	}

	// A row written before sealing is read as it is and reported as legacy.
	opened, legacy, err = Open(secret)
	if err != nil || !legacy || opened != secret {
		t.Fatalf("legacy: %q legacy=%v err=%v", opened, legacy, err)
	}
	if _, legacy, _ := Open(""); legacy {
		t.Fatal("an empty secret was reported as a legacy row to re-seal")
	}

	// A different key is a visible failure, not an empty second factor.
	withEncryptionKey(t, "some other key entirely")
	if _, _, err := Open(stored); err == nil {
		t.Fatal("a secret sealed under another key opened")
	}
}

// Production without a key refuses to enrol rather than storing the second
// factor in the clear; development keeps working.
func TestSecretWithoutAKey(t *testing.T) {
	withEncryptionKey(t, "")

	// Production, named or not: an unset or unrecognised ENVIRONMENT is one.
	for _, environment := range []string{"production", "", "prod"} {
		t.Setenv("ENVIRONMENT", environment)
		if _, err := Seal("JBSWY3DPEHPK3PXP"); !errors.Is(err, security.ErrNoEncryptionKey) {
			t.Fatalf("ENVIRONMENT=%q sealed without a key: %v", environment, err)
		}
	}

	t.Setenv("ENVIRONMENT", "development")
	stored, err := Seal("JBSWY3DPEHPK3PXP")
	if err != nil || stored != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("development: %q %v", stored, err)
	}
}

func TestNewSecretProducesAUsableEnrolment(t *testing.T) {
	secret, uri, err := NewSecret("Gerege Nexus", "person@example.mn")
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if len(secret) != 32 {
		t.Fatalf("a 20-byte secret should encode to 32 base32 characters, got %d", len(secret))
	}
	if _, ok := Verify(secret, mustCode(t, secret), time.Now()); !ok {
		t.Fatal("the generated secret does not verify its own code")
	}
	if !strings.HasPrefix(uri, "otpauth://totp/Gerege%20Nexus:person@example.mn?") ||
		!strings.Contains(uri, "secret="+secret) || strings.Contains(uri, "+") {
		t.Fatalf("enrolment URI: %s", uri)
	}
}

func mustCode(t *testing.T, secret string) string {
	t.Helper()
	code, err := pqtotp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatalf("code: %v", err)
	}
	return code
}
