/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package directory_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/directory"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Deactivating somebody ends their sessions in that workspace at once, and
// only there: the same person's session in another workspace carries on.
func TestDeactivatingAMemberRevokesItsSessions(t *testing.T) {
	ctx := context.Background()
	dsn := testutil.DSN(t)
	pool := testutil.DB(t)

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	var userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1,'x','t') RETURNING id::text`,
		"dirtest-"+suffix+"@example.mn").Scan(&userID); err != nil {
		t.Fatal(err)
	}
	workspaces := make([]string, 2)
	members := make([]string, 2)
	for i := range workspaces {
		if err := pool.QueryRow(ctx,
			`INSERT INTO registry.workspaces (name, slug) VALUES ($1,$1) RETURNING id::text`,
			"dirtest-"+suffix+"-"+string(rune('a'+i))).Scan(&workspaces[i]); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx,
			`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1,$2) RETURNING id::text`,
			workspaces[i], userID).Scan(&members[i]); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, id := range workspaces {
			_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id=$1`, id)
		}
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, userID)
	})

	store := auth.NewSessionStore(pool, 12*time.Hour)
	here, _, err := store.Create(ctx, userID, workspaces[0], "password", "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	elsewhere, _, err := store.Create(ctx, userID, workspaces[1], "password", "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}

	// SetActive runs on the request path as dbguard binds it: the workspace role,
	// with the workspace in app.current_workspace. On the superuser pool RLS
	// is bypassed, so a policy that let the UPDATE touch no session would read
	// as success. This pool binds every connection the way dbguard does.
	appPool := workspacePool(t, dsn, workspaces[0], userID)
	var visible int
	if err := appPool.QueryRow(ctx,
		`SELECT count(*) FROM workspace.sessions WHERE user_id = $1::uuid`, userID).Scan(&visible); err != nil {
		t.Fatal(err)
	}
	if visible != 1 {
		t.Fatalf("the workspace role sees %d of this person's sessions, want only the one in its workspace: the pool is not bound as the app is", visible)
	}

	changed, err := directory.New(appPool).SetActive(ctx, workspaces[0], members[0], false)
	if err != nil || !changed {
		t.Fatalf("SetActive changed=%v err=%v", changed, err)
	}

	var revoked bool
	if err := pool.QueryRow(ctx,
		`SELECT revoked_at IS NOT NULL FROM workspace.sessions WHERE token_hash = $1`,
		auth.HashSessionToken(here)).Scan(&revoked); err != nil {
		t.Fatal(err)
	}
	if !revoked {
		t.Error("the session in the workspace that deactivated them is still live")
	}
	if _, err := store.Resolve(ctx, elsewhere); err != nil {
		t.Errorf("the session in the other workspace ended too: %v", err)
	}

	// Reactivating revokes nothing further and reports the change.
	if changed, err := directory.New(appPool).SetActive(ctx, workspaces[0], members[0], true); err != nil || !changed {
		t.Fatalf("reactivate changed=%v err=%v", changed, err)
	}
}

