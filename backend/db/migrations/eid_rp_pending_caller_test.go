/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package migrations_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// What 00127 did: a bound session writes a new eID record, never over a live
// one somebody else's sign-in is verified against.
//
// The platform path is entered the way production enters it: the connection is
// gerege_nexus_api (SET LOCAL SESSION AUTHORIZATION, so the role GUC is 'none'
// exactly as after dbguard's set_config), and binding is dbguard's own
// set_config('role', …) on top. As the superuser TEST_DATABASE_URL connects
// as, every call is the platform path and checks nothing.

const (
	pendingPut = `SELECT registry.eid_rp_pending_put($1::varchar(64), $2::jsonb, NOW() + $3::interval)`
	pendingGet = `SELECT registry.eid_rp_pending_get($1::varchar(64))::jsonb ->> 'RPChallenge'`
)

// onPlatformPath makes the transaction the API login with no binding.
func onPlatformPath(t *testing.T, tx pgx.Tx) {
	t.Helper()
	if _, err := tx.Exec(context.Background(), `SET LOCAL SESSION AUTHORIZATION `+apiRole); err != nil {
		t.Fatalf("become %s: %v", apiRole, err)
	}
	bindRole(t, tx, "none")
}

// bindRole sets the role the way dbguard's bindStatement does.
func bindRole(t *testing.T, tx pgx.Tx, role string) {
	t.Helper()
	if _, err := tx.Exec(context.Background(), `SELECT set_config('role', $1, true)`, role); err != nil {
		t.Fatalf("bind %s: %v", role, err)
	}
}

func challengeOf(t *testing.T, tx pgx.Tx, session string) string {
	t.Helper()
	var got *string
	if err := tx.QueryRow(context.Background(), pendingGet, session).Scan(&got); err != nil {
		t.Fatalf("read the eID record: %v", err)
	}
	if got == nil {
		return ""
	}
	return *got
}

func TestABoundSessionCannotReplaceALiveEIDRecord(t *testing.T) {
	pool := registryPool(t)
	ctx := context.Background()

	for _, role := range []string{"gerege_nexus_workspace"} {
		t.Run(role, func(t *testing.T) {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()

			workspace, _ := twoWorkspaces(t, tx)
			user, _ := twoPeople(t, tx)
			stamp := time.Now().UnixNano()
			live := fmt.Sprintf("pending-caller-live-%d", stamp)
			dead := fmt.Sprintf("pending-caller-dead-%d", stamp)
			fresh := fmt.Sprintf("pending-caller-fresh-%d", stamp)

			// A citizen starts signing in: /auth/eid/start, no session.
			onPlatformPath(t, tx)
			if _, err := tx.Exec(ctx, pendingPut, live, `{"RPChallenge":"platform"}`, "1 minute"); err != nil {
				t.Fatalf("the platform path could not record an eID session: %v", err)
			}
			if _, err := tx.Exec(ctx, pendingPut, dead, `{"RPChallenge":"platform"}`, "-1 minute"); err != nil {
				t.Fatalf("the platform path could not record an eID session: %v", err)
			}

			// Module code in a workspace that has the id
			// off the screen.
			bindRole(t, tx, role)
			bindSession(t, tx, workspace, user)
			if !denied(t, tx, pendingPut, live, `{"RPChallenge":"forged"}`, "1 minute") {
				t.Errorf("%s replaced a live eID record it did not write", role)
			}
			// The finish of a link (/profile/identities/eid, /me/eid) still
			// reads the record the public start wrote, and it is the original.
			if got := challengeOf(t, tx, live); got != "platform" {
				t.Errorf("%s reads the live record's challenge as %q, want \"platform\"", role, got)
			}
			// A signature ceremony's own start: a new id, and one that is dead.
			if _, err := tx.Exec(ctx, pendingPut, fresh, `{"RPChallenge":"bound"}`, "1 minute"); err != nil {
				t.Fatalf("%s could not record a new eID session: %v", role, err)
			}
			if _, err := tx.Exec(ctx, pendingPut, dead, `{"RPChallenge":"bound"}`, "1 minute"); err != nil {
				t.Fatalf("%s could not reuse an expired record: %v", role, err)
			}
			if got := challengeOf(t, tx, dead); got != "bound" {
				t.Errorf("the expired record reads %q after %s rewrote it, want \"bound\"", got, role)
			}

			// The platform path is as it was: it may replace any record.
			bindRole(t, tx, "none")
			bindSession(t, tx, "", "")
			if _, err := tx.Exec(ctx, pendingPut, fresh, `{"RPChallenge":"platform-again"}`, "1 minute"); err != nil {
				t.Fatalf("the platform path could not replace a record: %v", err)
			}
			if got := challengeOf(t, tx, fresh); got != "platform-again" {
				t.Errorf("the platform path's replacement reads %q", got)
			}
		})
	}
}
