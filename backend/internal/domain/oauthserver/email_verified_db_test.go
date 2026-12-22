/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"testing"
	"time"
)

// email_verified says what is known: an address is verified when a provider
// that verifies addresses vouched for this one (a linked Google account whose
// own claims say email_verified), and not otherwise — a password account's
// address was typed by somebody, an e-ID account's is derived, not a mailbox.
func TestEmailVerifiedIsWhatAProviderVouchedFor(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	verified := func() any {
		t.Helper()
		token, err := f.provider.mintIDToken(ctx, f.client, f.workspaceID, f.userID, []string{"openid", "email"}, "", time.Now(), nil)
		if err != nil {
			t.Fatal(err)
		}
		claims, err := f.provider.verifyOwnIDToken(ctx, token)
		if err != nil {
			t.Fatal(err)
		}
		return claims["email_verified"]
	}
	if got := verified(); got != false {
		t.Errorf("an address nobody verified: email_verified = %v", got)
	}
	if _, err := f.pool.Exec(ctx,
		`INSERT INTO registry.user_sso_identities (user_id, issuer, subject, email, claims)
		 VALUES ($1::uuid, 'https://accounts.google.com', $2, upper($3), '{"email_verified": true}'::jsonb)`,
		f.userID, NewIdentifier(12), f.email); err != nil {
		t.Fatal(err)
	}
	if got := verified(); got != true {
		t.Errorf("an address Google verified: email_verified = %v", got)
	}
}
