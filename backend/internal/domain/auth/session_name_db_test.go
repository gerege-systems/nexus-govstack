package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
)

// An app shows who wrote what from the claims alone, so the name rides on the
// session lookup.
func TestTheClaimsCarryTheCallersName(t *testing.T) {
	pool := openPool(t)
	userID, workspaceID := seedMember(t, pool)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `UPDATE registry.users SET name='Болд Бат' WHERE id=$1`, userID); err != nil {
		t.Fatal(err)
	}
	store := auth.NewSessionStore(pool, 12*time.Hour)

	token, _, err := store.Create(ctx, userID, workspaceID, "password", "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	claims, err := store.Resolve(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	if claims.Name != "Болд Бат" {
		t.Errorf("Name=%q", claims.Name)
	}
}
