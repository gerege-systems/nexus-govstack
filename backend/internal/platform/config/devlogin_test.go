/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package config

import "testing"

// The development sign-in asks for no credential, so all three conditions are
// needed: a non-production environment, seeding on, and a loopback web origin.
func TestDevLoginIsOnlyForThisMachine(t *testing.T) {
	for _, tc := range []struct {
		environment, seed, origin string
		want                      bool
	}{
		{"development", "true", "http://localhost:8080", true},
		{"development", "true", "http://127.0.0.1:8080", true},
		{"development", "true", "https://nexus.example.mn", false},
		{"development", "true", "http://localhost.example.mn", false},
		{"development", "", "http://localhost:8080", false},
		{"production", "true", "http://localhost:8080", false},
		{"staging", "true", "http://localhost:8080", false},
		{"", "true", "http://localhost:8080", false},
	} {
		t.Setenv("ENVIRONMENT", tc.environment)
		t.Setenv("SEED_DEMO_DATA", tc.seed)
		for _, k := range []string{"PUBLIC_ORIGIN", "WEB_ORIGIN"} {
			t.Setenv(k, tc.origin)
		}
		if got := DevLoginEnabled(); got != tc.want {
			t.Errorf("%+v: DevLoginEnabled() = %v", tc, got)
		}
	}
}
