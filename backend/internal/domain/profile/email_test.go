/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Which addresses are this platform's own inventions, and which may be chosen.
 */

package profile

import "testing"

func TestInventedAddressesAreTheAccountsOwn(t *testing.T) {
	geID := int64(1234567)
	cases := []struct {
		email string
		geID  *int64
		want  bool
	}{
		{"eid+0123456789abcdef0123456789abcdef@identity.invalid", nil, true},
		{"sso+abc@identity.invalid", nil, true},
		{"1234567@gemail.com", &geID, true},
		{"1234567@GEMAIL.com", &geID, true},
		// Somebody else's number at gemail.com, or the domain without a
		// number: a real mailbox as far as this account knows.
		{"7654321@gemail.com", &geID, false},
		{"1234567@gemail.com", nil, false},
		{"bat@gemail.com", &geID, false},
		{"bat@example.com", &geID, false},
	}
	for _, c := range cases {
		if got := inventedAddress(c.email, c.geID); got != c.want {
			t.Errorf("inventedAddress(%q, %v) = %v, want %v", c.email, c.geID, got, c.want)
		}
	}
}

func TestTheInventedShapesCannotBeChosen(t *testing.T) {
	for _, email := range []string{"x@identity.invalid", "a@b.invalid", "1234567@gemail.com"} {
		if !refusedTarget(email) {
			t.Errorf("refusedTarget(%q) = false, want the shape refused", email)
		}
	}
	for _, email := range []string{"bat@gemail.com", "bat@example.com", "1234567@gmail.com"} {
		if refusedTarget(email) {
			t.Errorf("refusedTarget(%q) = true, want it allowed", email)
		}
	}
}

// The hash names the row as well as the code: the same code on two rows must
// not collide on token_hash, which is unique.
func TestACodeHashIsTheRowsOwn(t *testing.T) {
	if codeHash("a", "123456") == codeHash("b", "123456") {
		t.Fatal("two rows with the same code share a hash")
	}
	if codeHash("a", "123456") == codeHash("a", "123457") {
		t.Fatal("two codes on one row share a hash")
	}
	for i := 0; i < 50; i++ {
		code, err := newCode()
		if err != nil {
			t.Fatal(err)
		}
		if len(code) != 6 {
			t.Fatalf("newCode() = %q, want six digits", code)
		}
	}
}
