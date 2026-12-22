/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
)

// An authorization code expires on the database's clock, the one
// ConsumeAuthCode compares it with. created_at defaults to NOW() in the same
// statement, so an expiry from the same clock is that instant plus authCodeTTL
// to the microsecond; one computed in this process never is.
func TestAnAuthorizationCodeExpiresOnTheDatabasesClock(t *testing.T) {
	f := newFixture(t)
	code := f.codeFromRedirect(t)

	var exact bool
	if err := f.pool.QueryRow(context.Background(),
		`SELECT expires_at = created_at + $2::interval FROM workspace.oauth2_authorization_codes WHERE code_hash = $1`,
		secrethash.Hex(code), authCodeTTL.String()).Scan(&exact); err != nil {
		t.Fatal(err)
	}
	if !exact {
		t.Error("the expiry is not the row's own created_at plus authCodeTTL: it came from another clock")
	}
}
