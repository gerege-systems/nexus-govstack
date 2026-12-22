package access

import (
	"context"
	"testing"
)

// A deactivated membership grants nothing: the session middleware refuses
// such a person already, and every other caller of the store (the module
// platform, the gate) has to get the same answer from it.
func TestADeactivatedMemberHoldsNoPermissions(t *testing.T) {
	pool := joinPool(t)
	ctx := context.Background()
	userID, orgID := member(t, pool)
	if _, err := pool.Exec(ctx,
		`UPDATE workspace.members SET active = false WHERE workspace_id = $1::uuid AND user_id = $2::uuid`, orgID, userID); err != nil {
		t.Fatal(err)
	}
	InvalidateWorkspace(orgID)
	held, err := NewSQLPermissionStore(pool).GetUserPermissions(ctx, orgID, userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(held) != 0 {
		t.Errorf("a deactivated member still holds %v", held)
	}
}
