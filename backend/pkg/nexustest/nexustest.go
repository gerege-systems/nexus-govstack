/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package nexustest is the test kit for modules written against pkg/nexus.
//
// Every distribution that tested its tables against the real policies wrote the
// same forty lines: connect as the superuser, set_config the role and the
// app.* settings the way dbguard does, seed a workspace, roll back. Each
// copy drifted a little from dbguard — one forgot app.allowed_workspaces, one
// bound the session rather than the transaction and leaked the role into the
// next test — and a test that binds differently from production proves less
// than it claims. This is that code once, next to the binding it imitates.
//
//	pool := nexustest.Open(t)          // TEST_DATABASE_URL, or the test is skipped
//	tx := nexustest.Tx(t, pool)        // rolled back when the test ends
//	ws, alice := nexustest.NewWorkspace(t, tx), nexustest.NewUser(t, tx)
//	nexustest.AddMember(t, tx, ws, alice, "myapp.read")
//	nexustest.AsWorkspace(t, tx, ws, alice)
//	// … the module's store, given nexustest.DB(tx), now sees what alice's
//	// request would see, through the same row-level policies.
//
// The database is a real one: the core's migrations applied (Migrate does it),
// and the test connected as a role that may SET ROLE to the platform's roles —
// the superuser, in every CI job this repository runs. A test that stayed the
// superuser would bypass every policy and pass whatever they said, which is why
// every query a test means to prove anything with goes after an As… call.
package nexustest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/migrate"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// The roles dbguard binds (internal/platform/dbguard). Repeated rather than
// imported: they are names in the database, created by migrations 00079 and
// 00115, and a module's own policies are written against these same strings.
const (
	workspaceRole = "gerege_nexus_workspace"
	loginRole     = "gerege_nexus_api"
)

// Open connects to TEST_DATABASE_URL and closes the pool when the test ends.
// Without the variable the test is skipped, so `go test ./...` on a laptop with
// no database still passes.
//
// It does not migrate. A database the core's schema has not reached fails the
// test with the remedy rather than every query failing with a missing table.
func Open(t testing.TB) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatalf("nexustest: TEST_DATABASE_URL: %v", err)
	}
	// The platform's clock, as dbguard sets it on every pool it configures:
	// a `created_at::date` in a test reads the same calendar production does.
	cfg.ConnConfig.RuntimeParams["timezone"] = nexus.TimezoneName()
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatalf("nexustest: connect: %v", err)
	}
	t.Cleanup(pool.Close)

	var migrated bool
	if err := pool.QueryRow(context.Background(),
		`SELECT to_regclass('workspace.members') IS NOT NULL`).Scan(&migrated); err != nil {
		t.Fatalf("nexustest: %v", err)
	}
	if !migrated {
		t.Fatal("nexustest: the core's schema is not applied to TEST_DATABASE_URL; " +
			"call nexustest.Migrate first, or run `go run ./cmd/migrate up` against it")
	}
	return pool
}

var migrated struct {
	sync.Mutex
	done bool
}

// Migrate applies the core's migrations, the core's own modules and modules
// (by app id, as pkg/migrate.Options.Modules takes them) to TEST_DATABASE_URL,
// through pkg/migrate — the same path a distribution's cmd/migrate takes, so the
// API role ends up with exactly the privileges it has in production.
//
// Once per test process: the first call's modules are the ones applied. A
// package that needs a module's schema passes it on every call, which costs
// nothing after the first.
//
// The core's migrations are read from this package's own source tree (the
// module cache, for a distribution). A test binary built with -trimpath has no
// such path and fails here; migrate with cmd/migrate before the tests instead.
func Migrate(t testing.TB, modules map[string]fs.FS) {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	migrated.Lock()
	defer migrated.Unlock()
	if migrated.done {
		return
	}
	_, file, _, ok := runtime.Caller(0)
	dir := filepath.Join(filepath.Dir(file), "..", "..", "db", "migrations")
	if _, err := os.Stat(dir); !ok || err != nil {
		t.Fatalf("nexustest: the core's migrations are not at %s (built with -trimpath?)", dir)
	}
	if err := migrate.Run(context.Background(), url, migrate.Options{Dir: dir, Modules: modules}, "up"); err != nil {
		t.Fatalf("nexustest: migrate: %v", err)
	}
	migrated.done = true
}

