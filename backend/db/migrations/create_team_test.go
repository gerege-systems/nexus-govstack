package migrations_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// A session creates a team for its own person only, who becomes its owner
// (root) and an administrator.
func TestCreateTeamMakesTheSessionsUserItsOwnerAndAdmin(t *testing.T) {
	pool := schemaPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	me, stranger := twoPeople(t, tx)
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE gerege_nexus_workspace`); err != nil {
		t.Fatalf("become the workspace role: %v", err)
	}
	bindSession(t, tx, "", me)
	const create = `SELECT registry.create_team($1::uuid, $2)::text`

	if !denied(t, tx, create, stranger, "Their team") {
		t.Error("a session created a team for somebody else")
	}
	nested, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = nested.Exec(ctx, create, me, "   ")
	_ = nested.Rollback(ctx)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "22023" {
		t.Errorf("a team without a name: want invalid_parameter_value, got %v", err)
	}
	var workspaceID string
	if err := tx.QueryRow(ctx, create, me, "Our team").Scan(&workspaceID); err != nil {
		t.Fatalf("a session could not create a team for its own person: %v", err)
	}

	if _, err := tx.Exec(ctx, `RESET ROLE`); err != nil {
		t.Fatal(err)
	}
	var admin, root bool
	var kind, name string
	if err := tx.QueryRow(ctx, `
		SELECT bool_or(r.code = 'admin'), bool_or(r.code = 'root'), min(t.type), min(t.name)
		  FROM workspace.members m
		  JOIN registry.workspaces t ON t.id = m.workspace_id
		  JOIN workspace.member_roles mr ON mr.member_id = m.id
		  JOIN workspace.roles r ON r.id = mr.role_id
		 WHERE m.workspace_id = $1::uuid AND m.user_id = $2::uuid`,
		workspaceID, me).Scan(&admin, &root, &kind, &name); err != nil {
		t.Fatal(err)
	}
	if !root || !admin || kind != "team" || name != "Our team" {
		t.Errorf("the creator holds root %v, admin %v in a %q named %q; want both in a team named Our team", root, admin, kind, name)
	}
	var audited bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM workspace.audit_events
		                 WHERE workspace_id = $1::uuid AND action = 'workspace.created' AND user_id = $2)`,
		workspaceID, me).Scan(&audited); err != nil {
		t.Fatal(err)
	}
	if !audited {
		t.Error("creating a team left no audit row in it")
	}
}
