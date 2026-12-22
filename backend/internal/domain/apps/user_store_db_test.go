package apps_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/apps"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// The personal store's isolation is row-level security, not the WHERE clause
// alone (see user_store.go's package comment): migration 00112's
// person_isolation policy is what a wrong userID argument, or a connection
// bound to the wrong person, actually runs into. So this test builds a real
// guarded pool — the same construction ssoprovider's cross-tenant test uses —
// rather than the plain pool the rest of this package's DB tests share, which
// carries no binding at all and would let every one of these assertions pass
// on the WHERE clause even if the policy were dropped tomorrow.
//
//	TEST_DATABASE_URL=postgres://... go test ./internal/domain/apps/...
func guardedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := testutil.DSN(t)
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	guard := &dbguard.Guard{}
	guard.Install(cfg)
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	probeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := guard.Probe(probeCtx, pool); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if !guard.Enabled() {
		testutil.Skip(t, "the test database carries no row-level security policies")
	}
	return pool
}

// userCtx is the context dbguard binds a person's own connection from: no
// workspace, the person-path marker, and the claims it reads app.current_user
// from — exactly what the session middleware builds for somebody signed in to
// no workspace (see auth.Middleware and pkg/nexus/service.go).
func userCtx(userID string) context.Context {
	ctx := nexus.WithUser(context.Background(), nexus.UserClaims{UserID: userID})
	return nexus.WithUserScope(ctx)
}

