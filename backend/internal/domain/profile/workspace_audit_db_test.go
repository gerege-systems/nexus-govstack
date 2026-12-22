package profile

import (
	"context"
	"net/http"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
)

// Renaming the workspace leaves an audit row naming who did it.
func TestWorkspaceProfileChangesAreAudited(t *testing.T) {
	f := newProfileFixture(t)
	audit.UseDatabase(f.pool)
	t.Cleanup(func() { audit.UseDatabase(nil) })

	if res := f.do(t, http.MethodPut, "/api/v1/workspace", `{"name":"Аудит"}`); res.Code != http.StatusOK {
		t.Fatalf("edit answered %d: %s", res.Code, res.Body)
	}
	for _, action := range []string{"workspace.renamed"} {
		var n int
		if err := f.pool.QueryRow(context.Background(),
			`SELECT count(*) FROM workspace.audit_events WHERE workspace_id = $1::uuid AND action = $2 AND user_id = $3`,
			f.workspaceID, action, f.userID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			t.Errorf("no %s audit row", action)
		}
	}
}
