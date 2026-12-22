package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// What RequirePermission lets through: an administrator regardless, anybody
// else only with the permission in the workspace they are acting in.
//
// The one check the middleware needs, because the mistake it guards against is
// quiet: a gate that read the wrong workspace, or forgot the admin, would fail
// nobody's build and be discovered by a manager staring at a 403.

type grants map[string]bool

func (g grants) GetUserPermissions(context.Context, string, string) (map[string]bool, error) {
	return g, nil
}

func TestRequirePermissionAdmitsAdminsAndTheGranted(t *testing.T) {
	cases := []struct {
		name   string
		claims UserClaims
		held   grants
		want   int
	}{
		{"admin, no grant", UserClaims{UserID: "u", WorkspaceID: "w", IsAdmin: true}, grants{}, http.StatusOK},
		{"manager with the grant", UserClaims{UserID: "u", WorkspaceID: "w"}, grants{"members.manage": true}, http.StatusOK},
		{"user without it", UserClaims{UserID: "u", WorkspaceID: "w"}, grants{"documents.read": true}, http.StatusForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := &Handlers{permissions: c.held}
			ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req = req.WithContext(WithUserContext(req.Context(), c.claims))
			h.RequirePermission("members.manage")(ok).ServeHTTP(rec, req)
			if rec.Code != c.want {
				t.Fatalf("got %d, want %d", rec.Code, c.want)
			}
		})
	}

	// Nobody signed in at all.
	rec := httptest.NewRecorder()
	(&Handlers{permissions: grants{}}).RequirePermission("x")(http.NotFoundHandler()).
		ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous got %d, want 401", rec.Code)
	}
}
