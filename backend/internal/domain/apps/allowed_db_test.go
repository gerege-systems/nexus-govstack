package apps_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/apps"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache/memo"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// The apps a workspace is allowed (registry.tenant_app_access, 00165).
//
// Everything here is database behaviour — a row an administrator writes, read by
// the store, the installer, the gate, the menu and the default sweep — so it
// runs against a real schema, through a guarded pool: a workspace's
// requests are the workspace role's, the way the server makes them.
//
//	TEST_DATABASE_URL=postgres://... go test ./internal/domain/apps/ -run Allowed

// allowedFixture is one workspace, the default app in the catalogue and the
// installer and store handlers over it.
type allowedFixture struct {
	pool        *pgxpool.Pool
	installer   *apps.AppInstaller
	handlers    *apps.Handlers
	workspaceID string
}

func newAllowedFixture(t *testing.T) allowedFixture {
	t.Helper()
	pool := guardedPool(t)
	audit.UseDatabase(pool)
	t.Cleanup(func() { audit.UseDatabase(nil) })
	nexus.Register(defaultAppModule{})
	ctx := context.Background()

	var workspaceID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name) VALUES ('allowed-' || substr(gen_random_uuid()::text, 1, 8), 'Allowed')
		 RETURNING id::text`).Scan(&workspaceID); err != nil {
		t.Fatalf("workspace: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1`, workspaceID)
	})

	installer := apps.NewAppInstaller(pool, []catalog.CatalogApp{workspaceCatalogApp()}, "1.0.0")
	if err := installer.SyncCatalog(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}
	// The gate's cache as the server has it, so a test that changes the list
	// also proves the server's ForgetGate reaches it.
	gate := memo.New[bool](time.Minute)
	bus := cache.NewBus(ctx, nil)
	bus.Register(apps.GateCacheName, gate)
	handlers := apps.New(apps.Deps{DB: pool, Installer: installer, Gate: gate, Bus: bus})
	return allowedFixture{pool: pool, installer: installer, handlers: handlers, workspaceID: workspaceID}
}

// allow writes the deployment's decision the way an administrator does: no row for
// every app, the list otherwise.
func (f allowedFixture) allow(t *testing.T, apps ...string) {
	t.Helper()
	if apps == nil {
		apps = []string{}
	}
	if _, err := f.pool.Exec(context.Background(),
		`INSERT INTO registry.workspace_app_access (workspace_id, app_ids) VALUES ($1, $2)
		 ON CONFLICT (workspace_id) DO UPDATE SET app_ids = EXCLUDED.app_ids`, f.workspaceID, apps); err != nil {
		t.Fatalf("allow: %v", err)
	}
	f.handlers.ForgetGate(f.workspaceID)
}

func (f allowedFixture) allowEverything(t *testing.T) {
	t.Helper()
	if _, err := f.pool.Exec(context.Background(),
		`DELETE FROM registry.workspace_app_access WHERE workspace_id = $1`, f.workspaceID); err != nil {
		t.Fatalf("allow everything: %v", err)
	}
	f.handlers.ForgetGate(f.workspaceID)
}

// workspaceCtx is a request inside the workspace: bound to the workspace role.
func (f allowedFixture) workspaceCtx() context.Context {
	return nexus.WithWorkspaceID(context.Background(), f.workspaceID)
}

func (f allowedFixture) enabledApps(t *testing.T) []string {
	t.Helper()
	ids, err := f.installer.GetEnabledAppIDsForWorkspace(f.workspaceCtx(), f.workspaceID)
	if err != nil {
		t.Fatalf("enabled apps: %v", err)
	}
	return ids
}

func (f allowedFixture) gateOpen(t *testing.T) bool {
	t.Helper()
	open, err := f.handlers.AppInstalled(f.workspaceCtx(), f.workspaceID, defaultAppID)
	if err != nil {
		t.Fatalf("gate: %v", err)
	}
	return open
}