// workspacePool is a pool whose every connection is bound as dbguard binds a
// request in one workspace (kernel/dbguard bindStatement): role
// gerege_nexus_workspace, app.current_workspace, app.current_user.
func workspacePool(t *testing.T, dsn, workspaceID, userID string) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, `SELECT set_config('role', 'gerege_nexus_workspace', false), `+
			`set_config('app.current_workspace', $1, false), set_config('app.allowed_workspaces', '', false), `+
			`set_config('app.current_user', $2, false)`, workspaceID, userID)
		return err
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// Audit №32: the roster is capped, so one call cannot pull every membership an
// workspace (or a session across many) holds.
func TestThePeopleListIsCapped(t *testing.T) {
	ctx := context.Background()
	pool := testutil.DB(t)

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	var workspaceID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.workspaces (name, slug) VALUES ($1,$1) RETURNING id::text`,
		"dircap-"+suffix).Scan(&workspaceID); err != nil {
		t.Fatal(err)
	}
	pattern := "dircap-" + suffix + "-%@example.mn"
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id=$1`, workspaceID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE email LIKE $1`, pattern)
	})
	if _, err := pool.Exec(ctx,
		`WITH u AS (
		    INSERT INTO registry.users (email, password_hash, name)
		    SELECT 'dircap-' || $2::varchar(20) || '-' || g || '@example.mn', 'x', 'n' || g
		      FROM generate_series(1, $3::int) g
		    RETURNING id)
		 INSERT INTO workspace.members (workspace_id, user_id) SELECT $1::uuid, id FROM u`,
		workspaceID, suffix, nexus.DirectoryPeopleLimit+5); err != nil {
		t.Fatal(err)
	}

	people, err := directory.New(pool).People(ctx, []string{workspaceID})
	if err != nil {
		t.Fatal(err)
	}
	if len(people) != nexus.DirectoryPeopleLimit {
		t.Fatalf("People returned %d rows, want the cap %d", len(people), nexus.DirectoryPeopleLimit)
	}
}

// A member past People's cap is still answered for, as the workspace role binds a
// request: IsActiveMember is one lookup with no cap, a deactivated membership
// is not active there or in Member, and somebody else's member is nobody.
func TestIsActiveMemberAnswersPastTheCapAndSeesDeactivation(t *testing.T) {
	ctx := context.Background()
	dsn := testutil.DSN(t)
	pool := testutil.DB(t)

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	var workspaceID, otherID string
	for i, slot := range []*string{&workspaceID, &otherID} {
		if err := pool.QueryRow(ctx,
			`INSERT INTO registry.workspaces (name, slug) VALUES ($1,$1) RETURNING id::text`,
			"dirmember-"+suffix+"-"+string(rune('a'+i))).Scan(slot); err != nil {
			t.Fatal(err)
		}
	}
	pattern := "dirmember-" + suffix + "-%@example.mn"
	t.Cleanup(func() {
		for _, id := range []string{workspaceID, otherID} {
			_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id=$1`, id)
		}
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE email LIKE $1`, pattern)
	})
	if _, err := pool.Exec(ctx,
		`WITH u AS (
		    INSERT INTO registry.users (email, password_hash, name)
		    SELECT 'dirmember-' || $2::varchar(20) || '-' || g || '@example.mn', 'x', 'n' || g
		      FROM generate_series(1, $3::int) g
		    RETURNING id)
		 INSERT INTO workspace.members (workspace_id, user_id) SELECT $1::uuid, id FROM u`,
		workspaceID, suffix, nexus.DirectoryPeopleLimit+5); err != nil {
		t.Fatal(err)
	}
	var stranger string
	if err := pool.QueryRow(ctx,
		`WITH u AS (
		    INSERT INTO registry.users (email, password_hash, name)
		    VALUES ('dirmember-' || $2::varchar(20) || '-other@example.mn', 'x', 'other')
		    RETURNING id)
		 INSERT INTO workspace.members (workspace_id, user_id) SELECT $1::uuid, id FROM u
		 RETURNING user_id::text`,
		otherID, suffix).Scan(&stranger); err != nil {
		t.Fatal(err)
	}

	// Somebody the capped roster leaves out. Read as the owner: which rows the
	// cap cuts is the query's order, not the role's.
	people, err := directory.New(pool).People(ctx, []string{workspaceID})
	if err != nil {
		t.Fatal(err)
	}
	listed := make([]string, 0, len(people))
	for _, user := range people {
		listed = append(listed, user.UserID)
	}
	var beyond, beyondMember string
	if err := pool.QueryRow(ctx,
		`SELECT user_id::text, id::text FROM workspace.members
		  WHERE workspace_id = $1 AND NOT (user_id = ANY ($2::uuid[])) LIMIT 1`,
		workspaceID, listed).Scan(&beyond, &beyondMember); err != nil {
		t.Fatalf("find a member People left out: %v", err)
	}

	appPool := workspacePool(t, dsn, workspaceID, "")
	check := directory.NewMemberCheck(appPool)
	if ok, err := check.IsActiveMember(ctx, workspaceID, beyond); err != nil || !ok {
		t.Fatalf("a member past the cap: active=%v err=%v, want true", ok, err)
	}
	if ok, err := check.IsActiveMember(ctx, workspaceID, stranger); err != nil || ok {
		t.Fatalf("another workspace's member: active=%v err=%v, want false", ok, err)
	}
	if ok, err := check.IsActiveMember(ctx, otherID, stranger); err != nil || ok {
		t.Fatalf("a member of a workspace the session is not bound to: active=%v err=%v, want false", ok, err)
	}
	if ok, err := check.IsActiveMember(ctx, workspaceID, "not-a-uuid"); err != nil || ok {
		t.Fatalf("a malformed id: active=%v err=%v, want false and no error", ok, err)
	}

	dir := directory.New(appPool)
	if changed, err := dir.SetActive(ctx, workspaceID, beyondMember, false); err != nil || !changed {
		t.Fatalf("deactivate: changed=%v err=%v", changed, err)
	}
	if ok, err := check.IsActiveMember(ctx, workspaceID, beyond); err != nil || ok {
		t.Fatalf("a deactivated member: active=%v err=%v, want false", ok, err)
	}
	member, err := dir.Member(ctx, workspaceID, beyondMember)
	if err != nil {
		t.Fatal(err)
	}
	if member.Active || member.UserID != beyond {
		t.Fatalf("Membership of a deactivated member = %+v, want Active false", member)
	}
}
