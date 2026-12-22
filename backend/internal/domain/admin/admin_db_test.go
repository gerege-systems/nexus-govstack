/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package admin_test

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/admin"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// person writes an active account as the superuser and returns its address.
func user(t *testing.T, db *pgxpool.Pool) string {
	t.Helper()
	email := "admin-" + strings.ToLower(rand.Text()[:10]) + "@example.mn"
	if _, err := db.Exec(context.Background(),
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Админ')`, email); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), `DELETE FROM registry.users WHERE email = $1`, email)
	})
	return email
}

// alone leaves the test's own accounts as the only administrators, and puts
// the others back when it ends, so "the last administrator" means one of ours.
func alone(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	rows, err := db.Query(ctx, `UPDATE registry.users SET is_admin = FALSE WHERE is_admin RETURNING id::text`)
	if err != nil {
		t.Fatal(err)
	}
	var others []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		others = append(others, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(ctx, `UPDATE registry.users SET is_admin = TRUE WHERE id::text = ANY($1)`, others)
	})
}

func TestTheFirstAdministratorIsMadeAndCannotBeRemovedLast(t *testing.T) {
	fixtures := testutil.DB(t)
	app := testutil.AppPool(t)
	ctx := context.Background()
	alone(t, fixtures)

	if found, err := admin.Exists(ctx, app); err != nil || found {
		t.Fatalf("Exists on a deployment with no administrator = %v, %v", found, err)
	}

	first, second := user(t, fixtures), user(t, fixtures)
	// The address is matched however it is cased, as sign-in matches it.
	if _, err := admin.Promote(ctx, app, strings.ToUpper(first)); err != nil {
		t.Fatalf("promote the first administrator: %v", err)
	}
	if _, err := admin.Promote(ctx, app, first); err != nil {
		t.Fatalf("promoting an administrator again should change nothing: %v", err)
	}
	if found, err := admin.Exists(ctx, app); err != nil || !found {
		t.Fatalf("Exists after the first promotion = %v, %v", found, err)
	}

	if _, err := admin.Demote(ctx, app, first); !errors.Is(err, admin.ErrLastAdmin) {
		t.Fatalf("demoting the only administrator: err = %v, want ErrLastAdmin", err)
	}
	if found, _ := admin.Exists(ctx, app); !found {
		t.Fatal("the refused demotion still took the flag away")
	}

	if _, err := admin.Promote(ctx, app, second); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Demote(ctx, app, first); err != nil {
		t.Fatalf("demoting one of two administrators: %v", err)
	}
	if _, err := admin.Demote(ctx, app, second); !errors.Is(err, admin.ErrLastAdmin) {
		t.Fatalf("demoting the remaining administrator: err = %v, want ErrLastAdmin", err)
	}
}

func TestOnlyAnActiveAccountCanBePromoted(t *testing.T) {
	fixtures := testutil.DB(t)
	app := testutil.AppPool(t)
	ctx := context.Background()

	if _, err := admin.Promote(ctx, app, "nobody-"+rand.Text()+"@example.mn"); !errors.Is(err, admin.ErrNoSuchUser) {
		t.Fatalf("promoting an unknown address: err = %v, want ErrNoSuchUser", err)
	}
	if _, err := admin.Promote(ctx, app, "  "); !errors.Is(err, admin.ErrNoSuchUser) {
		t.Fatalf("promoting a blank address: err = %v, want ErrNoSuchUser", err)
	}

	closed := user(t, fixtures)
	if _, err := fixtures.Exec(ctx, `UPDATE registry.users SET active = FALSE WHERE email = $1`, closed); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Promote(ctx, app, closed); !errors.Is(err, admin.ErrNoSuchUser) {
		t.Fatalf("promoting a closed account: err = %v, want ErrNoSuchUser", err)
	}
}
