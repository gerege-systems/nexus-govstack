package access

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

func joinPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return testutil.DB(t)
}

// member makes a person, a team workspace and a membership between them.
func member(t *testing.T, pool *pgxpool.Pool) (userID, orgID string) {
	t.Helper()
	ctx := context.Background()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1,'x',$2) RETURNING id::text`,
		"member-"+suffix+"@example.mn", "Гишүүн "+suffix).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, userID) })
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`, "org-"+suffix).Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id=$1`, orgID) })
	if _, err := pool.Exec(ctx,
		`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid, $2::uuid)`, orgID, userID); err != nil {
		t.Fatal(err)
	}
	return userID, orgID
}

// guardedJoinPool is a pool with the session guard installed, as production runs.
func guardedJoinPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(testutil.DSN(t))
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	guard := &dbguard.Guard{}
	guard.Install(cfg)
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	probeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := guard.Probe(probeCtx, pool); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if !guard.Enabled() {
		testutil.Skip(t, "the test database carries no row-level security policies")
	}
	return pool
}

// actingIn is what auth.Middleware builds for a session acting in one workspace.
func actingIn(userID, workspaceID string, allowed ...string) context.Context {
	ctx := nexus.WithUser(context.Background(), nexus.UserClaims{UserID: userID, WorkspaceID: workspaceID})
	ctx = nexus.WithWorkspaceID(ctx, workspaceID)
	return nexus.WithAllowedWorkspaces(ctx, allowed)
}
