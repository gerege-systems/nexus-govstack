package apps_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/apps"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// The local App Store (registry.local_apps, 00171): the catalogue is the
// global one, and a workspace is offered only what ships in this binary or
// what an operator added.

// withExternalApp puts an app with no module in this binary — an external one,
// which runs anywhere — into the fixture's catalogue beside the compiled one.
func withExternalApp(t *testing.T, f *allowedFixture) (id, slug string) {
	t.Helper()
	id, slug = "zz.local.external."+uuid.NewString()[:8], "local-ext-"+uuid.NewString()[:8]
	external := catalog.CatalogApp{
		ID: id, Slug: slug, Name: "Elsewhere", Version: "1.0.0", Visibility: "public",
		Manifest: catalog.Manifest{
			ID: id, Name: "Elsewhere", Version: "1.0.0",
			Type:     catalog.TypeExternal,
			Surfaces: []string{catalog.SurfaceWorkspace},
			External: &catalog.ExternalSpec{LaunchURL: "https://elsewhere.test/launch"},
		},
	}
	f.installer.SetCatalog(append(f.installer.GetCatalog(), external))
	if err := f.installer.SyncCatalog(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}
	t.Cleanup(func() { _, _ = f.pool.Exec(context.Background(), `DELETE FROM registry.apps WHERE id = $1`, id) })
	return id, slug
}

func (f allowedFixture) setLocal(t *testing.T, appID string, listed bool) {
	t.Helper()
	sql := `DELETE FROM registry.local_apps WHERE app_id = $1`
	if listed {
		sql = `INSERT INTO registry.local_apps (app_id) VALUES ($1) ON CONFLICT DO NOTHING`
	}
	if _, err := f.pool.Exec(context.Background(), sql, appID); err != nil {
		t.Fatalf("local list: %v", err)
	}
}

func TestLocalStoreOffersOnlyLocalApps(t *testing.T) {
	f := newAllowedFixture(t)
	id, slug := withExternalApp(t, &f)

	slugs := f.storeSlugs(t)
	if !slices.Contains(slugs, "workspace") {
		t.Fatalf("the store does not offer an app compiled into this binary: %v", slugs)
	}
	if slices.Contains(slugs, slug) {
		t.Fatalf("the store offers a catalogue app nobody added: %v", slugs)
	}
	if global := f.storeSlugs(t, "?scope=global"); !slices.Contains(global, slug) {
		t.Fatalf("the global tab does not show a catalogue app nobody added: %v", global)
	}
	if err := f.installer.InstallApp(f.workspaceCtx(), f.workspaceID, slug, ""); !errors.Is(err, apps.ErrAppNotFound) {
		t.Fatalf("install of an app outside the local store = %v, want ErrAppNotFound", err)
	}
	if err := f.installer.InstallApp(f.workspaceCtx(), f.workspaceID, "workspace", ""); err != nil {
		t.Fatalf("install of a compiled app: %v", err)
	}

	f.setLocal(t, id, true)
	if slugs := f.storeSlugs(t); !slices.Contains(slugs, slug) {
		t.Fatalf("the store does not offer an app the operator added: %v", slugs)
	}
	if err := f.installer.InstallApp(f.workspaceCtx(), f.workspaceID, slug, ""); err != nil {
		t.Fatalf("install of an added app: %v", err)
	}

	// Taking it out leaves the installation; it only stops being offered, and
	// cannot be switched back on once off.
	f.setLocal(t, id, false)
	if slugs := f.storeSlugs(t); slices.Contains(slugs, slug) {
		t.Fatalf("the store still offers an app taken out of the local store: %v", slugs)
	}
	installs, err := f.installer.GetInstallationsForWorkspace(f.workspaceCtx(), f.workspaceID)
	if err != nil {
		t.Fatalf("installations: %v", err)
	}
	if _, kept := installs[id]; !kept {
		t.Fatal("taking an app out of the local store removed its installation")
	}
	if err := f.installer.SetEnabled(f.workspaceCtx(), f.workspaceID, slug, "", false); err != nil {
		t.Fatalf("switching off an app outside the local store should still work: %v", err)
	}
	if err := f.installer.SetEnabled(f.workspaceCtx(), f.workspaceID, slug, "", true); !errors.Is(err, apps.ErrAppNotFound) {
		t.Fatalf("enable of an app outside the local store = %v, want ErrAppNotFound", err)
	}
}
