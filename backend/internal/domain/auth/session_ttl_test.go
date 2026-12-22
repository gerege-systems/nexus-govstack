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
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// The absolute lifetime is a setting (session.ttl): a new session gets what it
// says, a session already issued keeps the expiry it was given, and a value
// outside the setting's bounds is ignored rather than obeyed.
func TestANewSessionTakesTheConfiguredLifetime(t *testing.T) {
	t.Setenv("SESSION_TTL", "")
	pool := testutil.DB(t)
	app := testutil.AppPool(t)
	ctx := context.Background()

	store := settings.NewStore(app)
	settings.UseStore(store)
	t.Cleanup(func() { settings.UseStore(nil) })
	setTTL := func(value string) {
		t.Helper()
		if _, err := pool.Exec(ctx,
			`INSERT INTO registry.platform_settings (key, value) VALUES ($1, $2)
			 ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, settings.SessionTTL, value); err != nil {
			t.Fatalf("store session.ttl: %v", err)
		}
		if err := store.Load(ctx); err != nil {
			t.Fatalf("load the settings: %v", err)
		}
	}
	clear := func() {
		_, _ = pool.Exec(context.Background(),
			`DELETE FROM registry.platform_settings WHERE key = $1`, settings.SessionTTL)
	}
	clear()
	t.Cleanup(clear)
	if err := store.Load(ctx); err != nil {
		t.Fatalf("load the settings: %v", err)
	}

	// Constructed the way the server constructs it. A lifetime passed here
	// that differs from the setting would show up below as the wrong one.
	sessions := auth.NewSessionStore(app, auth.DefaultSessionTTL)

	// lifetimeOf is the session's expiry less its creation, both from the
	// database's clock, so it is exact.
	lifetimeOf := func(userID string) time.Duration {
		t.Helper()
		var seconds float64
		if err := pool.QueryRow(ctx,
			`SELECT EXTRACT(EPOCH FROM (expires_at - created_at)) FROM workspace.sessions WHERE user_id = $1`,
			userID).Scan(&seconds); err != nil {
			t.Fatal(err)
		}
		return time.Duration(seconds) * time.Second
	}
	signIn := func() string {
		t.Helper()
		userID, workspaceID := seedMember(t, pool)
		if _, _, err := sessions.Create(ctx, userID, workspaceID, "password", "test", "127.0.0.1"); err != nil {
			t.Fatal(err)
		}
		return userID
	}

	// Nothing set: twelve hours, as before the setting existed.
	before := signIn()
	if got := lifetimeOf(before); got != 12*time.Hour {
		t.Fatalf("with nothing set a session lasts %v, want 12h", got)
	}

	// Thirty days, the shape of a social app's sign-in.
	setTTL("720h")
	month := signIn()
	if got := lifetimeOf(month); got != 720*time.Hour {
		t.Errorf("with session.ttl=720h a new session lasts %v", got)
	}
	// The session issued before the change keeps its twelve hours.
	if got := lifetimeOf(before); got != 12*time.Hour {
		t.Errorf("changing the setting moved an existing session to %v", got)
	}

	// Outside the bounds, in either direction: the stored value is ignored
	// and the default applies.
	for _, value := range []string{"30m", "2161h"} {
		setTTL(value)
		if got := lifetimeOf(signIn()); got != auth.DefaultSessionTTL {
			t.Errorf("with session.ttl=%s a new session lasts %v, want the default", value, got)
		}
	}
}
