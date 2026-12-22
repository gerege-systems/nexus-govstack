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

// The `phone` scope was advertised, consented to and granted, and put nothing
// in the token. It now carries registry.users.phone as phone_number, with
// phone_number_verified false for the reason email_verified is: nothing here
// proved the person holds that line. No number, no claim.
func TestThePhoneScopeCarriesThePhoneNumber(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	claimsFor := func(scopes ...string) map[string]any {
		t.Helper()
		token, err := f.provider.mintIDToken(ctx, f.client, f.workspaceID, f.userID, scopes, "", time.Now(), nil)
		if err != nil {
			t.Fatal(err)
		}
		claims, err := f.provider.verifyOwnIDToken(ctx, token)
		if err != nil {
			t.Fatal(err)
		}
		return claims
	}
	if _, ok := claimsFor("openid", "phone")["phone_number"]; ok {
		t.Error("a person with no number was given a phone_number claim")
	}
	if _, err := f.pool.Exec(ctx, `UPDATE registry.users SET phone = '+97699112233' WHERE id = $1::uuid`, f.userID); err != nil {
		t.Fatal(err)
	}
	c := claimsFor("openid", "phone")
	if c["phone_number"] != "+97699112233" || c["phone_number_verified"] != false {
		t.Errorf("phone scope: phone_number = %v, phone_number_verified = %v", c["phone_number"], c["phone_number_verified"])
	}
	if _, ok := claimsFor("openid", "email")["phone_number"]; ok {
		t.Error("the number went out without the phone scope")
	}
}
