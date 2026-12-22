package audit_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/jackc/pgx/v5/pgxpool"
)

// purgeAuditRows removes this test's own rows.
//
// audit_events refuses DELETE since 00117 (only the workspace cascade passes), so
// the cleanup steps outside the triggers for one transaction. That needs the
// superuser the test database is reached as — which is also the only caller
// able to do it in production, and the hash chain is what records it.
func purgeAuditRows(ctx context.Context, pool *pgxpool.Pool, sql string, args ...any) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, sql, args...); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func openPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return testutil.DB(t)
}

// The event has to survive the process. Before audit_events existed it went to
// stdout and nowhere else, which meant "who read my data" had no answer at all.
func TestRecordPersistsToDatabase(t *testing.T) {
	pool := openPool(t)
	audit.UseDatabase(pool)
	t.Cleanup(func() { audit.UseDatabase(nil) })

	ctx := context.Background()
	const action = "test.audit_persisted"
	err := purgeAuditRows(ctx, pool, `DELETE FROM workspace.audit_events WHERE action = $1`, action)
	if err != nil {
		t.Fatalf("clean up before: %v", err)
	}
	t.Cleanup(func() {
		_ = purgeAuditRows(context.Background(), pool, `DELETE FROM workspace.audit_events WHERE action = $1`, action)
	})

	audit.Record(ctx, "", "device:abc", action, "unit_test", map[string]any{"reason": "coverage"})

	var count int
	var resource, userID, reason string
	err = pool.QueryRow(ctx,
		`SELECT count(*) OVER (), resource, user_id, details->>'reason'
		   FROM workspace.audit_events WHERE action = $1`, action).
		Scan(&count, &resource, &userID, &reason)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected exactly one row, got %d", count)
	}
	if resource != "unit_test" || userID != "device:abc" || reason != "coverage" {
		t.Fatalf("row does not match what was recorded: resource=%q user=%q reason=%q",
			resource, userID, reason)
	}
}

// A user id that is not a UUID has to be storable: the device handlers record
// "device:<id>" for an act nobody signed in for.
func TestRecordAcceptsNonUUIDActor(t *testing.T) {
	pool := openPool(t)
	audit.UseDatabase(pool)
	t.Cleanup(func() { audit.UseDatabase(nil) })

	ctx := context.Background()
	const action = "test.audit_non_uuid_actor"
	t.Cleanup(func() {
		_ = purgeAuditRows(context.Background(), pool, `DELETE FROM workspace.audit_events WHERE action = $1`, action)
	})

	audit.Record(ctx, "", "device:kiosk-7", action, "device", nil)

	var stored string
	if err := pool.QueryRow(ctx,
		`SELECT user_id FROM workspace.audit_events WHERE action = $1`, action).Scan(&stored); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if stored != "device:kiosk-7" {
		t.Fatalf("actor was not stored verbatim: %q", stored)
	}
}

// Recording must never be able to fail the act it is recording. With no pool at
// all — which is every test server and the window before UseDatabase is called
// — Record still writes its log line and returns.
func TestRecordWithoutDatabaseIsHarmless(t *testing.T) {
	audit.UseDatabase(nil)
	audit.Record(context.Background(), "", "someone", "test.no_database", "nothing", nil)
}

// An act that belongs to no workspace is still written down.
//
// The regression: two call sites passed the word "unknown" as the workspace, the
// column is uuid, and the insert was refused every time — so from 2026-08-08 no
// failed sign-in and no consent-before-the-account-is-known reached the audit
// table on any deployment. Nothing surfaced it: audit.Record logs the event
// before it stores it, so the line an operator would grep for was there, and
// the only trace of the loss was a WARN beside it.
//
// Asserted through Record rather than through the SQL, because the SQL was
// always right: persist has cast through NULLIF($1, ”) since it was written.
// What was wrong was the value handed to it, which is the shape of bug that
// lives at the call site and is invisible one layer down.
func TestAnActWithNoWorkspaceIsStillRecorded(t *testing.T) {
	pool := openPool(t)
	audit.UseDatabase(pool)
	t.Cleanup(func() { audit.UseDatabase(nil) })
	ctx := context.Background()

	action := "test.no_tenant." + uuid.NewString()[:12]
	audit.Record(ctx, audit.NoWorkspace, audit.Anonymous, action, "user",
		map[string]any{"email": "nobody@example.mn"})
	t.Cleanup(func() {
		_ = purgeAuditRows(context.Background(), pool, `DELETE FROM workspace.audit_events WHERE action = $1`, action)
	})

	var rows int
	var userID *string
	var workspaceID *string
	if err := pool.QueryRow(ctx,
		`SELECT count(*), max(user_id), max(workspace_id::text)
		   FROM workspace.audit_events WHERE action = $1`, action).
		Scan(&rows, &userID, &workspaceID); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("an act with no workspace left %d audit row(s), want one", rows)
	}
	if workspaceID != nil {
		t.Errorf("the row names workspace %q; it should name none", *workspaceID)
	}
	// And the person is still named as far as they are known, which is the
	// asymmetry the two constants exist to hold: user_id is text and stores the
	// word, workspace_id is a uuid and cannot.
	if userID == nil || *userID != audit.Anonymous {
		t.Errorf("the row's user is %v, want %q", userID, audit.Anonymous)
	}
}
