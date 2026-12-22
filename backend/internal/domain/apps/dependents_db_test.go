package apps_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/apps"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// An app another switched-on app depends on cannot be switched off.
//
// Three apps in a chain — top needs middle, middle needs base — installed by
// installing top, the way the store does it. Switching base off is refused and
// names both apps above it, because top needs base through middle; once those
// are off, base goes too. It runs as the workspace, through the guarded pool.
//
//	TEST_DATABASE_URL=postgres://... go test ./internal/domain/apps/ -run Dependent
func TestAnAppOthersDependOnCannotBeSwitchedOffUnderThem(t *testing.T) {
	pool := guardedPool(t)
	audit.UseDatabase(pool)
	t.Cleanup(func() { audit.UseDatabase(nil) })
	ctx := context.Background()

	base := depApp("base", "Base")
	middle := depApp("middle", "Middle", base.ID)
	top := depApp("top", "Top", middle.ID)
	for _, app := range []catalog.CatalogApp{base, middle, top} {
		nexus.Register(depModule{id: app.ID})
	}

	var workspaceID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name) VALUES ('deps-' || substr(gen_random_uuid()::text, 1, 8), 'Deps')
		 RETURNING id::text`).Scan(&workspaceID); err != nil {
		t.Fatalf("workspace: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1`, workspaceID)
	})

	installer := apps.NewAppInstaller(pool, []catalog.CatalogApp{base, middle, top}, "1.0.0")
	if err := installer.SyncCatalog(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}
	workspaceCtx := nexus.WithWorkspaceID(ctx, workspaceID)
	if err := installer.InstallApp(workspaceCtx, workspaceID, top.Slug, ""); err != nil {
		t.Fatalf("install top with its dependencies: %v", err)
	}

	enabled := func(id string) bool {
		t.Helper()
		var on bool
		if err := pool.QueryRow(workspaceCtx,
			`SELECT enabled FROM workspace.app_installations WHERE workspace_id = $1 AND app_id = $2`,
			workspaceID, id).Scan(&on); err != nil {
			t.Fatalf("read the installation of %s: %v", id, err)
		}
		return on
	}

	err := installer.SetEnabled(workspaceCtx, workspaceID, base.Slug, "", false)
	var needed *apps.DependentsError
	if !errors.As(err, &needed) || !errors.Is(err, apps.ErrHasDependents) {
		t.Fatalf("switching off an app two enabled apps need = %v, want a DependentsError", err)
	}
	if got := depIDs(needed); got != middle.ID+","+top.ID {
		t.Fatalf("the refusal names %q, want middle and top", got)
	}
	if !enabled(base.ID) {
		t.Fatal("a refused switch-off switched the app off")
	}

	// Over HTTP it is a 409 that names the apps, readable as it is.
	handlers := apps.New(apps.Deps{DB: pool, Installer: installer})
	router := chi.NewRouter()
	router.Post("/workspace/apps/{slug}/disable", handlers.HandleDisableApp)
	req := httptest.NewRequest(http.MethodPost, "/workspace/apps/"+base.Slug+"/disable", nil)
	req = req.WithContext(auth.WithUserContext(workspaceCtx, auth.UserClaims{UserID: "00000000-0000-0000-0000-000000000001", WorkspaceID: workspaceID}))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var body struct {
		Error      string              `json:"error"`
		Code       string              `json:"code"`
		Dependents []map[string]string `json:"dependents"`
	}
	if rec.Code != http.StatusConflict {
		t.Fatalf("disable over HTTP = %d, want 409 (body: %s)", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != "app_has_dependents" || len(body.Dependents) != 2 ||
		!strings.Contains(body.Error, "Middle") || !strings.Contains(body.Error, "Top") {
		t.Fatalf("the 409 does not name the apps: %+v", body)
	}

	// The middle app is held by top alone.
	if err := installer.SetEnabled(workspaceCtx, workspaceID, middle.Slug, "", false); !errors.As(err, &needed) || depIDs(needed) != top.ID {
		t.Fatalf("switching off middle while top is on = %v, want a refusal naming top", err)
	}

	// A switched-off app holds nothing: from the top down, every step goes.
	for _, app := range []catalog.CatalogApp{top, middle, base} {
		if err := installer.SetEnabled(workspaceCtx, workspaceID, app.Slug, "", false); err != nil {
			t.Fatalf("switching off %s once nothing above it is on: %v", app.Slug, err)
		}
		if enabled(app.ID) {
			t.Fatalf("%s is still switched on", app.Slug)
		}
	}
}

func depApp(name, title string, needs ...string) catalog.CatalogApp {
	manifest := catalog.Manifest{ID: "io.test.deps." + name, Name: title, Version: "1.0.0", Platform: ">=1.0.0"}
	for _, id := range needs {
		manifest.Dependencies = append(manifest.Dependencies, nexus.Dependency{ID: id})
	}
	return catalog.CatalogApp{
		ID: manifest.ID, Slug: "deps-" + name, Name: title,
		Version: "1.0.0", Visibility: "public", Manifest: manifest,
	}
}

func depIDs(e *apps.DependentsError) string {
	if e == nil {
		return ""
	}
	ids := make([]string, len(e.Dependents))
	for i, app := range e.Dependents {
		ids[i] = app.ID
	}
	return strings.Join(ids, ",")
}

// depModule is a compiled module with no routes, tables or permissions: what
// the installer needs to find for a module-type app to install at all.
type depModule struct{ id string }

func (m depModule) ID() string                                                 { return m.id }
func (m depModule) Name() string                                               { return m.id }
func (m depModule) Version() string                                            { return "1.0.0" }
func (m depModule) Dependencies() []nexus.Dependency                           { return nil }
func (m depModule) Permissions() []nexus.PermissionDefinition                  { return nil }
func (m depModule) Menus() []nexus.MenuDefinition                              { return nil }
func (m depModule) RegisterRoutes(chi.Router, func(http.Handler) http.Handler) {}
