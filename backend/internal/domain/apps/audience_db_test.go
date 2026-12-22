package apps_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/apps"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// Who may use an app (registry.app_audience, 00174), as an administrator writes it.
//
//	TEST_DATABASE_URL=postgres://... go test ./internal/domain/apps/ -run Audience

func setAudience(t *testing.T, f allowedFixture, appID string, workspaces, users []string) {
	t.Helper()
	if workspaces == nil {
		workspaces = []string{}
	}
	if users == nil {
		users = []string{}
	}
	if _, err := f.pool.Exec(context.Background(),
		`INSERT INTO registry.app_audience (app_id, workspace_ids, user_ids) VALUES ($1, $2::uuid[], $3::uuid[])
		 ON CONFLICT (app_id) DO UPDATE SET workspace_ids = EXCLUDED.workspace_ids, user_ids = EXCLUDED.user_ids`,
		appID, workspaces, users); err != nil {
		t.Fatalf("audience: %v", err)
	}
	t.Cleanup(func() {
		_, _ = f.pool.Exec(context.Background(), `DELETE FROM registry.app_audience WHERE app_id = $1`, appID)
	})
	f.handlers.ForgetGates()
}

// An app kept to other workspaces is closed to this one — the store, the
// install, the gate and the menu — and listing this one opens it again.
func TestAudienceClosesAnAppToAnWorkspaceNotListed(t *testing.T) {
	f := newAllowedFixture(t)
	if err := f.installer.InstallApp(f.workspaceCtx(), f.workspaceID, "workspace", ""); err != nil {
		t.Fatalf("install: %v", err)
	}

	setAudience(t, f, defaultAppID, nil, nil)
	if f.gateOpen(t) {
		t.Fatal("the gate is open on an app kept from this workspace")
	}
	if ids := f.enabledApps(t); slices.Contains(ids, defaultAppID) {
		t.Fatalf("the menu lists an app kept from this workspace: %v", ids)
	}
	if slugs := f.storeSlugs(t); slices.Contains(slugs, "workspace") {
		t.Fatalf("the store offers an app kept from this workspace: %v", slugs)
	}
	if err := f.installer.SetEnabled(f.workspaceCtx(), f.workspaceID, "workspace", "", true); !errors.Is(err, apps.ErrAppNotAllowed) {
		t.Fatalf("enable = %v, want ErrAppNotAllowed", err)
	}

	setAudience(t, f, defaultAppID, []string{f.workspaceID}, nil)
	if !f.gateOpen(t) {
		t.Fatal("the gate is closed on an app opened to this workspace")
	}
}

// A person-surface app kept to one person: the other neither sees it nor
// installs it, and one installed before it was closed stops counting.
func TestAudienceClosesAUserAppToAUserNotListed(t *testing.T) {
	pool := guardedPool(t)
	audit.UseDatabase(pool)
	t.Cleanup(func() { audit.UseDatabase(nil) })
	ctx := context.Background()

	stamp := time.Now().UnixNano()
	id := fmt.Sprintf("mn.test.audience.%d", stamp)
	app := catalog.CatalogApp{
		ID: id, Slug: fmt.Sprintf("audience-%d", stamp), Name: "Audience", Version: "1.0.0", Visibility: "public",
		Manifest: catalog.Manifest{
			ID: id, Name: "Audience", Version: "1.0.0", Type: catalog.TypeExternal, Surfaces: []string{catalog.SurfaceUser},
			External: &catalog.ExternalSpec{LaunchURL: "https://audience.test/launch"},
		},
	}
	ai := apps.NewAppInstaller(pool, []catalog.CatalogApp{app}, "1.0.0")
	if err := ai.SyncCatalog(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO registry.local_apps (app_id) VALUES ($1)`, id); err != nil {
		t.Fatalf("local: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.app_audience WHERE app_id = $1`, id)
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.apps WHERE id = $1`, id)
	})
	var listed, other string
	for _, into := range []*string{&listed, &other} {
		if err := pool.QueryRow(ctx, `INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Person')
			 RETURNING id::text`, fmt.Sprintf("audience-%d-%p@audience.test", stamp, into)).Scan(into); err != nil {
			t.Fatalf("person: %v", err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = ANY($1::uuid[])`, []string{listed, other})
	})
	// Installed before an administrator closed it.
	if err := ai.InstallForUser(userCtx(other), other, app.Slug, ""); err != nil {
		t.Fatalf("install before closing: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO registry.app_audience (app_id, user_ids) VALUES ($1, $2::uuid[])`,
		id, []string{listed}); err != nil {
		t.Fatalf("audience: %v", err)
	}

	visible, err := ai.ListForUser(userCtx(other), other, true)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if slices.ContainsFunc(visible, func(a apps.UserApp) bool { return a.ID == id }) {
		t.Fatal("the store lists an app kept from this person")
	}
	if ids, err := ai.GetEnabledAppIDsForUser(userCtx(other), other); err != nil || slices.Contains(ids, id) {
		t.Fatalf("the menu's apps = %v, %v; an app kept from this person is not among them", ids, err)
	}
	if err := ai.SetEnabledForUser(userCtx(other), other, app.Slug, true, ""); !errors.Is(err, apps.ErrAppClosedToUser) {
		t.Fatalf("enable = %v, want ErrAppClosedToUser", err)
	}
	if err := ai.InstallForUser(userCtx(listed), listed, app.Slug, ""); err != nil {
		t.Fatalf("the listed person could not install: %v", err)
	}
}
