package eid

import (
	"context"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// The database store against a migrated database (CI's core-backend job runs
// cmd/migrate up first). Skipped without TEST_DATABASE_URL.
func TestPendingStoreKeepsAndExpiresRecords(t *testing.T) {
	ctx := context.Background()
	pool := testutil.DB(t)
	store := pendingStore{db: pool}
	id := "pendingstore-test-" + time.Now().Format("150405.000000000")
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM registry.eid_rp_pending WHERE session_id LIKE 'pendingstore-test-%'`)
	})

	if got, err := store.Get(ctx, id); err != nil || got != nil {
		t.Fatalf("an unknown session: %q %v", got, err)
	}
	if err := store.Put(ctx, id, []byte(`{"RPChallenge":"a"}`), time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(ctx, id, []byte(`{"RPChallenge":"b"}`), time.Minute); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(ctx, id); err != nil || string(got) != `{"RPChallenge": "b"}` {
		t.Fatalf("a rewritten record: %q %v", got, err)
	}
	expired := id + "-old"
	if err := store.Put(ctx, expired, []byte(`{}`), -time.Second); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(ctx, expired); err != nil || got != nil {
		t.Fatalf("an expired record was returned: %q %v", got, err)
	}
	SweepPending(ctx, pool)
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM registry.eid_rp_pending WHERE session_id = $1`, expired).Scan(&left); err != nil || left != 0 {
		t.Fatalf("the sweep left an expired record: %d %v", left, err)
	}
}

// A record's expiry is its ttl added to the database's clock, because
// eid_rp_pending_get compares expires_at with the database's now(). created_at
// defaults to now() in the same statement, so an expiry from the same clock is
// that instant plus the ttl to the microsecond; one computed in this process
// never is.
func TestAPendingRecordExpiresOnTheDatabasesClock(t *testing.T) {
	ctx := context.Background()
	pool := testutil.DB(t)
	id := "pendingstore-clock-" + time.Now().Format("150405.000000000")
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.eid_rp_pending WHERE session_id = $1`, id)
	})
	const ttl = 15 * time.Minute

	if err := (pendingStore{db: pool}).Put(ctx, id, []byte(`{"RPChallenge":"clock"}`), ttl); err != nil {
		t.Fatal(err)
	}
	var exact bool
	if err := pool.QueryRow(ctx,
		`SELECT expires_at = created_at + $2::interval FROM registry.eid_rp_pending WHERE session_id = $1`,
		id, ttl.String()).Scan(&exact); err != nil {
		t.Fatal(err)
	}
	if !exact {
		t.Error("the expiry is not the row's own created_at plus the ttl: it came from another clock")
	}
}
