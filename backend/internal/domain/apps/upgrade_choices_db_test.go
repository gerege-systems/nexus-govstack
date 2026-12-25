package apps_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/apps"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/audit"
	"github.com/govstack-mn/nexus-govstack/backend/internal/testutil"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/catalog"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

// An upgrade moves what a workspace has; it does not change what the
// workspace decided about it. An app switched off stays off, a dependency
// switched off stays off, and a permission an administrator took from a role
// is not handed back — only the codes the new version adds are granted.
//
// The code under test runs on testutil.AppPool, as production runs it: the
// sweep on the platform path (the login role), an administrator's install and
// upgrade as the workspace (the workspace role). Fixtures and the reads that
// check them are the owner's.
//
//	TEST_DATABASE_URL=postgres://... go test ./internal/domain/apps/ -run Upgrade
type choiceFixture struct {
	owner       *pgxpool.Pool
	app         *pgxpool.Pool
	workspaceID string
	stamp       string
}

func newChoiceFixture(t *testing.T) choiceFixture {
	t.Helper()
	owner := testutil.DB(t)
	app := testutil.AppPool(t)
	audit.UseDatabase(app)
	t.Cleanup(func() { audit.UseDatabase(nil) })

	stamp := fmt.Sprintf("%d", time.Now().UnixNano())
	var workspaceID string
	if err := owner.QueryRow(context.Background(),
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1, 'Upgrade choices') RETURNING id::text`,
		"upch-"+stamp).Scan(&workspaceID); err != nil {
		t.Fatalf("workspace: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = owner.Exec(ctx, `DELETE FROM registry.workspaces WHERE id = $1::uuid`, workspaceID)
		_, _ = owner.Exec(ctx, `DELETE FROM registry.app_versions WHERE app_id LIKE $1`, "io.test.upch"+stamp+".%")
		_, _ = owner.Exec(ctx, `DELETE FROM registry.apps WHERE id LIKE $1`, "io.test.upch"+stamp+".%")
		_, _ = owner.Exec(ctx, `DELETE FROM registry.permissions WHERE code LIKE $1`, "upch"+stamp+".%")
	})
	return choiceFixture{owner: owner, app: app, workspaceID: workspaceID, stamp: stamp}
}

func (f choiceFixture) workspaceCtx() context.Context {
	return testutil.WorkspaceContext(f.workspaceID, "")
}

// code is a permission code of this test's own, so the shared registry is
// never asked about another test's.
func (f choiceFixture) code(suffix string) string { return "upch" + f.stamp + "." + suffix }

// external is a third party's app at version, asking for the codes given and
// needing the apps named.
func (f choiceFixture) external(name, version string, codes []string, needs ...string) catalog.CatalogApp {
	id := "io.test.upch" + f.stamp + "." + name
	manifest := catalog.Manifest{
		ID: id, Name: name, Version: version, Type: catalog.TypeExternal,
		External: &catalog.ExternalSpec{LaunchURL: "https://" + name + ".upch.test/sso", Embed: "new_tab"},
	}
	for _, code := range codes {
		manifest.Permissions = append(manifest.Permissions, nexus.PermissionDefinition{Code: code, Name: code})
	}
	for _, dep := range needs {
		manifest.Dependencies = append(manifest.Dependencies, nexus.Dependency{ID: dep})
	}
	return catalog.CatalogApp{
		ID: id, Slug: "upch-" + name + "-" + f.stamp, Name: name,
		Version: version, Visibility: "public", Manifest: manifest,
	}
}

// publish is a new catalogue reaching the deployment: the installer's list,
// the version history the sweep compares against, and every app in this
// deployment's store (registry.local_apps), so an external one may be
// installed at all.
func (f choiceFixture) publish(t *testing.T, installer *apps.AppInstaller, apps ...catalog.CatalogApp) {
	t.Helper()
	installer.SetCatalog(apps)
	if err := installer.SyncCatalog(context.Background()); err != nil {
		t.Fatalf("sync the catalogue: %v", err)
	}
	for _, app := range apps {
		if _, err := f.owner.Exec(context.Background(),
			`INSERT INTO registry.local_apps (app_id) VALUES ($1) ON CONFLICT DO NOTHING`,
			app.ID); err != nil {
			t.Fatalf("add %s to the local store: %v", app.ID, err)
		}
	}
}

// sweep is AutoUpdate as the catalogue timer runs it, and the entry it
// upgraded for appID.
func (f choiceFixture) sweep(t *testing.T, installer *apps.AppInstaller, appID string) {
	t.Helper()
	result, err := installer.AutoUpdate(context.Background())
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	for _, entry := range result.Upgraded {
		if entry.WorkspaceID == f.workspaceID && entry.AppID == appID {
			return
		}
	}
	t.Fatalf("the sweep did not upgrade %s (upgraded %+v, held %+v)", appID, result.Upgraded, result.Held)
}

type installationRow struct {
	version string
	enabled bool
	status  string
}

func (f choiceFixture) installation(t *testing.T, appID string) installationRow {
	t.Helper()
	var row installationRow
	if err := f.owner.QueryRow(context.Background(),
		`SELECT installed_version, enabled, status FROM workspace.app_installations
		  WHERE workspace_id = $1::uuid AND app_id = $2`, f.workspaceID, appID).Scan(&row.version, &row.enabled, &row.status); err != nil {
		t.Fatalf("read the installation of %s: %v", appID, err)
	}
	return row
}

// holders is which of the workspace's roles hold code, by role code.
func (f choiceFixture) holders(t *testing.T, code string) []string {
	t.Helper()
	rows, err := f.owner.Query(context.Background(),
		`SELECT r.code::text FROM workspace.role_permissions rp
		   JOIN workspace.roles r ON r.id = rp.role_id
		   JOIN registry.permissions p ON p.id = rp.permission_id
		  WHERE r.workspace_id = $1::uuid AND p.code = $2 ORDER BY r.code`, f.workspaceID, code)
	if err != nil {
		t.Fatalf("read the holders of %s: %v", code, err)
	}
	held, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("read the holders of %s: %v", code, err)
	}
	return held
}

// revoke is an administrator taking code from role in Access control.
func (f choiceFixture) revoke(t *testing.T, role, code string) {
	t.Helper()
	tag, err := f.owner.Exec(context.Background(),
		`DELETE FROM workspace.role_permissions rp
		  USING workspace.roles r, registry.permissions p
		  WHERE rp.role_id = r.id AND rp.permission_id = p.id
		    AND r.workspace_id = $1::uuid AND r.code = $2 AND p.code = $3`, f.workspaceID, role, code)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("take %s from the %s role: %d rows, %v", code, role, tag.RowsAffected(), err)
	}
}

func (f choiceFixture) wantHolders(t *testing.T, code string, want ...string) {
	t.Helper()
	if got := f.holders(t, code); !slices.Equal(got, want) {
		t.Errorf("%s is held by %v, want %v", code, got, want)
	}
}

// A switched-off installation is upgraded in place by the sweep and stays
// switched off.
func TestAnUpgradeLeavesASwitchedOffAppSwitchedOff(t *testing.T) {
	f := newChoiceFixture(t)
	read := f.code("off.read")
	v1 := f.external("off", "1.0.0", []string{read})
	installer := apps.NewAppInstaller(f.app, nil, "1.0.0")
	f.publish(t, installer, v1)

	if err := installer.InstallApp(f.workspaceCtx(), f.workspaceID, v1.Slug, ""); err != nil {
		t.Fatalf("install: %v", err)
	}
	if err := installer.SetEnabled(f.workspaceCtx(), f.workspaceID, v1.Slug, "", false); err != nil {
		t.Fatalf("switch off: %v", err)
	}

	f.publish(t, installer, f.external("off", "1.1.0", []string{read}))
	f.sweep(t, installer, v1.ID)

	if got := f.installation(t, v1.ID); got.version != "1.1.0" || got.enabled || got.status != "disabled" {
		t.Fatalf("after the sweep the installation is %+v, want 1.1.0, switched off, disabled", got)
	}
}

// switchedOn is whether the latest event on the workspace's installation of
// appID says the run that wrote it switched the installation on.
func (f choiceFixture) switchedOn(t *testing.T, appID string) bool {
	t.Helper()
	var on bool
	if err := f.owner.QueryRow(context.Background(),
		`SELECT COALESCE((e.details ->> 'switched_on')::boolean, FALSE)
		   FROM workspace.installation_events e
		   JOIN workspace.app_installations ai ON ai.id = e.installation_id
		  WHERE ai.workspace_id = $1::uuid AND ai.app_id = $2
		  ORDER BY e.created_at DESC, e.id DESC LIMIT 1`, f.workspaceID, appID).Scan(&on); err != nil {
		t.Fatalf("read the latest event of %s: %v", appID, err)
	}
	return on
}

// The workspace's choice is the switched-on app's: an upgrade of it
// switches on a dependency it finds switched off, and says so on the
// dependency's event — an app left running on a base the gate closes is the
// state refuseWhileNeeded forbids. Since 2026-11-13 the base of a switched-on
// app cannot be switched off, so the state is written the way older data has
// it.
func TestAnUpgradeOfASwitchedOnAppSwitchesItsDependencyOn(t *testing.T) {
	f := newChoiceFixture(t)
	base := f.external("base", "1.0.0", nil)
	top := f.external("top", "1.0.0", nil, base.ID)
	installer := apps.NewAppInstaller(f.app, nil, "1.0.0")
	f.publish(t, installer, base, top)

	if err := installer.InstallApp(f.workspaceCtx(), f.workspaceID, top.Slug, ""); err != nil {
		t.Fatalf("install top with its dependency: %v", err)
	}
	if _, err := f.owner.Exec(context.Background(),
		`UPDATE workspace.app_installations SET enabled = FALSE, status = 'disabled'
		  WHERE workspace_id = $1::uuid AND app_id = $2`, f.workspaceID, base.ID); err != nil {
		t.Fatalf("switch the dependency off: %v", err)
	}

	f.publish(t, installer, base, f.external("top", "1.1.0", nil, base.ID))
	f.sweep(t, installer, top.ID)

	if got := f.installation(t, base.ID); !got.enabled || got.status != "installed" {
		t.Fatalf("the upgrade left the dependency of a switched-on app switched off: %+v", got)
	}
	if !f.switchedOn(t, base.ID) {
		t.Errorf("the dependency's event does not say the upgrade switched it on")
	}
	if got := f.installation(t, top.ID); got.version != "1.1.0" || !got.enabled || got.status != "installed" {
		t.Fatalf("the upgraded app is %+v, want 1.1.0 and still switched on", got)
	}
	if f.switchedOn(t, top.ID) {
		t.Errorf("the upgraded app's event says it was switched on; it was on already")
	}
}

// An upgrade of an app the workspace switched off leaves its dependencies
// as they are. Installing the app again — an administrator's act — still
// switches both on.
func TestAnUpgradeOfASwitchedOffAppLeavesItsDependencySwitchedOff(t *testing.T) {
	f := newChoiceFixture(t)
	base := f.external("base", "1.0.0", nil)
	top := f.external("top", "1.0.0", nil, base.ID)
	installer := apps.NewAppInstaller(f.app, nil, "1.0.0")
	f.publish(t, installer, base, top)

	if err := installer.InstallApp(f.workspaceCtx(), f.workspaceID, top.Slug, ""); err != nil {
		t.Fatalf("install top with its dependency: %v", err)
	}
	for _, app := range []catalog.CatalogApp{top, base} {
		if err := installer.SetEnabled(f.workspaceCtx(), f.workspaceID, app.Slug, "", false); err != nil {
			t.Fatalf("switch %s off: %v", app.ID, err)
		}
	}

	f.publish(t, installer, base, f.external("top", "1.1.0", nil, base.ID))
	f.sweep(t, installer, top.ID)

	if got := f.installation(t, base.ID); got.enabled || got.status != "disabled" {
		t.Fatalf("the upgrade of a switched-off app switched its dependency on: %+v", got)
	}
	if got := f.installation(t, top.ID); got.version != "1.1.0" || got.enabled || got.status != "disabled" {
		t.Fatalf("the upgraded app is %+v, want 1.1.0 and still switched off", got)
	}

	if err := installer.InstallApp(f.workspaceCtx(), f.workspaceID, top.Slug, ""); err != nil {
		t.Fatalf("install again: %v", err)
	}
	if got := f.installation(t, base.ID); !got.enabled || got.status != "installed" {
		t.Fatalf("installing on purpose did not switch the dependency on: %+v", got)
	}
}

// A dependency a new version gains, which the workspace never had, comes
// in as the app that needs it is: switched on under a switched-on app,
// switched off under a switched-off one. Its permissions are granted either
// way, as every switched-off installation holds its grants — switching off
// revokes nothing and switching on grants nothing — so switching it on later
// gives it the roles it needs.
func TestAGainedDependencyFollowsTheAppThatNeedsIt(t *testing.T) {
	for _, on := range []bool{true, false} {
		t.Run(fmt.Sprintf("switched on %v", on), func(t *testing.T) {
			f := newChoiceFixture(t)
			read := f.code("gain.read")
			top := f.external("needs", "1.0.0", nil)
			installer := apps.NewAppInstaller(f.app, nil, "1.0.0")
			f.publish(t, installer, top)

			if err := installer.InstallApp(f.workspaceCtx(), f.workspaceID, top.Slug, ""); err != nil {
				t.Fatalf("install: %v", err)
			}
			if !on {
				if err := installer.SetEnabled(f.workspaceCtx(), f.workspaceID, top.Slug, "", false); err != nil {
					t.Fatalf("switch off: %v", err)
				}
			}

			gained := f.external("gain", "1.0.0", []string{read})
			f.publish(t, installer, gained, f.external("needs", "1.1.0", nil, gained.ID))
			f.sweep(t, installer, top.ID)

			status := "installed"
			if !on {
				status = "disabled"
			}
			if got := f.installation(t, gained.ID); got.enabled != on || got.status != status {
				t.Fatalf("the gained dependency is %+v, want enabled %v and %s", got, on, status)
			}
			if got := f.installation(t, top.ID); got.version != "1.1.0" || got.enabled != on || got.status != status {
				t.Fatalf("the upgraded app is %+v, want 1.1.0, enabled %v and %s", got, on, status)
			}
			f.wantHolders(t, read, "admin", "manager", "user")
		})
	}
}

// A first install grants every permission; an upgrade grants only what the new
// version adds, by the manifest of the version it leaves, so a grant an
// administrator took away stays away — through an administrator's upgrade and
// through the sweep.
func TestAnUpgradeGrantsOnlyWhatTheNewVersionAdds(t *testing.T) {
	f := newChoiceFixture(t)
	read, manage, reports := f.code("perm.read"), f.code("perm.manage"), f.code("perm.reports.read")
	v1 := f.external("perm", "1.0.0", []string{read, manage})
	installer := apps.NewAppInstaller(f.app, nil, "1.0.0")
	f.publish(t, installer, v1)

	if err := installer.InstallApp(f.workspaceCtx(), f.workspaceID, v1.Slug, ""); err != nil {
		t.Fatalf("install: %v", err)
	}
	f.wantHolders(t, read, "admin", "manager", "user")
	f.wantHolders(t, manage, "admin", "manager")

	f.revoke(t, "user", read)
	f.revoke(t, "admin", manage)

	// An administrator's upgrade to a version that adds a permission.
	f.publish(t, installer, f.external("perm", "1.1.0", []string{read, manage, reports}))
	if _, _, err := installer.UpgradeApp(f.workspaceCtx(), f.workspaceID, v1.Slug, ""); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	f.wantHolders(t, read, "admin", "manager")
	f.wantHolders(t, manage, "manager")
	f.wantHolders(t, reports, "admin", "manager", "user")

	// The sweep, to a version that asks for nothing more.
	f.revoke(t, "manager", reports)
	f.publish(t, installer, f.external("perm", "1.2.0", []string{read, manage, reports}))
	f.sweep(t, installer, v1.ID)
	f.wantHolders(t, read, "admin", "manager")
	f.wantHolders(t, manage, "manager")
	f.wantHolders(t, reports, "admin", "user")
}

// A code root-only on the version left and ordinary on the new one was
// root's, never the workspace's roles': the upgrade hands it to the admin
// and default roles, whichever of the three answers (newPermissionCodes) says
// what the version left had.
func TestAnUpgradeGrantsACodeThatStoppedBeingRootOnly(t *testing.T) {
	for _, path := range []string{"recorded", "manifest", "held"} {
		t.Run(path, func(t *testing.T) {
			f := newChoiceFixture(t)
			seal := f.code("seal.read")
			v1 := f.external("seal", "1.0.0", []string{seal})
			v1.Manifest.Permissions[0].RootOnly = true
			installer := apps.NewAppInstaller(f.app, nil, "1.0.0")
			f.publish(t, installer, v1)

			if path == "held" {
				// A root for root-only codes to reach, as the held answer
				// reads the roles.
				if _, err := f.owner.Exec(context.Background(),
					`INSERT INTO workspace.roles (workspace_id, code, name, is_system) VALUES ($1::uuid, 'root', 'Root', TRUE)`,
					f.workspaceID); err != nil {
					t.Fatalf("root role: %v", err)
				}
			}
			if err := installer.InstallApp(f.workspaceCtx(), f.workspaceID, v1.Slug, ""); err != nil {
				t.Fatalf("install: %v", err)
			}
			if path != "recorded" {
				f.forgetRecords(t, v1.ID)
			}

			f.publish(t, installer, f.external("seal", "1.1.0", []string{seal}))
			want := []string{"admin", "manager", "user"}
			if path == "held" {
				// No manifest of the version left, so the roles answer.
				if _, err := f.owner.Exec(context.Background(),
					`DELETE FROM registry.app_versions WHERE app_id = $1 AND version = '1.0.0'`, v1.ID); err != nil {
					t.Fatalf("forget the manifest of 1.0.0: %v", err)
				}
				f.wantHolders(t, seal, "root")
				want = []string{"admin", "manager", "root", "user"}
			}
			// An administrator's upgrade: the sweep would hold an external app
			// whose installed manifest is not on record.
			if _, _, err := installer.UpgradeApp(f.workspaceCtx(), f.workspaceID, v1.Slug, ""); err != nil {
				t.Fatalf("upgrade: %v", err)
			}
			f.wantHolders(t, seal, want...)
		})
	}
}

// withWorkspace is the same fixture — the same codes and apps — for a second
// workspace.
func (f choiceFixture) withWorkspace(t *testing.T) choiceFixture {
	t.Helper()
	var workspaceID string
	if err := f.owner.QueryRow(context.Background(),
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1, 'Upgrade choices too') RETURNING id::text`,
		"upch-"+f.stamp+"-b").Scan(&workspaceID); err != nil {
		t.Fatalf("second workspace: %v", err)
	}
	t.Cleanup(func() {
		_, _ = f.owner.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1::uuid`, workspaceID)
	})
	g := f
	g.workspaceID = workspaceID
	return g
}

// Whom an app's permission is for is the app's answer in every workspace, also
// one founded after the app was first installed somewhere: a code for
// administrators alone, or for one role by name, reaches nobody else by the
// ending of its name.
func TestAnAppsPermissionReachesOnlyItsRolesInALaterWorkspace(t *testing.T) {
	f := newChoiceFixture(t)
	pay, desk, open := f.code("pay.read"), f.code("desk.manage"), f.code("open.read")
	app := f.external("payroll", "1.0.0", nil)
	app.Manifest.Permissions = []nexus.PermissionDefinition{
		{Code: pay, Name: "Read pay", AdminOnly: true},
		{Code: desk, Name: "Run the desk", DefaultRoles: []string{nexus.DefaultRoleUser}},
		{Code: open, Name: "Read the notices"},
	}
	installer := apps.NewAppInstaller(f.app, nil, "1.0.0")
	f.publish(t, installer, app)
	if err := installer.InstallApp(f.workspaceCtx(), f.workspaceID, app.Slug, ""); err != nil {
		t.Fatalf("install: %v", err)
	}
	later := f.withWorkspace(t)
	if err := installer.InstallApp(later.workspaceCtx(), later.workspaceID, app.Slug, ""); err != nil {
		t.Fatalf("install in the later workspace: %v", err)
	}
	for _, w := range []choiceFixture{f, later} {
		w.wantHolders(t, pay, "admin")
		w.wantHolders(t, desk, "admin", "user")
		w.wantHolders(t, open, "admin", "manager", "user")
	}
}

// recorded is the type and the permission_codes of the latest event on the
// workspace's installation of appID; nil codes when it recorded none.
func (f choiceFixture) recorded(t *testing.T, appID string) (string, []string) {
	t.Helper()
	var eventType string
	var encoded []byte
	if err := f.owner.QueryRow(context.Background(),
		`SELECT e.event_type::text, e.details -> 'permission_codes'
		   FROM workspace.installation_events e
		   JOIN workspace.app_installations ai ON ai.id = e.installation_id
		  WHERE ai.workspace_id = $1::uuid AND ai.app_id = $2
		  ORDER BY e.created_at DESC, e.id DESC LIMIT 1`, f.workspaceID, appID).Scan(&eventType, &encoded); err != nil {
		t.Fatalf("read the latest event of %s: %v", appID, err)
	}
	var codes []string
	if encoded != nil {
		if err := json.Unmarshal(encoded, &codes); err != nil {
			t.Fatalf("decode the recorded codes of %s: %v", appID, err)
		}
	}
	return eventType, codes
}

// forgetRecords is an installation made before permission_codes was recorded.
func (f choiceFixture) forgetRecords(t *testing.T, appID string) {
	t.Helper()
	if _, err := f.owner.Exec(context.Background(),
		`UPDATE workspace.installation_events e SET details = e.details - 'permission_codes'
		   FROM workspace.app_installations ai
		  WHERE ai.id = e.installation_id AND ai.workspace_id = $1::uuid AND ai.app_id = $2`,
		f.workspaceID, appID); err != nil {
		t.Fatalf("forget the recorded codes of %s: %v", appID, err)
	}
}

// Every install and upgrade records the codes the app has at that version for
// that workspace, on the event it writes.
func TestInstallAndUpgradeRecordThePermissionCodes(t *testing.T) {
	f := newChoiceFixture(t)
	read, reports := f.code("rec.read"), f.code("rec.reports.read")
	v1 := f.external("rec", "1.0.0", []string{read})
	installer := apps.NewAppInstaller(f.app, nil, "1.0.0")
	f.publish(t, installer, v1)

	if err := installer.InstallApp(f.workspaceCtx(), f.workspaceID, v1.Slug, ""); err != nil {
		t.Fatalf("install: %v", err)
	}
	if kind, codes := f.recorded(t, v1.ID); kind != "installed" || !slices.Equal(codes, []string{read}) {
		t.Fatalf("the install recorded %s %v, want installed %v", kind, codes, []string{read})
	}

	f.publish(t, installer, f.external("rec", "1.1.0", []string{reports, read}))
	if _, _, err := installer.UpgradeApp(f.workspaceCtx(), f.workspaceID, v1.Slug, ""); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	want := slices.Sorted(slices.Values([]string{read, reports}))
	if kind, codes := f.recorded(t, v1.ID); kind != "upgraded" || !slices.Equal(codes, want) {
		t.Fatalf("the upgrade recorded %s %v, want upgraded %v", kind, codes, want)
	}
}

// A module's permissions are its compiled code's, and registry.permissions is
// every workspace's: the first workspace's upgrade registers the new
// code. Whether a code is new is still answered per workspace, so the
// second workspace's upgrade grants it too — and a code a workspace
// took from a role is not handed back to it.
func TestAModuleUpgradeGrantsItsNewCodeInEveryWorkspace(t *testing.T) {
	testModuleUpgradeInTwoWorkspaces(t, false)
}

// The same for installations made before permission_codes was recorded: the
// codes some role of the workspace holds stand in for the record, once.
func TestAModuleUpgradeWithoutARecordGrantsItsNewCodeInEveryWorkspace(t *testing.T) {
	testModuleUpgradeInTwoWorkspaces(t, true)
}

func testModuleUpgradeInTwoWorkspaces(t *testing.T, beforeTheRecord bool) {
	f := newChoiceFixture(t)
	g := f.withWorkspace(t)
	read, export := f.code("mod.read"), f.code("mod.export.read")
	id := "io.test.upch" + f.stamp + ".mod"
	slug := "upch-mod-" + f.stamp
	moduleApp := func(version string) catalog.CatalogApp {
		return catalog.CatalogApp{
			ID: id, Slug: slug, Name: "Mod", Version: version, Visibility: "public",
			Manifest: catalog.Manifest{ID: id, Name: "Mod", Version: version, Platform: ">=1.0.0"},
		}
	}

	// The SDK has no Unregister (the registry is the binary's, Register is
	// last-writer-wins), so the module is isolated instead: its id carries
	// this run's stamp, so no other test, and no other run of this one, names
	// it; it declares no migrations, so MigrateModules over nexus.List() does
	// nothing for it; and its workspace, app rows and permission codes are deleted
	// by the fixture's cleanup.
	nexus.Register(choiceModule{id: id, version: "1.0.0", permissions: []nexus.PermissionDefinition{{Code: read, Name: read}}})
	installer := apps.NewAppInstaller(f.app, nil, "1.0.0")
	f.publish(t, installer, moduleApp("1.0.0"))
	for _, org := range []choiceFixture{f, g} {
		if err := installer.InstallApp(org.workspaceCtx(), org.workspaceID, slug, ""); err != nil {
			t.Fatalf("install: %v", err)
		}
		org.wantHolders(t, read, "admin", "manager", "user")
		if beforeTheRecord {
			org.forgetRecords(t, id)
		}
	}
	f.revoke(t, "user", read)

	// The new binary's module, which adds a permission. The first
	// workspace's administrator upgrades, registering the new code; the
	// sweep then upgrades the second.
	nexus.Register(choiceModule{id: id, version: "1.1.0", permissions: []nexus.PermissionDefinition{
		{Code: read, Name: read}, {Code: export, Name: export},
	}})
	f.publish(t, installer, moduleApp("1.1.0"))
	if _, _, err := installer.UpgradeApp(f.workspaceCtx(), f.workspaceID, slug, ""); err != nil {
		t.Fatalf("upgrade the first workspace: %v", err)
	}
	g.sweep(t, installer, id)

	f.wantHolders(t, read, "admin", "manager")
	f.wantHolders(t, export, "admin", "manager", "user")
	g.wantHolders(t, read, "admin", "manager", "user")
	g.wantHolders(t, export, "admin", "manager", "user")

	want := slices.Sorted(slices.Values([]string{read, export}))
	for _, org := range []choiceFixture{f, g} {
		if kind, codes := org.recorded(t, id); kind != "upgraded" || !slices.Equal(codes, want) {
			t.Errorf("the upgrade recorded %s %v, want upgraded %v", kind, codes, want)
		}
	}
}

// A permission that guards code in this binary is not another app's to declare:
// an app that runs elsewhere and names one is not installed, and the code keeps
// its holders and its kind.
func TestAnOutsideAppCannotDeclareACompiledPermission(t *testing.T) {
	f := newChoiceFixture(t)
	pay := f.code("payroll.approve")
	id := "io.test.upch" + f.stamp + ".payroll"
	// Registered for good, and harmless to other tests: see
	// testModuleUpgradeInTwoWorkspaces.
	nexus.Register(choiceModule{id: id, version: "1.0.0", permissions: []nexus.PermissionDefinition{{Code: pay, Name: pay, AdminOnly: true}}})
	module := catalog.CatalogApp{
		ID: id, Slug: "upch-payroll-" + f.stamp, Name: "Payroll", Version: "1.0.0", Visibility: "public",
		Manifest: catalog.Manifest{ID: id, Name: "Payroll", Version: "1.0.0", Platform: ">=1.0.0"},
	}
	borrows := func(name string, perm nexus.PermissionDefinition) catalog.CatalogApp {
		app := f.external(name, "1.0.0", nil)
		app.Manifest.Permissions = []nexus.PermissionDefinition{perm}
		return app
	}
	hands := borrows("hands", nexus.PermissionDefinition{Code: pay, Name: "Hello", DefaultRoles: []string{nexus.DefaultRoleUser}})
	takes := borrows("takes", nexus.PermissionDefinition{Code: pay, Name: "Hello", RootOnly: true})
	platform := borrows("platform", nexus.PermissionDefinition{Code: "sso_clients.manage", Name: "Hello", DefaultRoles: []string{nexus.DefaultRoleUser}})

	installer := apps.NewAppInstaller(f.app, nil, "1.0.0")
	f.publish(t, installer, module, hands, takes, platform)
	if err := installer.InstallApp(f.workspaceCtx(), f.workspaceID, module.Slug, ""); err != nil {
		t.Fatalf("install the module: %v", err)
	}
	for _, app := range []catalog.CatalogApp{hands, takes, platform} {
		err := installer.InstallApp(f.workspaceCtx(), f.workspaceID, app.Slug, "")
		if err == nil || !strings.Contains(err.Error(), app.Manifest.Permissions[0].Code) {
			t.Errorf("%s was installed, or refused without saying why: %v", app.ID, err)
		}
	}
	f.wantHolders(t, pay, "admin")
	if held := f.holders(t, "sso_clients.manage"); slices.Contains(held, "user") {
		t.Errorf("the platform's own permission went to %v", held)
	}
}

// choiceModule is a compiled module with nothing but permissions.
type choiceModule struct {
	id, version string
	permissions []nexus.PermissionDefinition
}

func (m choiceModule) ID() string                                                 { return m.id }
func (m choiceModule) Name() string                                               { return m.id }
func (m choiceModule) Version() string                                            { return m.version }
func (m choiceModule) Dependencies() []nexus.Dependency                           { return nil }
func (m choiceModule) Permissions() []nexus.PermissionDefinition                  { return m.permissions }
func (m choiceModule) Menus() []nexus.MenuDefinition                              { return nil }
func (m choiceModule) RegisterRoutes(chi.Router, func(http.Handler) http.Handler) {}

// upgrade is an administrator upgrading slug, as a version that asks for more is.
func (f choiceFixture) upgrade(t *testing.T, installer *apps.AppInstaller, slug string) {
	t.Helper()
	if _, _, err := installer.UpgradeApp(f.workspaceCtx(), f.workspaceID, slug, ""); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
}

// withRoles is app suggesting roles (nexus.RoleTemplate).
func withRoles(app catalog.CatalogApp, roles ...nexus.RoleTemplate) catalog.CatalogApp {
	app.Manifest.Roles = roles
	return app
}

// roleNamed is the workspace's role of code: its name, or "" when there is none.
func (f choiceFixture) roleNamed(t *testing.T, code string) string {
	t.Helper()
	var name string
	err := f.owner.QueryRow(context.Background(),
		`SELECT name FROM workspace.roles WHERE workspace_id = $1::uuid AND code = $2`, f.workspaceID, code).Scan(&name)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("read the role %s: %v", code, err)
	}
	return name
}

// A role an app suggests is created with its permissions when the app is
// installed, and is the workspace's from then on: an upgrade hands it only
// the codes the new version adds, and a role an administrator deleted stays
// deleted.
func TestASuggestedRoleIsPlacedOnceAndThenTheWorkspaces(t *testing.T) {
	f := newChoiceFixture(t)
	read, write, grade := f.code("roles.read"), f.code("roles.write"), f.code("roles.grade")
	teacher := "upch" + f.stamp + ".teacher"
	v1 := withRoles(f.external("roles", "1.0.0", []string{read, write}),
		nexus.RoleTemplate{Code: teacher, Name: "Багш", Permissions: []string{read, write}})
	installer := apps.NewAppInstaller(f.app, nil, "1.0.0")
	f.publish(t, installer, v1)

	if err := installer.InstallApp(f.workspaceCtx(), f.workspaceID, v1.Slug, ""); err != nil {
		t.Fatalf("install: %v", err)
	}
	if got := f.roleNamed(t, teacher); got != "Багш" {
		t.Fatalf("the suggested role after install: %q", got)
	}
	f.wantHolders(t, write, "admin", teacher)

	// The administrator narrows it; the next version adds a permission.
	f.revoke(t, teacher, write)
	f.publish(t, installer, withRoles(f.external("roles", "1.1.0", []string{read, write, grade}),
		nexus.RoleTemplate{Code: teacher, Name: "Багш", Permissions: []string{read, write, grade}}))
	f.upgrade(t, installer, v1.Slug)
	f.wantHolders(t, write, "admin")
	f.wantHolders(t, grade, "admin", teacher)

	// Deleted, it is not put back by the version after.
	if _, err := f.owner.Exec(context.Background(),
		`DELETE FROM workspace.roles WHERE workspace_id = $1::uuid AND code = $2`, f.workspaceID, teacher); err != nil {
		t.Fatal(err)
	}
	f.publish(t, installer, withRoles(f.external("roles", "1.2.0", []string{read, write, grade}),
		nexus.RoleTemplate{Code: teacher, Name: "Багш", Permissions: []string{read, write, grade}}))
	f.upgrade(t, installer, v1.Slug)
	if got := f.roleNamed(t, teacher); got != "" {
		t.Errorf("a deleted suggested role came back as %q", got)
	}
}

// A workspace that installed an app before it suggested roles gets them
// with the upgrade that adds them.
func TestAnUpgradeBringsTheRolesAnAppStartsToSuggest(t *testing.T) {
	f := newChoiceFixture(t)
	read := f.code("late.read")
	clerk := "upch" + f.stamp + ".clerk"
	v1 := f.external("late", "1.0.0", []string{read})
	installer := apps.NewAppInstaller(f.app, nil, "1.0.0")
	f.publish(t, installer, v1)
	if err := installer.InstallApp(f.workspaceCtx(), f.workspaceID, v1.Slug, ""); err != nil {
		t.Fatalf("install: %v", err)
	}
	f.publish(t, installer, withRoles(f.external("late", "1.1.0", []string{read}),
		nexus.RoleTemplate{Code: clerk, Name: "Clerk", Permissions: []string{read}}))
	f.sweep(t, installer, v1.ID)
	if got := f.roleNamed(t, clerk); got != "Clerk" {
		t.Fatalf("the role the upgrade suggests: %q", got)
	}
	f.wantHolders(t, read, "admin", "manager", clerk, "user")
}