func TestUserStore(t *testing.T) {
	pool := guardedPool(t)
	audit.UseDatabase(pool)
	t.Cleanup(func() { audit.UseDatabase(nil) })

	stamp := time.Now().UnixNano()
	userApp := catalog.CatalogApp{
		ID: fmt.Sprintf("mn.test.person.%d", stamp), Slug: fmt.Sprintf("person-app-%d", stamp),
		Name: "Person App", Version: "1.0.0", Visibility: "public",
		Manifest: catalog.Manifest{
			ID: fmt.Sprintf("mn.test.person.%d", stamp), Name: "Person App", Version: "1.0.0",
			Type: catalog.TypeExternal, Surfaces: []string{catalog.SurfaceUser},
			External: &catalog.ExternalSpec{LaunchURL: "https://person-app.test/launch"},
		},
	}
	orgOnlyApp := catalog.CatalogApp{
		ID: fmt.Sprintf("mn.test.orgonly.%d", stamp), Slug: fmt.Sprintf("org-only-%d", stamp),
		Name: "Org Only App", Version: "1.0.0", Visibility: "public",
		Manifest: catalog.Manifest{
			ID: fmt.Sprintf("mn.test.orgonly.%d", stamp), Name: "Org Only App", Version: "1.0.0",
			Type: catalog.TypeExternal, Surfaces: []string{catalog.SurfaceWorkspace},
			External: &catalog.ExternalSpec{LaunchURL: "https://org-only.test/launch"},
		},
	}
	ai := apps.NewAppInstaller(pool, []catalog.CatalogApp{userApp, orgOnlyApp}, "1.0.0")
	// An external app is in the store only once an operator added it (00171).
	if err := ai.SyncCatalog(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO registry.local_apps (app_id) VALUES ($1)`, userApp.ID); err != nil {
		t.Fatalf("add to the local store: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.apps WHERE id = ANY($1)`,
			[]string{userApp.ID, orgOnlyApp.ID})
	})

	// Two real accounts: person_isolation compares user_id to an existing
	// registry.users row is not required by the policy itself, but a real id
	// is what the rest of the platform's rows would carry, and this runs
	// unguarded (context.Background binds role NONE — the login role) exactly
	// like every other fixture insert in this package.
	var userA, userB string
	for _, into := range []*string{&userA, &userB} {
		if err := pool.QueryRow(context.Background(),
			`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Person')
			 RETURNING id::text`, fmt.Sprintf("person-store-%d-%p@isolation.test", stamp, into)).Scan(into); err != nil {
			t.Fatalf("create a person: %v", err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(),
			`DELETE FROM registry.users WHERE id = ANY($1::uuid[])`, []string{userA, userB})
	})

	ctxA, ctxB := userCtx(userA), userCtx(userB)

	// Installing an app with no person surface is refused before anything is
	// written.
	if err := ai.InstallForUser(ctxA, userA, orgOnlyApp.Slug, ""); !errors.Is(err, apps.ErrNotUserApp) {
		t.Fatalf("installing a workspace-only app: got %v, want ErrNotUserApp", err)
	}

	if err := ai.InstallForUser(ctxA, userA, userApp.Slug, "just because"); err != nil {
		t.Fatalf("install: %v", err)
	}

	// The authorization endpoint asks from an unbound context; the lookup has
	// to bind itself to the person or RLS answers "not installed".
	h := apps.New(apps.Deps{DB: pool, Installer: ai})
	if ok, err := h.UserAppInstalled(context.Background(), userA, userApp.ID); err != nil || !ok {
		t.Errorf("UserAppInstalled(A) = %v, %v; want true", ok, err)
	}
	if ok, err := h.UserAppInstalled(context.Background(), userB, userApp.ID); err != nil || ok {
		t.Errorf("UserAppInstalled(B) = %v, %v; want false", ok, err)
	}

	listed, err := ai.ListForUser(ctxA, userA, false)
	if err != nil {
		t.Fatalf("list for A: %v", err)
	}
	found := false
	for _, app := range listed {
		if app.ID == userApp.ID {
			found = true
			if !app.Installed || !app.Enabled {
				t.Errorf("person A's row: installed=%v enabled=%v, want both true", app.Installed, app.Enabled)
			}
			if app.InstalledVersion != "1.0.0" {
				t.Errorf("installed_version = %q, want 1.0.0", app.InstalledVersion)
			}
		}
	}
	if !found {
		t.Fatal("person A installed the app but does not see it listed as installed")
	}

	// Row-level security, not the WHERE clause: bound as B, but asking with
	// A's own id — a policy that had been dropped would still answer this
	// correctly, because the argument matches the row. Only person_isolation
	// stops it.
	crossRead, err := ai.ListForUser(ctxB, userA, false)
	if err != nil {
		t.Fatalf("list for B asking about A: %v", err)
	}
	for _, app := range crossRead {
		if app.ID == userApp.ID && app.Installed {
			t.Error("person B's connection can read person A's installation row")
		}
	}
	// And B's own ordinary list — asking with their own id — sees nothing
	// installed, which is the same fact from the shape every other screen
	// uses it in.
	listedB, err := ai.ListForUser(ctxB, userB, false)
	if err != nil {
		t.Fatalf("list for B: %v", err)
	}
	for _, app := range listedB {
		if app.ID == userApp.ID && app.Installed {
			t.Error("person B appears to have installed person A's app")
		}
	}

	// The audit row, written under the caller's own binding.
	var auditCount int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM workspace.audit_events
		  WHERE workspace_id IS NULL AND user_id = $1 AND action = 'user.app.install' AND resource = $2`,
		userA, userApp.ID).Scan(&auditCount); err != nil {
		t.Fatalf("read the audit trail: %v", err)
	}
	if auditCount != 1 {
		t.Errorf("user.app.install audit rows = %d, want 1", auditCount)
	}

	// Disable, then uninstall: a round trip back to "not installed".
	if err := ai.SetEnabledForUser(ctxA, userA, userApp.Slug, false, ""); err != nil {
		t.Fatalf("disable: %v", err)
	}
	listed, err = ai.ListForUser(ctxA, userA, false)
	if err != nil {
		t.Fatalf("list after disable: %v", err)
	}
	for _, app := range listed {
		if app.ID == userApp.ID {
			if !app.Installed {
				t.Error("disabling uninstalled the app")
			}
			if app.Enabled {
				t.Error("the app is still enabled after being disabled")
			}
		}
	}

	if err := ai.UninstallForUser(ctxA, userA, userApp.Slug, ""); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	listed, err = ai.ListForUser(ctxA, userA, false)
	if err != nil {
		t.Fatalf("list after uninstall: %v", err)
	}
	for _, app := range listed {
		if app.ID == userApp.ID && app.Installed {
			t.Error("the app is still installed after being uninstalled")
		}
	}

	// Uninstalling again refuses: there is nothing left to remove.
	if err := ai.UninstallForUser(ctxA, userA, userApp.Slug, ""); !errors.Is(err, apps.ErrNotInstalled) {
		t.Errorf("uninstalling twice: got %v, want ErrNotInstalled", err)
	}
}

// A distribution's default person app is installed for every person on their
// first read, and a removal lasts: the row stays, switched off.
func TestDefaultUserApps(t *testing.T) {
	pool := guardedPool(t)
	stamp := time.Now().UnixNano()
	app := catalog.CatalogApp{
		ID: fmt.Sprintf("mn.test.persondefault.%d", stamp), Slug: fmt.Sprintf("person-default-%d", stamp),
		Name: "Default Person App", Version: "1.0.0", Visibility: "public",
		Manifest: catalog.Manifest{
			ID: fmt.Sprintf("mn.test.persondefault.%d", stamp), Name: "Default Person App", Version: "1.0.0",
			Type: catalog.TypeExternal, Surfaces: []string{catalog.SurfaceUser},
			External: &catalog.ExternalSpec{LaunchURL: "https://person-default.test/launch"},
		},
	}
	previous := apps.DefaultUserApps
	apps.DefaultUserApps = []string{app.ID}
	t.Cleanup(func() { apps.DefaultUserApps = previous })
	ai := apps.NewAppInstaller(pool, []catalog.CatalogApp{app}, "1.0.0")

	var user string
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Person') RETURNING id::text`,
		fmt.Sprintf("person-default-%d@isolation.test", stamp)).Scan(&user); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1`, user) })
	ctx := userCtx(user)

	enabled := func() bool {
		ids, err := ai.GetEnabledAppIDsForUser(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		return slices.Contains(ids, app.ID)
	}
	if !enabled() {
		t.Fatal("the distribution's default person app is not installed on first read")
	}
	if err := ai.UninstallForUser(ctx, user, app.Slug, ""); err != nil {
		t.Fatal(err)
	}
	if enabled() {
		t.Fatal("a removed default came back on the next read")
	}
}
