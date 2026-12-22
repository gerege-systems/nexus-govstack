/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package me

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestAConnectorStateLivesForItsWindowOnly(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, tc := range []struct {
		name  string
		state string
		live  bool
	}{
		{"just issued", newState(now), true},
		{"inside the window", newState(now.Add(-connectorStateTTL + time.Minute)), true},
		{"at the end of the window", newState(now.Add(-connectorStateTTL)), true},
		{"past the window", newState(now.Add(-connectorStateTTL - time.Second)), false},
		{"a day old", newState(now.Add(-24 * time.Hour)), false},
		{"stamped a moment ahead by another replica's clock", newState(now.Add(2 * time.Second)), true},
		{"issued before states carried a stamp", randomToken(24), false},
		{"a stamp and nothing else", strings.SplitN(newState(now), ".", 2)[0] + ".", false},
		{"a stamp that is not a number", "!!." + randomToken(24), false},
		{"empty", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := stateLive(tc.state, now); got != tc.live {
				t.Fatalf("stateLive(%q) = %v, want %v", tc.state, got, tc.live)
			}
		})
	}
	if state := newState(now); len(state) > 64 {
		t.Fatalf("a state of %d characters does not fit oauth_state VARCHAR(64)", len(state))
	}
}

func TestAConnectorEndpointMustBeHTTPSOutsideDevelopment(t *testing.T) {
	for _, tc := range []struct {
		name        string
		environment string
		address     string
		allowed     bool
	}{
		{"https in production", "production", "https://provider.example/token", true},
		{"https in development", "development", "https://provider.example/token", true},
		{"http in production", "production", "http://provider.example/token", false},
		{"http where ENVIRONMENT was never set", "", "http://provider.example/token", false},
		{"http in development", "development", "http://provider.example/token", true},
		{"credentials in the address", "development", "https://user:pass@provider.example/token", false},
		{"no host", "development", "https:///token", false},
		{"another scheme", "development", "ftp://provider.example/token", false},
		{"not an address", "development", "token", false},
		{"empty", "development", "", false},
		{"longer than the column", "development", "https://provider.example/" + strings.Repeat("a", 500), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ENVIRONMENT", tc.environment)
			if got := secureEndpoint(tc.address); got != tc.allowed {
				t.Fatalf("secureEndpoint(%q) = %v, want %v", tc.address, got, tc.allowed)
			}
		})
	}
}

// Each call that leaves for a provider refuses a plain-http address before it
// connects: nothing here listens, so an attempt would fail differently.
func TestConnectorCallsRefuseAPlainHTTPAddress(t *testing.T) {
	t.Setenv("ENVIRONMENT", "production")
	ctx := context.Background()
	const address = "http://provider.example/endpoint"

	var into map[string]any
	if err := getJSON(ctx, address, &into); !errors.Is(err, errInsecureEndpoint) {
		t.Fatalf("getJSON: %v", err)
	}
	if _, _, err := register(ctx, address, "https://nexus.example/connectors/callback"); !errors.Is(err, errInsecureEndpoint) {
		t.Fatalf("register: %v", err)
	}
	if _, err := exchange(ctx, address, url.Values{"grant_type": {"refresh_token"}}); !errors.Is(err, errInsecureEndpoint) {
		t.Fatalf("exchange: %v", err)
	}
}
