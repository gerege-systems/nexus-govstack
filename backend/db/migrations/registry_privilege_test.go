/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package migrations_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// What 00106 did — `workspaces_are_read_across`,
// `a_workspace_is_changed_by_its_own` and
// `the_console_sees_every_organisation` — asserted from the role the
// application actually uses.
//
// Every check below runs after SET LOCAL ROLE gerege_nexus_workspace, because a
// test that stays the login role proves nothing about a policy: the login role
// is outside them all, so a revoked grant and a granted one look identical from
// it.

const deniedCode = "42501"

func registryPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testutil.DB(t)
	return pool
}

// mayNot reports whether the workspace role has had a privilege taken away.
//
// A REVOKE is asserted here rather than by running the statement, because a
// statement can be refused for a reason that is not the grant: an INSERT into
// registry.workspaces fires seed_tenant_access_roles, whose own INSERT is
// rejected by the roles policy with the same SQLSTATE. That refusal proves
// nothing about this migration, and it looked exactly like proof.
func mayNot(t *testing.T, tx pgx.Tx, table, privilege string) bool {
	t.Helper()
	var held bool
	if err := tx.QueryRow(context.Background(),
		`SELECT has_table_privilege('gerege_nexus_workspace', $1, $2)`,
		"registry."+table, privilege).Scan(&held); err != nil {
		t.Fatalf("read the privilege: %v", err)
	}
	return !held
}

// denied runs one statement inside a savepoint and reports whether PostgreSQL
// refused it for want of a privilege. Used only where nothing else in the
// statement can raise the same code.
//
// The savepoint is not tidiness: a permission error aborts the transaction, and
// the checks after it would then fail for the wrong reason.
func denied(t *testing.T, tx pgx.Tx, sql string, args ...any) bool {
	t.Helper()
	ctx := context.Background()
	nested, err := tx.Begin(ctx)
	if err != nil {
		t.Fatalf("savepoint: %v", err)
	}
	defer func() { _ = nested.Rollback(ctx) }()

	_, err = nested.Exec(ctx, sql, args...)
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == deniedCode {
		return true
	}
	t.Fatalf("%s\nrefused for the wrong reason: %v", sql, err)
	return false
}

// twoWorkspaces makes A and B inside a transaction the caller rolls back.
func twoWorkspaces(t *testing.T, tx pgx.Tx) (string, string) {
	t.Helper()
	ctx := context.Background()
	stamp := time.Now().UnixNano()
	var a, b string
	for _, made := range []struct {
		slug string
		into *string
	}{
		{fmt.Sprintf("privilege-a-%d", stamp), &a},
		{fmt.Sprintf("privilege-b-%d", stamp), &b},
	} {
		if err := tx.QueryRow(ctx,
			`INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`,
			made.slug).Scan(made.into); err != nil {
			t.Fatalf("set up: %v", err)
		}
	}
	return a, b
}

func asWorkspace(t *testing.T, tx pgx.Tx, workspaceID string) {
	t.Helper()
	ctx := context.Background()
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE gerege_nexus_workspace`); err != nil {
		t.Fatalf("become the workspace role: %v", err)
	}
	if _, err := tx.Exec(ctx,
		`SELECT set_config('app.current_workspace', $1, true), set_config('app.allowed_workspaces', $2, true)`,
		workspaceID, "{"+workspaceID+"}"); err != nil {
		t.Fatalf("bind: %v", err)
	}
}

func TestAnWorkspaceIsChangedOnlyByItsOwn(t *testing.T) {
	pool := registryPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	a, b := twoWorkspaces(t, tx)
	asWorkspace(t, tx, a)

	// Its own name, which is what profile/workspace.go writes.
	tag, err := tx.Exec(ctx, `UPDATE registry.workspaces SET name = 'renamed' WHERE id = $1::uuid`, a)
	if err != nil {
		t.Fatalf("a workspace could not rename itself: %v", err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatalf("a workspace could not rename itself: %d rows", tag.RowsAffected())
	}

	// The neighbour's. The policy makes this a no-op rather than an error,
	// which is the shape every other workspace policy in this database has.
	tag, err = tx.Exec(ctx, `UPDATE registry.workspaces SET name = 'seized' WHERE id = $1::uuid`, b)
	if err != nil {
		t.Fatalf("updating a neighbour: %v", err)
	}
	if tag.RowsAffected() != 0 {
		t.Errorf("one workspace renamed another: %d rows changed", tag.RowsAffected())
	}

	if !mayNot(t, tx, "workspaces", "DELETE") {
		t.Error("the workspace role can delete a workspace; deletion belongs to the console and the sweep")
	}
	if !mayNot(t, tx, "workspaces", "INSERT") {
		t.Error("the workspace role can open a workspace; that belongs to the console and the wizard")
	}
}

// The read that is open on purpose.
//
// Narrowing it would not fail anywhere: the person plane's provider directory,
// the workspace switcher, a report grant's two names and a child's parent name
// are all JOINs, so what they would return is an empty screen. 00106's comment
// says that in prose; this says it in a way that breaks.
func TestOneWorkspaceStillReadsAnother(t *testing.T) {
	pool := registryPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	a, b := twoWorkspaces(t, tx)
	asWorkspace(t, tx, a)

	var seen int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM registry.workspaces WHERE id = $1::uuid`, b).Scan(&seen); err != nil {
		t.Fatalf("count: %v", err)
	}
	if seen != 1 {
		t.Error(`a workspace can no longer read another's row.

Four callers cross workspaces on purpose — internal/domain/me, the workspace
switcher, reporting grants, and a child reading its parent — and each one is a
JOIN, so this does not fail for them: it empties them. If the read was narrowed
deliberately, those four need their own answer first.`)
	}
}

