package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/catalog"

	"github.com/google/uuid"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// appPermissions is what an app asks for, each definition checked.
//
// Where the permissions come from follows what the app is. A module's are read
// from the compiled module, which is the code that will enforce them; an
// external app has no code here, so its manifest is the only statement of what
// it asks for — and the manifest arrived signed by the registry.
func appPermissions(app catalog.CatalogApp) ([]nexus.PermissionDefinition, error) {
	permissions := app.Manifest.Permissions
	if app.Manifest.IsCompiled() {
		// Get returning !ok used to fall through to a nil-interface method
		// call and panic the request.
		mod, ok := nexus.Get(app.ID)
		if !ok {
			return nil, fmt.Errorf("compile-time module missing for %s", app.ID)
		}
		permissions = mod.Permissions()
	}
	for _, perm := range permissions {
		// Refused before anything is written. A definition that is both
		// AdminOnly and asks for default roles, or that names a role that does
		// not exist, is a statement its author believes and the platform cannot
		// keep — and the failure it would otherwise produce is a permission
		// quietly reaching more people or fewer than intended.
		if err := perm.Validate(); err != nil {
			return nil, fmt.Errorf("app %s: %w", app.ID, err)
		}
	}
	return permissions, nil
}

// platformPermissions are the codes the platform's own routes ask for or its
// baseline registers.
var platformPermissions = []string{
	"ai.read", "workspace.read", "workspace.manage", "sso_clients.read", "sso_clients.manage",
}

// refuseBorrowedPermissions refuses an app that runs elsewhere — external or a
// package — declaring a permission that guards code in this binary: the
// platform's, or a compiled module's. Its manifest would decide who holds it.
// The catalogue holds a code to one app (catalog.ValidateCatalog), but knows
// neither of these.
func refuseBorrowedPermissions(app catalog.CatalogApp, permissions []nexus.PermissionDefinition) error {
	if app.Manifest.IsCompiled() || len(permissions) == 0 {
		return nil
	}
	owner := map[string]string{}
	for _, module := range nexus.List() {
		for _, perm := range module.Permissions() {
			owner[perm.Code] = "the module " + module.ID()
		}
	}
	for _, code := range platformPermissions {
		owner[code] = "the platform"
	}
	for _, perm := range permissions {
		if whose := owner[perm.Code]; whose != "" {
			return fmt.Errorf("app %s declares the permission %s, which belongs to %s; its publisher has to give it a code of its own",
				app.ID, perm.Code, whose)
		}
	}
	return nil
}

// permissionWriter is the pool on the platform path, or a test's transaction.
type permissionWriter interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// registerAppPermissions writes an app's permissions into the registry every
// workspace shares.
//
// Before the installation's transaction and on the platform path, for the
// reason the module's own schema is (runModuleMigrations): registry.permissions
// is the deployment's, not the installing workspace's — one row per code, read by
// every workspace's role editor, its root_only deciding for all of them. The
// workspace role only reads it (00209); a session bound to one workspace that
// could insert or flip root_only would be deciding for every other. A failed
// install leaves the rows behind, which is the state a second workspace installing
// the app finds anyway.
func registerAppPermissions(ctx context.Context, db permissionWriter, app catalog.CatalogApp) error {
	permissions, err := appPermissions(app)
	if err != nil {
		return err
	}
	if err := refuseBorrowedPermissions(app, permissions); err != nil {
		return err
	}
	for _, perm := range permissions {
		// root_only follows the module's current declaration: a permission an
		// app has since made root's must stop being anybody else's.
		permID := uuid.New().String()
		if _, err := db.Exec(ctx,
			`INSERT INTO registry.permissions (id, code, name, description, root_only)
			 VALUES ($1, $2, $3, $4, $5)
			 ON CONFLICT (code) DO UPDATE SET root_only = EXCLUDED.root_only
			 WHERE registry.permissions.root_only IS DISTINCT FROM EXCLUDED.root_only`,
			permID, perm.Code, perm.Name, perm.Description, perm.RootOnly); err != nil {
			return fmt.Errorf("register permission %s for %s: %w", perm.Code, app.ID, err)
		}
	}
	return nil
}

