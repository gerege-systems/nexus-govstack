package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
)

// A session's expiry is its lifetime added to the database's clock, because the
// database's NOW() is what it is compared with on every request.
//
// Two clocks cannot be told apart by waiting, so the test asks for the one
// thing only a single clock produces: created_at defaults to NOW() in the same
// statement, and an expiry taken from the same NOW() is that instant plus the
// lifetime to the microsecond. An expiry computed in this process never is.
func TestASessionExpiresOnTheDatabasesClock(t *testing.T) {
	pool := openPool(t)
	userID, workspaceID := seedMember(t, pool)
	const lifetime = 12 * time.Hour
	store := auth.NewSessionStore(pool, lifetime)
	ctx := context.Background()

	_, reported, err := store.Create(ctx, userID, workspaceID, "password", "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	var exact bool
	var stored time.Time
	if err := pool.QueryRow(ctx,
		`SELECT expires_at = created_at + $2::interval, expires_at FROM workspace.sessions WHERE user_id = $1`,
		userID, lifetime.String()).Scan(&exact, &stored); err != nil {
		t.Fatal(err)
	}
	if !exact {
		t.Error("the expiry is not the row's own created_at plus the lifetime: it came from another clock")
	}
	if !reported.Equal(stored) {
		t.Errorf("Create reported an expiry of %v, the row holds %v", reported, stored)
	}
}