func TestTheWorkspaceRoleCannotWriteThePlatformsSettings(t *testing.T) {
	pool := registryPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	a, _ := twoWorkspaces(t, tx)
	asWorkspace(t, tx, a)

	// Reading stays: the values are not secret, and the cache reads them on
	// the platform path anyway.
	var stored int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM registry.platform_settings`).Scan(&stored); err != nil {
		t.Fatalf("the workspace role can no longer read the settings: %v", err)
	}

	for _, privilege := range []string{"INSERT", "UPDATE", "DELETE"} {
		if !mayNot(t, tx, "platform_settings", privilege) {
			t.Errorf("the workspace role holds %s on the platform settings; only the console's transaction writes them",
				privilege)
		}
	}
}

// Invite tokens and parked identities are reached by people with no session.
// A bound connection has no business in either table, so the grant is gone
// rather than the rows being filtered.
func TestTheWorkspaceRoleCannotReachTheSessionlessTables(t *testing.T) {
	pool := registryPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	a, _ := twoWorkspaces(t, tx)
	asWorkspace(t, tx, a)

	for _, table := range []string{"identity_binding_sessions", "eid_rp_pending", "eid_flows",
		"user_totp", "user_recovery_codes", "login_challenges", "user_passkeys", "passkey_ceremonies"} {
		if !denied(t, tx, `SELECT count(*) FROM registry.`+table) {
			t.Errorf("the workspace role reads registry.%s; it is reached only without a session", table)
		}
		for _, privilege := range []string{"SELECT", "INSERT", "UPDATE", "DELETE"} {
			if !mayNot(t, tx, table, privilege) {
				t.Errorf("the workspace role holds %s on registry.%s", privilege, table)
			}
		}
	}
}

// The eID relying party's per-session record (00114) is written and read with
// no session while a citizen signs in, but also by a signed-in citizen linking
// an eID (the workspace role). That role may not touch the table; it reaches
// it through the two SECURITY DEFINER functions, and a test connecting as the owner would never notice if
// that path were closed.
func TestTheEIDRecordIsReachedOnlyThroughItsFunctions(t *testing.T) {
	pool := registryPool(t)
	ctx := context.Background()
	for _, role := range []string{"gerege_nexus_workspace"} {
		t.Run(role, func(t *testing.T) {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if _, err := tx.Exec(ctx, `SET LOCAL ROLE `+role); err != nil {
				t.Fatalf("become %s: %v", role, err)
			}
			id := fmt.Sprintf("privilege-%d", time.Now().UnixNano())
			if _, err := tx.Exec(ctx,
				`SELECT registry.eid_rp_pending_put($1::varchar(64), '{"RPChallenge":"x"}'::jsonb, NOW() + interval '1 minute')`,
				id); err != nil {
				t.Fatalf("%s could not record a session: %v", role, err)
			}
			var got *string
			if err := tx.QueryRow(ctx, `SELECT registry.eid_rp_pending_get($1::varchar(64))::text`, id).Scan(&got); err != nil || got == nil {
				t.Fatalf("%s could not read the record back: %v %v", role, got, err)
			}
			if !denied(t, tx, `SELECT count(*) FROM registry.eid_rp_pending`) {
				t.Errorf("%s reads registry.eid_rp_pending directly; only the functions should reach it", role)
			}
		})
	}
}

// The flow that ties an eID session to its client (00118) is opened and spent
// by the same three callers as the record above, through its two functions.
func TestTheEIDFlowIsReachedOnlyThroughItsFunctions(t *testing.T) {
	pool := registryPool(t)
	ctx := context.Background()
	for _, role := range []string{"gerege_nexus_workspace"} {
		t.Run(role, func(t *testing.T) {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if _, err := tx.Exec(ctx, `SET LOCAL ROLE `+role); err != nil {
				t.Fatalf("become %s: %v", role, err)
			}
			id := fmt.Sprintf("flow-privilege-%d", time.Now().UnixNano())
			var opened bool
			if err := tx.QueryRow(ctx,
				`SELECT registry.eid_flow_open($1::varchar(64), repeat('a', 64)::varchar(64), NOW() + interval '1 minute')`,
				id).Scan(&opened); err != nil || !opened {
				t.Fatalf("%s could not open a flow: %v %v", role, opened, err)
			}
			var outcome string
			if err := tx.QueryRow(ctx,
				`SELECT registry.eid_flow_consume($1::varchar(64), repeat('a', 64)::varchar(64))`, id).Scan(&outcome); err != nil || outcome != "ok" {
				t.Fatalf("%s could not consume the flow: %q %v", role, outcome, err)
			}
			// A failure after the spend gives the approval back, once, and only
			// to the token that holds it.
			var reopened bool
			if err := tx.QueryRow(ctx,
				`SELECT registry.eid_flow_reopen($1::varchar(64), repeat('b', 64)::varchar(64))`, id).Scan(&reopened); err != nil || reopened {
				t.Fatalf("%s reopened a flow with the wrong token: %v %v", role, reopened, err)
			}
			if err := tx.QueryRow(ctx,
				`SELECT registry.eid_flow_reopen($1::varchar(64), repeat('a', 64)::varchar(64))`, id).Scan(&reopened); err != nil || !reopened {
				t.Fatalf("%s could not reopen the flow: %v %v", role, reopened, err)
			}
			if err := tx.QueryRow(ctx,
				`SELECT registry.eid_flow_consume($1::varchar(64), repeat('a', 64)::varchar(64))`, id).Scan(&outcome); err != nil || outcome != "ok" {
				t.Fatalf("%s could not consume the reopened flow: %q %v", role, outcome, err)
			}
			if !denied(t, tx, `SELECT count(*) FROM registry.eid_flows`) {
				t.Errorf("%s reads registry.eid_flows directly; only the functions should reach it", role)
			}
		})
	}
}

// The id_token signing key (00116): no role but the login role reads the
// table, and the private column is not reachable through the function the
// workspace and operator roles are given for the public half.
func TestTheSigningKeyIsPublishedOnlyThroughItsFunction(t *testing.T) {
	pool := registryPool(t)
	ctx := context.Background()
	for _, role := range []string{"gerege_nexus_workspace"} {
		t.Run(role, func(t *testing.T) {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if _, err := tx.Exec(ctx, `SET LOCAL ROLE `+role); err != nil {
				t.Fatalf("become %s: %v", role, err)
			}
			if !denied(t, tx, `SELECT count(*) FROM registry.oauth2_signing_keys`) {
				t.Errorf("%s reads registry.oauth2_signing_keys directly", role)
			}
			if _, err := tx.Exec(ctx, `SELECT kid, public_key_pem FROM registry.oauth2_signing_keys_public()`); err != nil {
				t.Errorf("%s cannot list the published keys: %v", role, err)
			}
		})
	}

	var columns []string
	rows, err := pool.Query(ctx, `
		SELECT unnest(proargnames) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		 WHERE n.nspname = 'registry' AND p.proname = 'oauth2_signing_keys_public'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		columns = append(columns, c)
	}
	rows.Close()
	for _, c := range columns {
		if c == "private_key_pem" {
			t.Error("registry.oauth2_signing_keys_public() returns the private key")
		}
	}
}