func (f allowedFixture) storeSlugs(t *testing.T, query ...string) []string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/catalog/apps"+strings.Join(query, ""), nil).WithContext(f.workspaceCtx())
	rec := httptest.NewRecorder()
	f.handlers.HandleListStoreApps(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("store answered %d: %s", rec.Code, rec.Body.String())
	}
	var apps []struct {
		Slug string `json:"slug"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &apps); err != nil {
		t.Fatalf("store body: %v", err)
	}
	slugs := make([]string, 0, len(apps))
	for _, app := range apps {
		slugs = append(slugs, app.Slug)
	}
	return slugs
}

// No row is every app: the store offers it, it installs, the gate opens and
// the menu lists it — what every workspace had before the list existed.
func TestAllowedAppsAnWorkspaceWithNoListHasEveryApp(t *testing.T) {
	f := newAllowedFixture(t)

	if slugs := f.storeSlugs(t); !slices.Contains(slugs, "workspace") {
		t.Fatalf("the store does not offer the app to a workspace with no list: %v", slugs)
	}
	if err := f.installer.InstallApp(f.workspaceCtx(), f.workspaceID, "workspace", ""); err != nil {
		t.Fatalf("install: %v", err)
	}
	if !f.gateOpen(t) {
		t.Fatal("the gate is closed on an app installed by a workspace with no list")
	}
	if ids := f.enabledApps(t); !slices.Contains(ids, defaultAppID) {
		t.Fatalf("the menu's apps leave out an installed app: %v", ids)
	}
}

// An app outside the list is not this workspace's to have: not offered, not
// installed, not found by its slug.
func TestAllowedAppsAnAppOutsideTheListIsRefused(t *testing.T) {
	f := newAllowedFixture(t)
	f.allow(t)

	if slugs := f.storeSlugs(t); slices.Contains(slugs, "workspace") {
		t.Fatalf("the store offers an app the workspace is not allowed: %v", slugs)
	}
	err := f.installer.InstallApp(f.workspaceCtx(), f.workspaceID, "workspace", "")
	if !errors.Is(err, apps.ErrAppNotAllowed) {
		t.Fatalf("install of an app outside the list = %v, want ErrAppNotAllowed", err)
	}

	f.allow(t, defaultAppID)
	if err := f.installer.InstallApp(f.workspaceCtx(), f.workspaceID, "workspace", ""); err != nil {
		t.Fatalf("install of an app on the list: %v", err)
	}
}

// Taking an app off the list closes it — the gate, the menu, switching it back
// on — and keeps the installation, so putting it back restores it as it was.
func TestAllowedAppsTakingAnAppOffTheListClosesItAndKeepsTheRow(t *testing.T) {
	f := newAllowedFixture(t)
	if err := f.installer.InstallApp(f.workspaceCtx(), f.workspaceID, "workspace", ""); err != nil {
		t.Fatalf("install: %v", err)
	}

	f.allow(t)
	if f.gateOpen(t) {
		t.Fatal("the gate is open on an app taken off the list")
	}
	if ids := f.enabledApps(t); slices.Contains(ids, defaultAppID) {
		t.Fatalf("the menu still lists an app taken off the list: %v", ids)
	}
	if err := f.installer.SetEnabled(f.workspaceCtx(), f.workspaceID, "workspace", "", true); !errors.Is(err, apps.ErrAppNotAllowed) {
		t.Fatalf("enable of an app off the list = %v, want ErrAppNotAllowed", err)
	}
	if err := f.installer.SetEnabled(f.workspaceCtx(), f.workspaceID, "workspace", "", false); err != nil {
		t.Fatalf("switching off an app off the list should still work: %v", err)
	}
	if err := f.installer.SetEnabled(context.Background(), f.workspaceID, "workspace", "", true); !errors.Is(err, apps.ErrAppNotAllowed) {
		t.Fatalf("enable on the platform path = %v, want ErrAppNotAllowed", err)
	}
	installs, err := f.installer.GetInstallationsForWorkspace(context.Background(), f.workspaceID)
	if err != nil {
		t.Fatalf("installations: %v", err)
	}
	if _, kept := installs[defaultAppID]; !kept {
		t.Fatal("taking an app off the list removed its installation")
	}

	f.allowEverything(t)
	if err := f.installer.SetEnabled(f.workspaceCtx(), f.workspaceID, "workspace", "", true); err != nil {
		t.Fatalf("enable after the app is allowed again: %v", err)
	}
	if !f.gateOpen(t) {
		t.Fatal("the gate stayed closed after the app was allowed again")
	}
}

// The default sweep installs a default app only where it is allowed.
func TestAllowedAppsTheDefaultSweepPassesOverAnWorkspaceNotAllowedIt(t *testing.T) {
	withDefaultApp(t)
	f := newAllowedFixture(t)
	f.allow(t)

	if err := f.installer.EnsureDefaultApps(context.Background()); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	installs, err := f.installer.GetInstallationsForWorkspace(context.Background(), f.workspaceID)
	if err != nil {
		t.Fatalf("installations: %v", err)
	}
	if _, installed := installs[defaultAppID]; installed {
		t.Fatal("the default sweep installed an app the workspace is not allowed")
	}

	f.allow(t, defaultAppID)
	if err := f.installer.EnsureDefaultApps(context.Background()); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if installs, _ = f.installer.GetInstallationsForWorkspace(context.Background(), f.workspaceID); len(installs) == 0 {
		t.Fatal("the default sweep did not install a default app once it was allowed")
	}
}

// A workspace reads its own list and cannot change it: an administrator decides.
func TestAllowedAppsAnWorkspaceCannotRewriteItsOwnList(t *testing.T) {
	f := newAllowedFixture(t)
	f.allow(t, "a.b.c")
	ctx := context.Background()

	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE gerege_nexus_workspace"); err != nil {
		t.Fatalf("role: %v", err)
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('app.current_workspace', $1, true)`, f.workspaceID); err != nil {
		t.Fatalf("bind: %v", err)
	}
	var ids []string
	if err := tx.QueryRow(ctx, `SELECT app_ids FROM registry.workspace_app_access WHERE workspace_id = $1`, f.workspaceID).
		Scan(&ids); err != nil {
		t.Fatalf("the workspace cannot read its own list (workspace_isolation): %v", err)
	}
	if !slices.Equal(ids, []string{"a.b.c"}) {
		t.Fatalf("read %v, want [a.b.c]", ids)
	}
	_, err = tx.Exec(ctx, `UPDATE registry.workspace_app_access SET app_ids = '{}' WHERE workspace_id = $1`, f.workspaceID)
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("the workspace rewrote its own list: %v", err)
	}
}