// Tx begins a transaction that is rolled back when the test ends, so whatever a
// test writes — rows, tables, policies — is gone afterwards and tests sharing
// one database do not see each other.
func Tx(t testing.TB, pool *pgxpool.Pool) pgx.Tx {
	t.Helper()
	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatalf("nexustest: begin: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}

// DB hands a module the test's transaction as its nexus.DB. A module's own
// Begin and BeginTx become savepoints, so its transactions commit into the
// test's and are rolled back with it.
//
// One transaction is one connection: the store must not be called from two
// goroutines at once, which a test driving it request by request never does.
func DB(tx pgx.Tx) nexus.DB { return txDB{tx} }

type txDB struct{ pgx.Tx }

func (d txDB) BeginTx(ctx context.Context, _ pgx.TxOptions) (pgx.Tx, error) { return d.Begin(ctx) }

// bindStatement is dbguard's, with is_local true: the binding ends with the
// test's transaction instead of staying on a pooled connection.
const bindStatement = `SELECT set_config('role', $1, true), ` +
	`set_config('app.current_workspace', $2, true), set_config('app.allowed_workspaces', $3, true), ` +
	`set_config('app.current_user', $4, true)`

// bind sets all four, as dbguard does. allowed is the read set (a session that
// reads across workspaces, nexus.WithAllowedWorkspaces); empty means only
// the acting one.
func bind(ctx context.Context, tx pgx.Tx, role, workspaceID string, allowed []string, userID string) error {
	literal := ""
	if len(allowed) > 0 {
		literal = "{" + strings.Join(allowed, ",") + "}"
	}
	_, err := tx.Exec(ctx, bindStatement, role, workspaceID, literal, userID)
	return err
}

// AsWorkspace binds the transaction the way dbguard binds a request acting in an
// workspace: the workspace role, app.current_workspace, and app.current_user.
// userID may be empty for a policy that does not read it.
func AsWorkspace(t testing.TB, tx pgx.Tx, workspaceID, userID string) {
	t.Helper()
	if err := bind(context.Background(), tx, workspaceRole, workspaceID, nil, userID); err != nil {
		t.Fatalf("nexustest: bind as workspace %s: %v", workspaceID, err)
	}
}

// AsUser binds it the way dbguard binds a person acting for themselves (a
// nexus.UserApp route): the workspace role with no workspace, so every workspace
// policy matches nothing and only rows keyed on app.current_user are readable.
func AsUser(t testing.TB, tx pgx.Tx, userID string) {
	t.Helper()
	if err := bind(context.Background(), tx, workspaceRole, "", nil, userID); err != nil {
		t.Fatalf("nexustest: bind as person %s: %v", userID, err)
	}
}

// AsPlatform binds it the way dbguard binds a request with no caller — the
// sign-in, a public landing, a sweep: the login role, which reaches the
// protected tables through their `platform_path` policies (00115).
//
// On a database that predates 00115 there is no such role and the test stays
// the role it connected as, which is what production did then.
func AsPlatform(t testing.TB, tx pgx.Tx) {
	t.Helper()
	if err := bindPlatform(context.Background(), tx); err != nil {
		t.Fatalf("nexustest: bind as the platform: %v", err)
	}
}

func bindPlatform(ctx context.Context, tx pgx.Tx) error {
	var role string
	if err := tx.QueryRow(ctx, `SELECT CASE WHEN EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)
	                                        THEN $1 ELSE 'none' END`, loginRole).Scan(&role); err != nil {
		return err
	}
	return bind(ctx, tx, role, "", nil, "")
}

// asOwner runs fn as the role the test connected as — the fixtures write where
// the policies would refuse a workspace — and puts the binding back afterwards, so
// a fixture called between two queries does not change what the second sees.
func asOwner(t testing.TB, tx pgx.Tx, fn func(ctx context.Context) error) {
	t.Helper()
	ctx := context.Background()
	var role, workspace, allowed, user string
	if err := tx.QueryRow(ctx, `SELECT current_setting('role'),
	        coalesce(current_setting('app.current_workspace', true), ''),
	        coalesce(current_setting('app.allowed_workspaces', true), ''),
	        coalesce(current_setting('app.current_user', true), '')`).Scan(&role, &workspace, &allowed, &user); err != nil {
		t.Fatalf("nexustest: read the binding: %v", err)
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('role', 'none', true)`); err != nil {
		t.Fatalf("nexustest: reset the role: %v", err)
	}
	if err := fn(ctx); err != nil {
		t.Fatalf("nexustest: %v", err)
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('role', $1, true), set_config('app.current_workspace', $2, true),
	        set_config('app.allowed_workspaces', $3, true), set_config('app.current_user', $4, true)`,
		role, workspace, allowed, user); err != nil {
		t.Fatalf("nexustest: restore the binding: %v", err)
	}
}

func suffix() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// NewUser creates an account in registry.users and returns its id. It has no
// password anybody could sign in with and no e-ID link.
func NewUser(t testing.TB, tx pgx.Tx) string {
	t.Helper()
	var id string
	asOwner(t, tx, func(ctx context.Context) error {
		s := suffix()
		return tx.QueryRow(ctx, `INSERT INTO registry.users (email, password_hash, name)
		                         VALUES ($1, '!', $2) RETURNING id::text`,
			"nexustest-"+s+"@example.invalid", "Test "+s).Scan(&id)
	})
	return id
}

// NewWorkspace creates a workspace in registry.workspaces and returns its id —
// the value AsWorkspace and nexus.WorkspaceID speak of.
func NewWorkspace(t testing.TB, tx pgx.Tx) string {
	t.Helper()
	var id string
	asOwner(t, tx, func(ctx context.Context) error {
		s := suffix()
		return tx.QueryRow(ctx, `INSERT INTO registry.workspaces (slug, name) VALUES ($1, $2) RETURNING id::text`,
			"nexustest-"+s, "Test "+s).Scan(&id)
	})
	return id
}

// NewHome creates userID's personal home workspace (kind 'personal', owned by them,
// as the core makes it on first sign-in) and returns its id.
func NewHome(t testing.TB, tx pgx.Tx, userID string) string {
	t.Helper()
	var id string
	asOwner(t, tx, func(ctx context.Context) error {
		return tx.QueryRow(ctx, `INSERT INTO registry.workspaces (slug, name, type, owner_user_id)
		                         VALUES ($1, 'Home', 'personal', $2::uuid) RETURNING id::text`,
			"home-"+suffix(), userID).Scan(&id)
	})
	return id
}

// AddMember makes userID a member of workspaceID holding permissions, through
// the platform's own tables: a membership, a role of its own in that
// workspace, and the permission codes on it (created in the registry if this
// database has never heard of them). Permissions reads them back the way the
// platform's permission store does.
func AddMember(t testing.TB, tx pgx.Tx, workspaceID, userID string, permissions ...string) {
	t.Helper()
	asOwner(t, tx, func(ctx context.Context) error {
		var member, role string
		if err := tx.QueryRow(ctx, `INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1, $2)
		                            RETURNING id::text`, workspaceID, userID).Scan(&member); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO workspace.roles (workspace_id, code, name) VALUES ($1, $2, 'Test')
		                            RETURNING id::text`, workspaceID, "nexustest-"+suffix()).Scan(&role); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO workspace.member_roles (member_id, role_id) VALUES ($1, $2)`,
			member, role); err != nil {
			return err
		}
		for _, code := range permissions {
			if _, err := tx.Exec(ctx, `
				WITH p AS (
				    INSERT INTO registry.permissions (code, name) VALUES ($1, $1)
				    ON CONFLICT (code) DO UPDATE SET code = EXCLUDED.code RETURNING id)
				INSERT INTO workspace.role_permissions (role_id, permission_id) SELECT $2, id FROM p`,
				code, role); err != nil {
				return err
			}
		}
		return nil
	})
}

// Permissions is the platform's permission lookup (membership → roles →
// permissions) on the test's transaction, without the platform's cache: a
// grant AddMember has just written is visible to the next request.
func Permissions(tx pgx.Tx) nexus.PermissionStore { return permissionStore{tx} }

type permissionStore struct{ tx pgx.Tx }

func (s permissionStore) GetUserPermissions(ctx context.Context, workspaceID, userID string) (map[string]bool, error) {
	rows, err := s.tx.Query(ctx,
		`SELECT p.code
		   FROM workspace.members m
		   JOIN workspace.member_roles mr ON mr.member_id = m.id
		   JOIN workspace.role_permissions rp ON rp.role_id = mr.role_id
		   JOIN registry.permissions p ON p.id = rp.permission_id
		   JOIN workspace.roles r ON r.id = mr.role_id AND r.workspace_id = m.workspace_id AND r.active
		  WHERE m.workspace_id = $1 AND m.user_id = $2 AND m.active`, workspaceID, userID)
	if err != nil {
		return nil, err
	}
	codes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	perms := make(map[string]bool, len(codes))
	for _, code := range codes {
		perms[code] = true
	}
	return perms, nil
}

// Provide installs impl as the capability T for the length of the test, and
// puts back whatever was provided before (or nothing) when it ends.
//
//	eid := &nexustest.EID{}
//	nexustest.Provide[nexus.EIDSigner](t, eid)
//
// Capabilities are process-wide, so a test that provides one must not run in
// parallel with another that provides the same T. T is an interface, as nearly
// every capability is: nexus.Provide removes one when handed a nil interface,
// and a nil func type is stored rather than removed.
func Provide[T any](t testing.TB, impl T) {
	t.Helper()
	previous, err := nexus.Capability[T]()
	nexus.Provide(impl)
	t.Cleanup(func() {
		if err != nil {
			var none T
			nexus.Provide(none)
			return
		}
		nexus.Provide(previous)
	})
}
