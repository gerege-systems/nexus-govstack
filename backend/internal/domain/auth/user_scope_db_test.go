package auth_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
)

// countingPermissions records every workspace it is asked about.
type countingPermissions struct{ asked []string }

func (c *countingPermissions) GetUserPermissions(_ context.Context, workspaceID, _ string) (map[string]bool, error) {
	c.asked = append(c.asked, workspaceID)
	return map[string]bool{}, nil
}

// A session standing in no workspace has no permissions to read; /me used to
// ask anyway with an empty workspace id, a uuid cast that failed on every call.
func TestMeInNoWorkspaceDoesNotAskForPermissions(t *testing.T) {
	pool := openPool(t)
	userID := seedUser(t, pool)
	perms := &countingPermissions{}
	h := auth.New(auth.Deps{DB: pool, Permissions: perms})

	r := httptest.NewRequest(http.MethodGet, "/me", nil)
	r = r.WithContext(auth.WithUserContext(r.Context(), auth.UserClaims{UserID: userID}))
	w := httptest.NewRecorder()
	h.HandleMe(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("/me answered %d", w.Code)
	}
	if len(perms.asked) != 0 {
		t.Errorf("/me asked for permissions in workspace %q with no workspace", perms.asked)
	}
}

// Choosing workspaces to read across from a session that stands in none is
// an empty selection, not a 500 from scanning a NULL workspace.
func TestActiveWorkspacesInNoWorkspaceIsEmptyNotAnError(t *testing.T) {
	pool := openPool(t)
	userID := seedUser(t, pool)
	store := auth.NewSessionStore(pool, time.Hour)
	token, _, err := store.Create(context.Background(), userID, "", "password", "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	h := auth.New(auth.Deps{DB: pool, Sessions: store})

	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"workspace_ids":[]}`))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.HandleSetActiveWorkspaces(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("a person-scope session answered %d: %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), `"active":[]`) {
		t.Errorf("a person-scope session read across %s", w.Body)
	}
}
