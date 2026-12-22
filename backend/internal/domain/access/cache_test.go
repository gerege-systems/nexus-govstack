package access_test

import (
	"context"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/access"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// seedMember leaves one workspace holding one member with one role, and returns
// the ids plus a way to grant that role a permission.
func seedMember(t *testing.T, pool *pgxpool.Pool) (workspaceID, userID, roleID, permission string) {
	t.Helper()
	ctx := context.Background()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]

	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.workspaces (name, slug) VALUES ($1,$1) RETURNING id::text`,
		"rbactest-"+suffix).Scan(&workspaceID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id=$1`, workspaceID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, userID)
	})

	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1,'x','t') RETURNING id::text`,
		"rbactest-"+suffix+"@example.mn").Scan(&userID); err != nil {
		t.Fatal(err)
	}
	var memberID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1,$2) RETURNING id::text`,
		workspaceID, userID).Scan(&memberID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO workspace.roles (workspace_id, code, name) VALUES ($1,'cachetest','Cache Test') RETURNING id::text`,
		workspaceID).Scan(&roleID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO workspace.member_roles (member_id, role_id) VALUES ($1,$2)
		 ON CONFLICT DO NOTHING`, memberID, roleID); err != nil {
		t.Fatal(err)
	}

	// The permission is created here rather than borrowed from the seeded set:
	// migrations seed three, and every other code in the platform is registered
	// by the app installer when a module is installed. A test that reached for
	// contacts.read passed or failed on whether an app happened to be installed
	// in whichever database it was pointed at.
	permission = "cachetest." + suffix
	if _, err := pool.Exec(ctx,
		`INSERT INTO registry.permissions (code, name) VALUES ($1,$1)`, permission); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.permissions WHERE code=$1`, permission)
	})
	return workspaceID, userID, roleID, permission
}

// openPool is the superuser, for fixtures; the permission store under test runs
// on testutil.AppPool, bound to the member's workspace.
func openPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testutil.DB(t)
	return pool
}

// The grant is cached, so revoking one has to be announced. This is the test
// that matters: without the invalidation an administrator takes a permission
// away, the screen says it is gone, and the member keeps using it.
func TestRevokingAPermissionTakesEffectOnceTheWorkspaceIsInvalidated(t *testing.T) {
	pool := openPool(t)
	workspaceID, userID, roleID, permission := seedMember(t, pool)
	ctx := context.Background()
	// Asked as RequirePermission asks it: the member's request, in its workspace.
	acting, app := testutil.AsWorkspace(t, workspaceID, userID)
	store := access.NewSQLPermissionStore(app)

	grant := func() {
		if _, err := pool.Exec(ctx,
			`INSERT INTO workspace.role_permissions (role_id, permission_id)
			 SELECT $1, id FROM registry.permissions WHERE code=$2 ON CONFLICT DO NOTHING`,
			roleID, permission); err != nil {
			t.Fatal(err)
		}
	}
	revoke := func() {
		if _, err := pool.Exec(ctx,
			`DELETE FROM workspace.role_permissions WHERE role_id=$1`, roleID); err != nil {
			t.Fatal(err)
		}
	}

	grant()
	access.InvalidateWorkspace(workspaceID)
	perms, err := store.GetUserPermissions(acting, workspaceID, userID)
	if err != nil {
		t.Fatal(err)
	}
	if !perms[permission] {
		t.Fatal("the granted permission was not returned")
	}

	// Revoked in the database, but nothing has told the cache.
	revoke()
	stale, err := store.GetUserPermissions(acting, workspaceID, userID)
	if err != nil {
		t.Fatal(err)
	}
	if !stale[permission] {
		t.Log("the revocation was already visible; the entry had expired")
	}

	access.InvalidateWorkspace(workspaceID)
	fresh, err := store.GetUserPermissions(acting, workspaceID, userID)
	if err != nil {
		t.Fatal(err)
	}
	if fresh[permission] {
		t.Error("the permission survived the workspace being invalidated")
	}
}

// The cached map goes out to callers that hold on to it for the length of a
// request. If they shared one, a handler that wrote to it would be granting a
// permission to everybody else holding the same entry.
func TestCallersCannotWriteIntoEachOthersGrants(t *testing.T) {
	pool := openPool(t)
	workspaceID, userID, roleID, permission := seedMember(t, pool)
	ctx := context.Background()
	// Asked as RequirePermission asks it: the member's request, in its workspace.
	acting, app := testutil.AsWorkspace(t, workspaceID, userID)
	store := access.NewSQLPermissionStore(app)

	if _, err := pool.Exec(ctx,
		`INSERT INTO workspace.role_permissions (role_id, permission_id)
		 SELECT $1, id FROM registry.permissions WHERE code=$2 ON CONFLICT DO NOTHING`,
		roleID, permission); err != nil {
		t.Fatal(err)
	}
	access.InvalidateWorkspace(workspaceID)

	first, err := store.GetUserPermissions(acting, workspaceID, userID)
	if err != nil {
		t.Fatal(err)
	}
	first[permission+".written"] = true // a caller mutating what it was handed

	second, err := store.GetUserPermissions(acting, workspaceID, userID)
	if err != nil {
		t.Fatal(err)
	}
	if second[permission+".written"] {
		t.Error("one caller's write to its grant map reached the next caller")
	}
}
