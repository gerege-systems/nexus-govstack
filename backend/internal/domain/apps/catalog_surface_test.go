package apps

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
	"github.com/go-chi/chi/v5"
)

// The workspace's store is not the personal store: a person-only app has
// no screens under /apps. Three shapes exercise the rule empty=workspace is built on -
// declared workspace, declared nothing, and declared person only.
func TestOrgStoreAppsFiltersToWorkspaceSurface(t *testing.T) {
	workspaceApp := catalog.CatalogApp{ID: "io.test.org.tool", Manifest: catalog.Manifest{
		Surfaces: []string{catalog.SurfaceWorkspace},
	}}
	defaultSurfaceApp := catalog.CatalogApp{ID: "io.test.org.default"}
	userOnlyApp := catalog.CatalogApp{ID: "io.test.person.only", Manifest: catalog.Manifest{
		Surfaces: []string{catalog.SurfaceUser},
	}}

	got := orgStoreApps([]catalog.CatalogApp{workspaceApp, defaultSurfaceApp, userOnlyApp})

	if len(got) != 2 {
		t.Fatalf("expected 2 apps to survive the filter, got %d: %+v", len(got), got)
	}
	for _, app := range got {
		if app.ID == userOnlyApp.ID {
			t.Errorf("a person-only app must not be offered by the workspace's store")
		}
	}
}

// The single-app detail screen is the org store's too - a direct link to a
// person-only app's slug must 404 the same way a link to an app this binary
// cannot run does, rather than rendering a detail page for an app the
// workspace store never lists.
func TestHandleGetStoreAppExcludesAUserOnlySurfaceApp(t *testing.T) {
	orgApp := catalog.CatalogApp{
		ID: "io.test.org.tool", Slug: "org-tool", Version: "1.0.0",
		Manifest: catalog.Manifest{
			ID: "io.test.org.tool", Name: "Org Tool", Version: "1.0.0", Type: catalog.TypeExternal,
		},
	}
	userApp := catalog.CatalogApp{
		ID: "io.test.person.only", Slug: "person-only", Version: "1.0.0",
		Manifest: catalog.Manifest{
			ID: "io.test.person.only", Name: "Person Only", Version: "1.0.0", Type: catalog.TypeExternal,
			Surfaces: []string{catalog.SurfaceUser},
		},
	}

	h := New(Deps{Installer: NewAppInstaller(nil, []catalog.CatalogApp{orgApp, userApp}, "1.0.0")})
	// A default app ships with the deployment, so it is in the local store
	// without the database being asked (local.go).
	previous := DefaultApps
	DefaultApps = []string{orgApp.ID}
	t.Cleanup(func() { DefaultApps = previous })

	router := chi.NewRouter()
	router.Get("/catalog/apps/{slug}", h.HandleGetStoreApp)

	for _, tc := range []struct {
		slug       string
		wantStatus int
	}{
		{"org-tool", http.StatusOK},
		{"person-only", http.StatusNotFound},
	} {
		req := httptest.NewRequest(http.MethodGet, "/catalog/apps/"+tc.slug, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != tc.wantStatus {
			t.Errorf("%s: got status %d, want %d", tc.slug, rec.Code, tc.wantStatus)
		}
	}
}

// Installing is refused by the same rule as showing: a person-only app is not
// installed into a workspace by posting its slug, whatever the store
// lists. Refused before the database is asked, which is why the nil pool here
// is a check.
func TestAUserOnlyAppIsNotInstalledIntoAnWorkspace(t *testing.T) {
	userApp := catalog.CatalogApp{
		ID: "io.test.person.only", Slug: "person-only", Version: "1.0.0",
		Manifest: catalog.Manifest{
			ID: "io.test.person.only", Name: "Person Only", Version: "1.0.0", Type: catalog.TypeExternal,
			Surfaces: []string{catalog.SurfaceUser},
		},
	}
	h := New(Deps{Installer: NewAppInstaller(nil, []catalog.CatalogApp{userApp}, "1.0.0")})
	router := chi.NewRouter()
	router.Post("/workspace/apps/{slug}/install", h.HandleInstallApp)

	req := httptest.NewRequest(http.MethodPost, "/workspace/apps/person-only/install", nil)
	req = req.WithContext(auth.WithUserContext(req.Context(), auth.UserClaims{UserID: "u", WorkspaceID: "t"}))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("a person-only app was installed into a workspace: %d", rec.Code)
	}
}
