/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A person's own registry.users row, written as the roles production writes it
 * as (00209): the text a person edits through the workspace role's column grant,
 * the password through the platform path after the handler's own check — and
 * nothing else from the workspace role.
 */

package profile

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
)

func TestAUserWritesTheirOwnRowThroughTheRoutesTheyHave(t *testing.T) {
	// A username is a way in the core ships off; this deployment switched it on (settings.UsernameLogin).
	t.Setenv("AUTH_USERNAME_LOGIN", "true")
	f := newLinkFixture(t)
	ctx := context.Background()
	org, _ := f.org(t, "own")
	user := f.user(t, "own")
	f.member(t, org, user, false, true)
	as := caller{workspaceID: org, userID: user}

	hash, err := security.HashPassword("first-password-1234")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(ctx,
		`UPDATE registry.users SET password_hash = $2, password_set_at = NOW() WHERE id = $1`, user, hash); err != nil {
		t.Fatalf("seed a known password: %v", err)
	}

	// The workspace role's column grant: what the preferences and username
	// screens write.
	if res := f.do(t, as, http.MethodPut, "/me/preferences",
		`{"name":"Own Row","phone":"+97699000000","locale":"en","timezone":"Asia/Ulaanbaatar"}`); res.Code != http.StatusOK {
		t.Fatalf("saving preferences answered %d: %s", res.Code, res.Body.String())
	}
	username := "own" + f.suffix
	if res := f.do(t, as, http.MethodPut, "/me/username", `{"username":"`+username+`"}`); res.Code != http.StatusOK {
		t.Fatalf("setting a username answered %d: %s", res.Code, res.Body.String())
	}
	// The platform path, after the current password was checked.
	if res := f.do(t, as, http.MethodPost, "/me/authentication/password",
		`{"current":"first-password-1234","next":"second-password-5678"}`); res.Code != http.StatusOK {
		t.Fatalf("changing the password answered %d: %s", res.Code, res.Body.String())
	}

	var name, locale, timezone, phone, stored string
	var gotUsername *string
	if err := f.owner.QueryRow(ctx,
		`SELECT name, locale, timezone, phone, username, password_hash FROM registry.users WHERE id = $1`, user).
		Scan(&name, &locale, &timezone, &phone, &gotUsername, &stored); err != nil {
		t.Fatal(err)
	}
	if name != "Own Row" || locale != "en" || timezone != "Asia/Ulaanbaatar" || phone != "+97699000000" {
		t.Errorf("preferences were not saved: name=%q locale=%q timezone=%q phone=%q", name, locale, timezone, phone)
	}
	if gotUsername == nil || *gotUsername != username {
		t.Errorf("the username was not saved: %v", gotUsername)
	}
	if !security.CheckPasswordHash("second-password-5678", stored) {
		t.Error("the new password was not saved")
	}

	// What the workspace role can no longer write on its own row, asked the way a
	// handler with an injection would: on the request's own binding.
	for _, statement := range []string{
		`UPDATE registry.users SET password_hash = 'chosen by the session' WHERE id = $1::uuid`,
		`UPDATE registry.users SET locked_until = NULL, failed_login_attempts = 0 WHERE id = $1::uuid`,
		`UPDATE registry.users SET is_admin = TRUE WHERE id = $1::uuid`,
		`UPDATE registry.users SET ge_id = 1 WHERE id = $1::uuid`,
		`DELETE FROM registry.users WHERE id = $1::uuid`,
	} {
		_, err := f.app.Exec(as.ctx(), statement, user)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Errorf("the workspace role ran %s on its own row: want 42501, got %v", statement, err)
		}
	}
}