// grantAppPermissions hands an app's permissions, which registerAppPermissions
// has written, to the workspace's default roles.
//
// Every statement here is now checked. They used to be written `_, _ =`, so a
// workspace could finish an installation with none of the app's permissions
// granted and be told it had succeeded — the app then appeared installed and
// refused every request behind it.
//
// only nil grants every permission (an install). Non-nil — an upgrade, from
// newPermissionCodes — grants the admin and default roles only the codes it
// holds: every other code the workspace already had before this version,
// and whether a role still has it is the workspace's decision, which an
// upgrade used to undo by putting back every grant an administrator had taken
// away. A root-only
// permission is handled the same either way: it is the platform's to place,
// not an administrator's (access refuses granting or revoking one by hand).
func (ai *AppInstaller) grantAppPermissions(ctx context.Context, tx pgx.Tx, workspaceID, adminRoleID string, app catalog.CatalogApp, only map[string]bool) error {
	permissions, err := appPermissions(app)
	if err != nil {
		return err
	}

	for _, perm := range permissions {
		// A root-only permission is the workspace's root's and nobody else's: not
		// the admin role's, not a default role's. A workspace with no root (one an
		// operator opened, a sandbox) leaves it with nobody — which is the point.
		if perm.RootOnly {
			if _, err := tx.Exec(ctx,
				`DELETE FROM workspace.role_permissions rp
				  USING workspace.roles r, registry.permissions p
				  WHERE rp.role_id = r.id AND rp.permission_id = p.id
				    AND r.workspace_id = $1 AND r.code <> $2 AND p.code = $3`,
				workspaceID, nexus.RoleRoot, perm.Code); err != nil {
				return fmt.Errorf("take %s from the roles that are not root: %w", perm.Code, err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO workspace.role_permissions(role_id,permission_id)
				SELECT r.id,p.id FROM workspace.roles r JOIN registry.permissions p ON p.code=$3
				WHERE r.workspace_id=$1 AND r.code=$2 ON CONFLICT DO NOTHING`,
				workspaceID, nexus.RoleRoot, perm.Code); err != nil {
				return fmt.Errorf("grant %s to the root role: %w", perm.Code, err)
			}
			continue
		}

		if only != nil && !only[perm.Code] {
			continue
		}

		// Grant to workspace admin role
		if adminRoleID != "" {
			if _, err := tx.Exec(ctx,
				`INSERT INTO workspace.role_permissions (role_id, permission_id)
				 SELECT $1, p.id FROM registry.permissions p WHERE p.code = $2
				 ON CONFLICT DO NOTHING`, adminRoleID, perm.Code); err != nil {
				return fmt.Errorf("grant %s to the admin role: %w", perm.Code, err)
			}
		}

		// A permission the module marks administrative stops here. The admin
		// role has it from the grant above; the default manager and user roles
		// do not get it, and an administrator who wants somebody to have it
		// says so in Access control.
		if perm.AdminOnly {
			continue
		}

		for _, roleCode := range defaultRolesFor(perm) {
			if _, err := tx.Exec(ctx, `INSERT INTO workspace.role_permissions(role_id,permission_id)
				SELECT r.id,p.id FROM workspace.roles r JOIN registry.permissions p ON p.code=$3
				WHERE r.workspace_id=$1 AND r.code=$2 AND r.active ON CONFLICT DO NOTHING`,
				workspaceID, roleCode, perm.Code); err != nil {
				return fmt.Errorf("grant %s to the %s role: %w", perm.Code, roleCode, err)
			}
		}
	}
	return nil
}

// newPermissionCodes is which of app's permission codes this workspace's
// installation (installID) did not have on the version it is leaving
// (fromVersion) — what an upgrade hands to the workspace's admin and
// default roles. Never nil.
//
// It is answered per workspace, never from what the deployment as a whole
// has seen: registry.permissions is shared, so a code the first workspace's
// upgrade registered would look old to every workspace upgraded after it,
// and a new feature would reach only the first. In order:
//
//  1. The codes recorded on the installation's latest install or upgrade
//     event (permission_codes, which installOrUpgradeWith writes on both):
//     exactly what this workspace had, whatever kind of app it is.
//  2. For an external or package app, the manifest of the version being left
//     in registry.app_versions (SyncCatalog). Its permissions are its
//     manifest's, so that is exact too.
//  3. Otherwise — an installation made before permission_codes was recorded,
//     of a module (whose permissions are compiled code, and the code of the
//     version being left is no longer in this binary) or of an external app
//     older than the version history — the codes some role of this
//     workspace holds (heldPermissionCodes): a code no role of the
//     workspace holds is new to it. That never puts back a grant an
//     administrator took away. The admin role's permissions cannot be edited
//     in Access control ("managed automatically"), and every install and
//     upgrade before permission_codes was recorded granted the admin role
//     every code of its version that is not root-only — so a code of the
//     version being left is still held by the admin role at least, and one
//     that no role holds was never granted to this workspace. Only an
//     workspace that had no admin role when it installed could be handed
//     a code its version already had, and then only one its administrators
//     had taken from every role it reached. This upgrade records
//     permission_codes, so the answer is used at most once per workspace
//     and app.
//
// The third has one more edge, narrow: seed_workspace_access_roles hands the
// admin role of a workspace created after a code was registered — by any
// workspace's install — every code in registry.permissions that is not
// root-only, whether or not its installed version has it; until migration
// 00003 it handed them by suffix to manager and user as well. Such a code reads
// as held there, so an upgrade that brings it does not grant it by the app's
// own answer (DefaultRoles, AdminOnly): the workspace keeps what the seed gave.
//
// A root-only code is never in the before set, on any of the three paths
// (permissionCodes, manifestPermissionCodes, heldPermissionCodes leave it
// out): it was root's, not the workspace's roles', so a code a new version
// makes ordinary is new to those roles and reaches the admin and default ones.
func newPermissionCodes(ctx context.Context, tx pgx.Tx, workspaceID, installID string, app catalog.CatalogApp, fromVersion string) (map[string]bool, error) {
	codes, err := permissionCodes(app)
	if err != nil {
		return nil, err
	}

	before, err := recordedPermissionCodes(ctx, tx, installID)
	if err != nil {
		return nil, err
	}
	if before == nil && !app.Manifest.IsCompiled() {
		if before, err = manifestPermissionCodes(ctx, tx, app.ID, fromVersion); err != nil {
			return nil, err
		}
	}
	if before == nil {
		if before, err = heldPermissionCodes(ctx, tx, workspaceID, codes); err != nil {
			return nil, err
		}
	}

	fresh := make(map[string]bool)
	for _, code := range codes {
		if !before[code] {
			fresh[code] = true
		}
	}
	return fresh, nil
}

// permissionCodes is the codes of app's permissions that are not root-only,
// sorted: the ones the admin and default roles are handed, which is what an
// upgrade diffs. A root-only one is grantAppPermissions' to place whatever
// the diff says. Never nil, so an app with none is recorded as [] rather than
// as no record.
func permissionCodes(app catalog.CatalogApp) ([]string, error) {
	permissions, err := appPermissions(app)
	if err != nil {
		return nil, err
	}
	codes := make([]string, 0, len(permissions))
	for _, perm := range permissions {
		if perm.RootOnly {
			continue
		}
		codes = append(codes, perm.Code)
	}
	slices.Sort(codes)
	return slices.Compact(codes), nil
}

// recordedPermissionCodes is the permission_codes the installation's latest
// install or upgrade event recorded, or nil when that event predates the
// record (or there is none).
func recordedPermissionCodes(ctx context.Context, tx pgx.Tx, installID string) (map[string]bool, error) {
	var encoded []byte
	err := tx.QueryRow(ctx,
		`SELECT details -> 'permission_codes'
		   FROM workspace.installation_events
		  WHERE installation_id = $1::uuid AND event_type IN ('installed', 'upgraded')
		  ORDER BY created_at DESC, id DESC
		  LIMIT 1`, installID).Scan(&encoded)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the permission codes recorded for installation %s: %w", installID, err)
	}
	if encoded == nil {
		return nil, nil
	}
	var recorded []string
	if err := json.Unmarshal(encoded, &recorded); err != nil {
		return nil, fmt.Errorf("decode the permission codes recorded for installation %s: %w", installID, err)
	}
	if recorded == nil {
		// A JSON null is no record; [] is a record of none.
		return nil, nil
	}
	set := make(map[string]bool, len(recorded))
	for _, code := range recorded {
		set[code] = true
	}
	return set, nil
}

// manifestPermissionCodes is the permission codes the manifest of appID at
// version states that are not root-only there, or nil when
// registry.app_versions has no such version.
func manifestPermissionCodes(ctx context.Context, tx pgx.Tx, appID, version string) (map[string]bool, error) {
	var encoded []byte
	err := tx.QueryRow(ctx,
		`SELECT manifest FROM registry.app_versions WHERE app_id = $1::varchar AND version = $2::varchar`,
		appID, version).Scan(&encoded)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the manifest of %s %s: %w", appID, version, err)
	}
	var previous catalog.Manifest
	if err := json.Unmarshal(encoded, &previous); err != nil {
		return nil, fmt.Errorf("decode the manifest of %s %s: %w", appID, version, err)
	}
	set := make(map[string]bool, len(previous.Permissions))
	for _, perm := range previous.Permissions {
		if perm.RootOnly {
			continue
		}
		set[perm.Code] = true
	}
	return set, nil
}

// heldPermissionCodes is which of codes any role of the workspace other
// than root holds. Root's are left out: a root-only code is held by root
// alone (grantAppPermissions), and registry.permissions.root_only already
// says what the new version declares (registerAppPermissions runs first), so
// root holding a code is how a code that was root-only on the version being
// left still shows.
func heldPermissionCodes(ctx context.Context, tx pgx.Tx, workspaceID string, codes []string) (map[string]bool, error) {
	held := make(map[string]bool, len(codes))
	if len(codes) == 0 {
		return held, nil
	}
	rows, err := tx.Query(ctx,
		`SELECT DISTINCT p.code::text
		   FROM workspace.role_permissions rp
		   JOIN workspace.roles r ON r.id = rp.role_id
		   JOIN registry.permissions p ON p.id = rp.permission_id
		  WHERE r.workspace_id = $1::uuid AND r.code <> $3::varchar AND p.code = ANY ($2::text[])`,
		workspaceID, codes, nexus.RoleRoot)
	if err != nil {
		return nil, fmt.Errorf("read the permissions the workspace's roles hold: %w", err)
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("read the permissions the workspace's roles hold: %w", err)
	}
	for _, code := range found {
		held[code] = true
	}
	return held, nil
}

// defaultRolesFor is who gets this permission when the app is installed.
//
// The app's own answer, when it gave one. When it did not, the suffix rule the
// platform has always used stands in: `.read` to everybody, `.manage` to
// managers.
//
// Deprecated: the suffix fallback. A naming convention should not be a
// contract — it cannot express "apply for a service", it cannot be checked, and
// it silently decides who may do something for every module that has not heard
// of it. A permission with no DefaultRoles will reach no default role in v2;
// see docs/MODULES.md. Until then a module that says nothing keeps exactly
// the grants it had.
func defaultRolesFor(perm nexus.PermissionDefinition) []string {
	if len(perm.DefaultRoles) > 0 {
		return perm.DefaultRoles
	}
	switch {
	case strings.HasSuffix(perm.Code, ".read"):
		return []string{nexus.DefaultRoleManager, nexus.DefaultRoleUser}
	case strings.HasSuffix(perm.Code, ".manage"):
		return []string{nexus.DefaultRoleManager}
	default:
		return nil
	}
}

// recordInstallationEvent appends one line to an installation's history.
// details is encoded as the event's jsonb details.
//
// created_at is the database's clock (clock_timestamp()), never this
// replica's: the latest event is picked by it (recordedPermissionCodes, the
// held queries), and two replicas whose clocks disagree would otherwise order
// one installation's events by whichever wrote them.
func recordInstallationEvent(ctx context.Context, tx pgx.Tx, installID, eventType string, details any) error {
	encoded, err := json.Marshal(details)
	if err != nil {
		return fmt.Errorf("encode %s event details: %w", eventType, err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO workspace.installation_events (id, installation_id, event_type, details, created_at)
		 VALUES ($1::uuid, $2::uuid, $3::varchar, $4::jsonb, clock_timestamp())`,
		uuid.New().String(), installID, eventType, encoded); err != nil {
		return fmt.Errorf("record %s event: %w", eventType, err)
	}
	return nil
}
