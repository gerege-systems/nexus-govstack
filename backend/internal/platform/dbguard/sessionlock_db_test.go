package dbguard_test

import (
	"context"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// sessionLockTestKey is this file's own advisory lock. Arbitrary; it only has
// to be a number nothing else in the test database takes.
const sessionLockTestKey int64 = 0x6E785F6C6B747374 // "nx_lktst"

// A connection whose unlock failed must not go back to the pool: it would keep
// the lock for as long as the pool kept it, and the sweep behind the lock would
// stop on every replica. An unlock that fails without breaking the connection
// is the case — here a context that has already ended, which pgx refuses
// before it writes a byte, leaving the session and its lock exactly as they
// were.
func TestALockThatCannotBeReleasedGoesWithItsConnection(t *testing.T) {
	pool := testutil.DB(t)
	ctx := context.Background()

	holder, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Release()
	var locked bool
	if err := holder.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, sessionLockTestKey).Scan(&locked); err != nil {
		t.Fatal(err)
	}
	if !locked {
		t.Fatal("the test's own lock was already held")
	}

	// A second session, pinned before the first is given up, so the pool
	// cannot hand the first one back: a session lock is re-entrant, and asking
	// from the session that holds it would prove nothing.
	waiter, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer waiter.Release()
	if err := waiter.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, sessionLockTestKey).Scan(&locked); err != nil {
		t.Fatal(err)
	}
	if locked {
		t.Fatal("a second session took a lock the first one holds; the test proves nothing")
	}

	ended, cancel := context.WithCancel(ctx)
	cancel()
	if err := dbguard.ReleaseSessionLock(ended, holder, sessionLockTestKey); err == nil {
		t.Fatal("an unlock that never ran was reported as a release")
	}
	if !holder.Conn().IsClosed() {
		t.Fatal("the connection is still open, with the lock on it, on its way back to the pool")
	}
	holder.Release()

	// The server drops a session's locks when it notices the session has gone,
	// which is its own moment rather than ours: wait for the lock itself, with
	// a bound, instead of guessing how long that takes.
	waitCtx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	if _, err := waiter.Exec(waitCtx, `SELECT pg_advisory_lock($1)`, sessionLockTestKey); err != nil {
		t.Fatalf("the lock outlived the connection that could not release it: %v", err)
	}

	// And the ordinary case: released, with the connection left as it was.
	if err := dbguard.ReleaseSessionLock(ctx, waiter, sessionLockTestKey); err != nil {
		t.Fatalf("a lock that was held could not be released: %v", err)
	}
	if waiter.Conn().IsClosed() {
		t.Fatal("a successful release closed its connection")
	}
	third, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer third.Release()
	if err := third.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, sessionLockTestKey).Scan(&locked); err != nil {
		t.Fatal(err)
	}
	if !locked {
		t.Fatal("the lock was reported released and is still held")
	}
	if err := dbguard.ReleaseSessionLock(ctx, third, sessionLockTestKey); err != nil {
		t.Fatal(err)
	}
}
