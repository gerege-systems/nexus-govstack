package apps

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// guarded is the pool a deployment runs: every connection bound to the
// request's workspace or person. The package tests use it because the bug
// they guard against is a write the workspace role may not make — invisible on
// the unbound pool the rest of this package's tests share.
func guarded(t *testing.T) *pgxpool.Pool {
	t.Helper()
	plain := historyPool(t)
	cfg := plain.Config().Copy()
	guard := &dbguard.Guard{}
	guard.Install(cfg)
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := guard.Probe(ctx, pool); err != nil || !guard.Enabled() {
		t.Fatalf("the guard did not come on: %v", err)
	}
	return pool
}

// inWorkspace is a request's context once the session middleware has run.
func inWorkspace(workspaceID, userID string) context.Context {
	return nexus.WithWorkspaceID(nexus.WithUser(context.Background(),
		nexus.UserClaims{UserID: userID, WorkspaceID: workspaceID}), workspaceID)
}

func packageApp(id, slug, version string) catalog.CatalogApp {
	return catalog.CatalogApp{ID: id, Slug: slug, Name: id, Version: version, Manifest: catalog.Manifest{
		ID: id, Name: id, Version: version, Type: catalog.TypePackage,
		Package: &catalog.PackageSpec{Image: "ghcr.io/x/y@sha256:" + strings.Repeat("a", 64), Port: 8080},
	}}
}

// A package is offered only where a runner can run it.
func TestAPackageIsOfferedOnlyWithARunner(t *testing.T) {
	withModules(t)
	app := packageApp("mn.example.pkg", "pkg", "1.0.0")
	t.Setenv("PACKAGES_ENABLED", "")
	if runnableHere(app) {
		t.Error("a package was offered on a deployment with no package-runner")
	}
	t.Setenv("PACKAGES_ENABLED", "true")
	if !runnableHere(app) {
		t.Error("a package was not offered beside a package-runner")
	}
}

// What the runner is asked to run follows the catalogue and the installations.
func TestTheCatalogueAndInstallationsDecideWhatRuns(t *testing.T) {
	pool := historyPool(t)
	workspaceID, userID, appID, installID := installedApp(t, pool)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM platform.packages WHERE app_id = $1`, appID)
	})
	slug := "pkg-" + appID[len(appID)-8:]
	// Called as it is after an install: from the workspace's own request.
	ctx := inWorkspace(workspaceID, userID)
	ai := NewAppInstaller(guarded(t), nil, "1.0.0")
	read := func() (wanted bool, version string) {
		if err := pool.QueryRow(ctx, `SELECT wanted, desired_version FROM platform.packages WHERE app_id = $1`, appID).
			Scan(&wanted, &version); err != nil {
			return false, ""
		}
		return wanted, version
	}

	t.Setenv("PACKAGES_ENABLED", "")
	ai.SetCatalog([]catalog.CatalogApp{packageApp(appID, slug, "1.0.0")})
	ai.syncPackages(ctx)
	if _, v := read(); v != "" {
		t.Fatal("a deployment without a runner wrote what should run")
	}

	t.Setenv("PACKAGES_ENABLED", "true")
	t.Setenv("APPS_ISOLATION", "warn")
	ai.syncPackages(ctx)
	if w, v := read(); !w || v != "1.0.0" {
		t.Fatalf("an installed package: wanted=%v version=%q", w, v)
	}
	// apps.isolation = warn, chosen by the deployment: a wanted package whose manifest
	// names no limits is one enforce would start differently, and an administrator
	// says so; under enforce there is nothing to warn about.
	if w := strings.Join(ai.IsolationWarnings(), "\n"); !strings.Contains(w, "("+ruleContainer+"): "+appID+" — ") {
		t.Errorf("the console's warnings do not name the container rule for %s: %q", appID, w)
	}
	t.Setenv("APPS_ISOLATION", "enforce")
	if w := ai.IsolationWarnings(); len(w) != 0 {
		t.Errorf("under enforce the console was warned: %q", w)
	}
	t.Setenv("APPS_ISOLATION", "")
	declared := packageApp(appID, slug, "1.0.0")
	declared.Manifest.Package.MemoryMB, declared.Manifest.Package.MilliCPU = 256, 500
	fresh := NewAppInstaller(ai.db, []catalog.CatalogApp{declared}, "1.0.0")
	fresh.syncPackages(ctx)
	if w := fresh.IsolationWarnings(); len(w) != 0 {
		t.Errorf("a package that names its limits was warned about: %q", w)
	}

	ai.SetCatalog([]catalog.CatalogApp{packageApp(appID, slug, "1.1.0")})
	ai.syncPackages(ctx)
	if _, v := read(); v != "1.1.0" {
		t.Fatalf("the catalogue's new version was not passed on: %q", v)
	}

	if _, err := pool.Exec(ctx, `UPDATE workspace.app_installations SET enabled = FALSE WHERE id = $1`, installID); err != nil {
		t.Fatal(err)
	}
	ai.syncPackages(ctx)
	if w, _ := read(); w {
		t.Fatal("a package nobody has enabled is still wanted")
	}

	if _, err := pool.Exec(ctx, `UPDATE workspace.app_installations SET enabled = TRUE WHERE id = $1`, installID); err != nil {
		t.Fatal(err)
	}
	ai.SetCatalog([]catalog.CatalogApp{packageApp("mn.example.other", "other-"+slug, "1.0.0")})
	ai.syncPackages(ctx)
	_, _ = pool.Exec(ctx, `DELETE FROM platform.packages WHERE app_id = 'mn.example.other'`)
	if w, _ := read(); w {
		t.Fatal("a package that left the catalogue is still wanted")
	}
}
