/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package accounts

import (
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
)

// The derived value is recognised from whichever subject opened the account.
// The civil ID when e-ID gave one, the registration number when it did not —
// and the stored copies are not trimmed, while the provisioning subject was.
func TestALegacyEIDPasswordIsRecognisedFromTheLinkedSubject(t *testing.T) {
	const key = "linking-key"
	byCivilID := eidLinkingDigest(key, "ЦТ90010111")
	byRegNumber := eidLinkingDigest(key, "УБ90010111")

	if !isLegacyEIDPassword(byCivilID, key, "someone@example.mn", " ЦТ90010111 ", "УБ90010111") {
		t.Error("the digest of the civil ID was not recognised")
	}
	if !isLegacyEIDPassword(byRegNumber, key, "someone@example.mn", "", "УБ90010111") {
		t.Error("the digest of the registration number was not recognised")
	}
	if isLegacyEIDPassword(byCivilID, "another-key", "someone@example.mn", "ЦТ90010111") {
		t.Error("a digest under a different key was taken for this deployment's")
	}
}

// An account whose identity row was never written is still recognised by the
// address it was opened under, and that needs no key.
func TestALegacyEIDPasswordIsRecognisedFromTheSynthesisedAddress(t *testing.T) {
	digest := eidLinkingDigest("linking-key", "ЦТ90010111")
	email := "eid+" + digest[:32] + "@identity.invalid"
	if !isLegacyEIDPassword(digest, "", email) {
		t.Error("the digest behind a synthesised address was not recognised")
	}
	if !isLegacyEIDPassword(digest, "", strings.ToUpper(email)) {
		t.Error("the address was compared case-sensitively")
	}
	other := eidLinkingDigest("linking-key", "ЦТ90010112")
	if isLegacyEIDPassword(other, "", email) {
		t.Error("another citizen's digest matched this address")
	}
}

// What a person could actually have chosen is never refused.
func TestAChosenPasswordIsNeverTakenForTheLegacyOne(t *testing.T) {
	const key = "linking-key"
	digest := eidLinkingDigest(key, "ЦТ90010111")
	for name, password := range map[string]string{
		"an ordinary password":   "Password123!",
		"the digest upper-cased": strings.ToUpper(digest),
		"one character short":    digest[:63],
		"one character long":     digest + "0",
		"64 characters, not hex": strings.Repeat("z", 64),
	} {
		if isLegacyEIDPassword(password, key, "eid+"+digest[:32]+"@identity.invalid", "ЦТ90010111") {
			t.Errorf("%s was refused as a legacy e-ID password", name)
		}
	}
	// An account with no e-ID at all: nothing to derive from, nothing refused.
	if isLegacyEIDPassword(digest, key, "someone@example.mn") {
		t.Error("an account with no linked subject refused a password")
	}
}

func TestOnlyTheShapeOfASynthesisedAddressYieldsAHandle(t *testing.T) {
	for _, email := range []string{
		"someone@example.mn",
		"eid+short@identity.invalid",
		"eid+" + strings.Repeat("g", 32) + "@identity.invalid",
		"eid+" + strings.Repeat("a", 32) + "@example.mn",
	} {
		if _, ok := syntheticEIDHandle(email); ok {
			t.Errorf("%q yielded a handle", email)
		}
	}
}

// The sweep's verdict on a stored hash. The old provisioning hash is found; the
// hash every e-ID account is opened with now is not, which is the whole of the
// fix stated as one assertion.
func TestTheSweepTellsADerivedHashFromAnUnusableOne(t *testing.T) {
	const key = "linking-key"
	digest := eidLinkingDigest(key, "ЦТ90010111")

	legacy, err := auth.HashPassword(digest)
	if err != nil {
		t.Fatal(err)
	}
	if !hashIsDerivedEIDPassword(legacy, key, "ЦТ90010111", "ЦТ90010111") {
		t.Error("the legacy provisioning hash was not recognised")
	}

	unusable, err := security.UnusablePasswordHash()
	if err != nil {
		t.Fatal(err)
	}
	if auth.CheckPasswordHash(digest, unusable) {
		t.Fatal("the hash e-ID accounts are opened with verifies against the derived digest")
	}
	if hashIsDerivedEIDPassword(unusable, key, "ЦТ90010111") {
		t.Error("an unusable hash was taken for a derived one")
	}
	again, err := security.UnusablePasswordHash()
	if err != nil {
		t.Fatal(err)
	}
	if again == unusable {
		t.Error("two unusable hashes are identical")
	}
}
