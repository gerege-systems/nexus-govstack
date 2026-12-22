/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
)

// A session proved a second factor when it was a passkey or e-ID sign-in, or a
// password sign-in to an account whose authenticator app was confirmed before
// it: a password that predates the app proves only the password.
func TestASessionKnowsWhetherItProvedMoreThanAPassword(t *testing.T) {
	pool := openPool(t)
	userID := seedUser(t, pool)
	sessions := auth.NewSessionStore(pool, 0)
	ctx := context.Background()
	open := func(method string) string {
		t.Helper()
		token, _, err := sessions.Create(ctx, userID, "", method, "test-agent", "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	standing := func(token string) auth.Standing {
		t.Helper()
		s, err := sessions.StandingOf(ctx, token)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}

	if s := standing(open("passkey")); !s.Found || !s.SecondFactor || s.Age > time.Minute {
		t.Fatalf("a passkey sign-in: %+v", s)
	}
	if s := standing(open("eid")); !s.SecondFactor {
		t.Fatalf("an e-ID sign-in: %+v", s)
	}
	before := open("password")
	if s := standing(before); !s.Found || s.SecondFactor {
		t.Fatalf("a password with no authenticator app: %+v", s)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO registry.user_totp (user_id, secret, confirmed_at) VALUES ($1, 'x', NOW())`, userID); err != nil {
		t.Fatal(err)
	}
	if s := standing(before); s.SecondFactor {
		t.Fatalf("a password sign-in from before the authenticator app counted: %+v", s)
	}
	time.Sleep(10 * time.Millisecond)
	if s := standing(open("password")); !s.SecondFactor {
		t.Fatalf("a password sign-in to an account with an authenticator app: %+v", s)
	}
	if s := standing(open("google")); s.SecondFactor {
		t.Fatalf("a Google sign-in proved a second factor here: %+v", s)
	}
	if s := standing("no-such-token"); s.Found {
		t.Fatalf("an unknown token: %+v", s)
	}
}
