package migrate

import (
	"context"
	"errors"
	"testing"

	"github.com/pressly/goose/v3/lock"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// Two runs started together must not both apply the platform's migrations: the
// second waits for the first and, when its wait ends, fails saying why — and a
// run that finishes leaves the lock free for the next.
func TestAMigrationRunDoesNotStartBesideAnother(t *testing.T) {
	ctx := context.Background()
	dsn := testutil.DSN(t)
	pool := testutil.DB(t)
	opts := Options{Dir: "../../db/migrations"}

	// Another run, as far as the database can tell: a session holding the lock
	// goose's session locker takes.
	other, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire a connection: %v", err)
	}
	held := false
	letGo := func() {
		if held {
			_, _ = other.Exec(context.Background(), `SELECT pg_advisory_unlock($1::bigint)`, lock.DefaultLockID)
			held = false
		}
	}
	t.Cleanup(func() {
		letGo()
		other.Release()
	})
	if _, err := other.Exec(ctx, `SELECT pg_advisory_lock($1::bigint)`, lock.DefaultLockID); err != nil {
		t.Fatalf("take the migration lock: %v", err)
	}
	held = true

	// One probe and one retry a second later, not five minutes of them.
	probeSeconds, probeAttempts := lockProbeSeconds, lockProbeAttempts
	lockProbeSeconds, lockProbeAttempts = 1, 1
	t.Cleanup(func() { lockProbeSeconds, lockProbeAttempts = probeSeconds, probeAttempts })

	err = Run(ctx, dsn, opts, "up")
	if !errors.Is(err, errLockHeld) {
		t.Fatalf("a run beside another answered %v, want errLockHeld", err)
	}

	// `version` only reads, and the deploy asks it while nothing else runs: it
	// does not wait for the lock.
	if err := Run(ctx, dsn, opts, "version"); err != nil {
		t.Fatalf("version beside a running migration: %v", err)
	}

	letGo()
	if err := Run(ctx, dsn, opts, "up"); err != nil {
		t.Fatalf("a run after the other finished: %v", err)
	}

	// The run released what it took: the lock is free again.
	var free bool
	if err := other.QueryRow(ctx, `SELECT pg_try_advisory_lock($1::bigint)`, lock.DefaultLockID).Scan(&free); err != nil {
		t.Fatalf("probe the migration lock: %v", err)
	}
	if !free {
		t.Fatal("a finished run left the migration lock held")
	}
	held = true
}

// The platform's own migrations wait for a lock no longer than a module's do.
func TestMigrationSessionsBoundTheirLockWait(t *testing.T) {
	db, err := openForMigration(testutil.DSN(t))
	if err != nil {
		t.Fatalf("open the database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	var timeout string
	if err := db.QueryRowContext(context.Background(), `SHOW lock_timeout`).Scan(&timeout); err != nil {
		testutil.Skip(t, "TEST_DATABASE_URL is unreachable: "+err.Error())
	}
	if timeout != migrationLockTimeout {
		t.Fatalf("a migration session's lock_timeout is %q, want %q", timeout, migrationLockTimeout)
	}
}