// The admin screen's list of what a workspace could have is the store's own,
// with the distribution's default apps marked.
func TestAllowedAppsTheConsoleIsOfferedTheStoresList(t *testing.T) {
	withDefaultApp(t)
	f := newAllowedFixture(t)
	apps := f.handlers.WorkspaceApps("mn")
	if len(apps) != 1 || apps[0].ID != defaultAppID || !apps[0].Default {
		t.Fatalf("workspace apps = %+v, want the default app, marked default", apps)
	}
}

// A core app is every workspace's: the deployment's list does not close it. It
// did once — the sweep installed it past the list, and then the gate and the
// menu read the list again and answered 403 to an app the workspace had.
func TestAllowedAppsACoreAppIsOpenWhateverTheList(t *testing.T) {
	previous := apps.CoreApps
	apps.CoreApps = []string{defaultAppID}
	t.Cleanup(func() { apps.CoreApps = previous })
	f := newAllowedFixture(t)
	if err := f.installer.InstallApp(f.workspaceCtx(), f.workspaceID, "workspace", ""); err != nil {
		t.Fatalf("install: %v", err)
	}

	f.allow(t) // a list that names nothing
	if !f.gateOpen(t) {
		t.Fatal("the gate closed a core app the console's list leaves out")
	}
	if ids := f.enabledApps(t); !slices.Contains(ids, defaultAppID) {
		t.Fatalf("the menu left out a core app: %v", ids)
	}
}
