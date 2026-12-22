package nexus_test

import (
	"context"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

func TestWorkspaceContextIsolation(t *testing.T) {
	ctx := context.Background()

	_, err := nexus.WorkspaceID(ctx)
	if err == nil {
		t.Fatal("expected error when workspace ID is missing from context")
	}

	ctxWithWorkspace := nexus.WithWorkspaceID(ctx, "workspace-123")
	workspaceID, err := nexus.WorkspaceID(ctxWithWorkspace)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if workspaceID != "workspace-123" {
		t.Fatalf("expected workspace-123, got %s", workspaceID)
	}
}
