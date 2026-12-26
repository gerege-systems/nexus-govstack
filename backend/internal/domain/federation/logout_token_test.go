/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package federation

import (
	"context"
	"testing"
)

func TestALogoutTokenNamesTheSessionThatEnded(t *testing.T) {
	provider := newFakeProvider(t)
	client := provider.client()
	events := map[string]any{logoutEvent: map[string]any{}}
	sid, err := client.VerifyLogoutToken(context.Background(), provider.sign(t, map[string]any{"sid": "s-1", "events": events}))
	if err != nil || sid != "s-1" {
		t.Fatalf("got %q, %v", sid, err)
	}
	for name, claims := range map[string]map[string]any{
		"an id_token":          {"sid": "s-1"},
		"another event":        {"sid": "s-1", "events": map[string]any{"https://example.org/other": map[string]any{}}},
		"one with a nonce":     {"sid": "s-1", "events": events, "nonce": "n"},
		"one without a sid":    {"events": events},
		"another client's":     {"sid": "s-1", "events": events, "aud": "somebody-else"},
		"another provider's":   {"sid": "s-1", "events": events, "iss": "https://other.example"},
		"one that has run out": {"sid": "s-1", "events": events, "exp": 1},
	} {
		if _, err := client.VerifyLogoutToken(context.Background(), provider.sign(t, claims)); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	if _, err := client.VerifyLogoutToken(context.Background(), ""); err == nil {
		t.Error("nothing was taken")
	}
}
