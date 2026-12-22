/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package identity

import "testing"

// Where the national identity provider is allowed to send somebody back to.
//
// It was beside the permission tests because both were in one package. What it
// guards is this one: a callback the caller supplies, on a rail that hands the
// address to somebody else's service.
func TestValidEIDCallback(t *testing.T) {
	t.Setenv("PUBLIC_ORIGIN", "https://open.gerege.mn")
	t.Setenv("ENVIRONMENT", "production")
	t.Setenv("EID_APP_CALLBACKS", "")
	if got, err := validEIDCallback("https://open.gerege.mn/auth/eid/callback"); err != nil || got == "" {
		t.Fatalf("expected callback to be accepted: %q, %v", got, err)
	}
	for _, raw := range []string{"http://open.gerege.mn/auth/eid/callback", "https://evil.example/auth/eid/callback", "https://open.gerege.mn/login"} {
		if _, err := validEIDCallback(raw); err == nil {
			t.Fatalf("expected %q to be rejected", raw)
		}
	}

	// The developer site's own host is not one the CA lists: its return goes
	// through the registered page, marked to=dev, with the browser hint kept.
	// Only an origin in ALLOWED_ORIGINS; any other host is still refused.
	t.Setenv("ALLOWED_ORIGINS", "https://open.gerege.mn, https://developer.open.gerege.mn")
	got, err := validEIDCallback("https://developer.open.gerege.mn/auth/eid/callback?retScheme=googlechrome")
	if want := "https://open.gerege.mn/auth/eid/callback?retScheme=googlechrome&to=dev"; err != nil || got != want {
		t.Fatalf("developer return = %q, %v; want %q", got, err, want)
	}
	for _, raw := range []string{"https://admin.open.gerege.mn/auth/eid/callback", "https://developer.open.gerege.mn/login", "http://developer.open.gerege.mn/auth/eid/callback"} {
		if _, err := validEIDCallback(raw); err == nil {
			t.Fatalf("expected %q to be rejected", raw)
		}
	}

	// A native client returns over its own scheme, which no origin check can
	// ever pass. Exact match against EID_APP_CALLBACKS, or nothing: a scheme
	// that merely looks similar, or the right scheme with a different path, is
	// a different address and must not be handed to the identity provider.
	if _, err := validEIDCallback("gerege-nexus://auth"); err == nil {
		t.Fatal("expected an unlisted app callback to be rejected")
	}
	t.Setenv("EID_APP_CALLBACKS", "gerege-nexus://auth")
	if got, err := validEIDCallback("gerege-nexus://auth"); err != nil || got != "gerege-nexus://auth" {
		t.Fatalf("expected the listed app callback to be accepted: %q, %v", got, err)
	}
	for _, raw := range []string{"gerege-nexus://auth/steal", "gerege-nexus://evil", "gerege-nexus-evil://auth", "GEREGE-NEXUS://auth"} {
		if _, err := validEIDCallback(raw); err == nil {
			t.Fatalf("expected %q to be rejected", raw)
		}
	}
}
