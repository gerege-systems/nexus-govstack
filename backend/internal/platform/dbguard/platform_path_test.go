package dbguard_test

import (
	"context"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// OnPlatformPath clears every marker PrepareConn binds on. A context that kept a workspace or a person scope would be bound
// to the workspace role instead, and the one caller that needs the whole schema
// would again read a fraction of it without an error.
func TestOnPlatformPathLeavesNoBinding(t *testing.T) {
	ctx := nexus.WithWorkspaceID(context.Background(), "00000000-0000-0000-0000-000000000001")
	ctx = nexus.WithUserScope(ctx)

	ctx = dbguard.OnPlatformPath(ctx)
	if id, err := nexus.WorkspaceID(ctx); err == nil && id != "" {
		t.Errorf("the workspace survived: %q", id)
	}
	if nexus.IsUserScoped(ctx) {
		t.Error("the person scope survived")
	}
}
