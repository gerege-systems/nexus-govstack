/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A person's own App Store: apps installed for one user rather than for a
 * workspace.
 *
 * It sits beside the workspace's installer rather than replacing it —
 * workspace.person_app_installations is keyed by user_id, not workspace_id, and
 * row-level security (migration 00112) enforces that isolation the same way
 * 00102/00111 do for a person's other tables: `user_id = app.current_user`,
 * which dbguard binds on every request whether or not the caller is standing
 * in a workspace. There is nothing to widen here the way
 * GetInstallationsForTenant's callers widen across a session's allowed
 * workspaces — a person's own installs are never read on anybody's behalf but
 * their own.
 *
 * The catalogue is the one the workspace's store reads too (GetCatalog),
 * filtered to the person surface instead of the workspace one.
 */

package apps

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// ErrNotUserApp is returned when a slug names no app in the catalogue, or
// names one that has no person surface. The two collapse into one sentinel
// because either way this store has nothing to offer for that slug — a person
// asking to install a workspace-only app gets the same answer as one asking
// for a slug that does not exist.
var ErrNotUserApp = errors.New("app not found in the store catalog, or has no person surface")

// ErrNotRunnable is returned when a person-surface app is in the catalogue but
// this binary cannot run it — no compiled module, and not external.
var ErrNotRunnable = errors.New("that app is not compiled into this deployment")

// UserApp is one row of a person's own store: the shape mirrors the
// workspace store's response (see HandleListStoreApps' StoreAppResponse) —
// the same catalogue, filtered to a different surface and installed against a
// different key.
type UserApp struct {
	catalog.CatalogApp
	// Source says whether this row is one of the platform's own installable
	// apps («Миний гэр», the demo apps) or a catalogue publisher's.
	Source   string `json:"source"`
	Runnable bool   `json:"runnable"`
	// Local: in this deployment's store, so it may be installed (global lists the rest too).
	Local bool `json:"local"`
	// Core: one of the platform's core apps (CoreApps), the person's without asking and not theirs to remove.
	Core             bool   `json:"core,omitempty"`
	Installed        bool   `json:"installed"`
	Enabled          bool   `json:"enabled"`
	InstalledVersion string `json:"installed_version,omitempty"`
}

// userRow is one line of workspace.person_app_installations.
type userRow struct {
	version string
	enabled bool
}

// userRows reads what this user has installed.
func (ai *AppInstaller) userRows(ctx context.Context, userID string) (map[string]userRow, error) {
	rows, err := ai.db.Query(ctx,
		`SELECT app_id, installed_version, enabled
		   FROM workspace.user_app_installations WHERE user_id = $1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]userRow{}
	for rows.Next() {
		var id string
		var r userRow
		if err := rows.Scan(&id, &r.version, &r.enabled); err != nil {
			return nil, err
		}
		out[id] = r
	}
	return out, rows.Err()
}

// ensureUserDefaults installs the person-surface core apps every person
// starts with (DefaultUserApps) for this user, where they have no
// row for one yet. It runs on the two reads a person's shell makes — the menu
// and the store — rather than at sign-up, because people are created by more
// paths than one (e-ID sign-in, the seeder, an invitation) and a default that
// depended on each of them remembering would be missing for somebody.
//
// ON CONFLICT DO NOTHING is what makes a removal last: UninstallForUser
// keeps a default app's row with enabled = FALSE, and this passes it over —
// the rule EnsureDefaultApps follows for a workspace.
//
// The WHERE clause is person_isolation's own test (00112): a connection bound
// to one person that reads about another writes nothing, rather than having
// the policy refuse the INSERT and fail the read with it.
func (ai *AppInstaller) ensureUserDefaults(ctx context.Context, userID string) error {
	if userID == "" {
		return nil
	}
	for _, id := range append(slices.Clone(DefaultUserApps), coreIDs()...) {
		app, ok := ai.GetAppByID(id)
		// A core app with no screens for a person is the workspaces' alone.
		if !ok || !app.Manifest.HasSurface(catalog.SurfaceUser) {
			continue
		}
		// A core app found switched off is switched back on ($4); a default stays as the person left it.
		if _, err := ai.db.Exec(ctx,
			`INSERT INTO workspace.user_app_installations (user_id, app_id, installed_version, enabled, installed_at, updated_at)
			 SELECT $1::uuid, $2, $3, TRUE, NOW(), NOW()
			 WHERE COALESCE(NULLIF(current_setting('app.current_user', true), '')::uuid = $1::uuid, TRUE)
			 ON CONFLICT (user_id, app_id) DO UPDATE SET enabled = TRUE, updated_at = NOW()
			   WHERE $4 AND NOT workspace.user_app_installations.enabled`, userID, app.ID, app.Version, IsCore(app.ID)); err != nil {
			return fmt.Errorf("install the default %s for a person: %w", app.ID, err)
		}
	}
	return nil
}

// userApp resolves a slug to a catalogue entry on the person surface, or
// ErrNotUserApp — whether the slug is unknown or the app simply has no
// screens here.
func (ai *AppInstaller) userApp(slug string) (catalog.CatalogApp, error) {
	app, ok := ai.GetAppBySlug(slug)
	if !ok || !app.Manifest.HasSurface(catalog.SurfaceUser) {
		return catalog.CatalogApp{}, ErrNotUserApp
	}
	return app, nil
}

// ListForUser is the store's table for one user: every catalogue app on the
// person surface, with what this deployment can and has done with it for
// them. global keeps what is not in the local store as well (?scope=global).
func (ai *AppInstaller) ListForUser(ctx context.Context, userID string, global bool) ([]UserApp, error) {
	if err := ai.ensureUserDefaults(ctx, userID); err != nil {
		return nil, err
	}
	installed, err := ai.userRows(ctx, userID)
	if err != nil {
		return nil, err
	}
	local, err := ai.LocalApps(ctx)
	if err != nil {
		return nil, err
	}
	closed, err := ai.closedToUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	available := ai.GetCatalog()
	out := make([]UserApp, 0, len(available))
	for _, app := range available {
		// An app an administrator keeps from this person is not theirs to see.
		if !app.Manifest.HasSurface(catalog.SurfaceUser) || closed[app.ID] {
			continue
		}
		// What this person already has stays listed, so they can still
		// switch it off or remove it after it left the store.
		if _, has := installed[app.ID]; !has && !global && !localIn(local, app.ID) {
			continue
		}
		source := "catalog"
		held, has := installed[app.ID]
		out = append(out, UserApp{
			CatalogApp: app, Source: source, Runnable: runnableHere(app), Local: localIn(local, app.ID), Core: IsCore(app.ID),
			Installed: has, Enabled: has && held.enabled, InstalledVersion: held.version,
		})
	}
	return out, nil
}

// InstallForUser puts a person-surface app into this user's own store.
//
// reason travels into the audit row when given, but is not required the way
// an action on somebody else would: this is the caller's
// own account, and there is no second person a step-up would be proving
// anything to.
func (ai *AppInstaller) InstallForUser(ctx context.Context, userID, slug, reason string) error {
	app, err := ai.userApp(slug)
	if err != nil {
		return err
	}
	if !runnableHere(app) {
		return ErrNotRunnable
	}
	if err := ai.requireLocal(ctx, app.ID, ErrNotUserApp); err != nil {
		return err
	}
	if err := ai.requireOpenToUser(ctx, userID, app.ID); err != nil {
		return err
	}
	now := time.Now()
	if _, err := ai.db.Exec(ctx,
		`INSERT INTO workspace.user_app_installations (user_id, app_id, installed_version, enabled, installed_at, updated_at)
		 VALUES ($1, $2, $3, TRUE, $4, $4)
		 ON CONFLICT (user_id, app_id) DO UPDATE SET
		     installed_version = EXCLUDED.installed_version, enabled = TRUE, updated_at = EXCLUDED.updated_at`,
		userID, app.ID, app.Version, now); err != nil {
		return fmt.Errorf("install %s for a person: %w", app.ID, err)
	}
	audit.Record(ctx, audit.NoWorkspace, userID, "user.app.install", app.ID, auditDetails(app.Slug, reason, map[string]any{
		"version": app.Version,
	}))
	ai.syncPackages(ctx)
	return nil
}

// UpgradeForUser moves this user's installation to the catalogue's version.
func (ai *AppInstaller) UpgradeForUser(ctx context.Context, userID, slug, reason string) (from, to string, err error) {
	app, err := ai.userApp(slug)
	if err != nil {
		return "", "", err
	}
	if !runnableHere(app) {
		return "", "", ErrNotRunnable
	}
	var installed string
	err = ai.db.QueryRow(ctx,
		`SELECT installed_version FROM workspace.user_app_installations WHERE user_id = $1 AND app_id = $2`,
		userID, app.ID).Scan(&installed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", fmt.Errorf("%w: %s", ErrNotInstalled, slug)
	}
	if err != nil {
		return "", "", fmt.Errorf("read a person's installation of %s: %w", app.ID, err)
	}
	if !catalog.IsNewerVersion(app.Version, installed) {
		return installed, app.Version, ErrAlreadyCurrent
	}
	if _, err := ai.db.Exec(ctx,
		`UPDATE workspace.user_app_installations SET installed_version = $1, updated_at = $2
		   WHERE user_id = $3 AND app_id = $4`, app.Version, time.Now(), userID, app.ID); err != nil {
		return installed, app.Version, fmt.Errorf("move a person's installation of %s: %w", app.ID, err)
	}
	audit.Record(ctx, audit.NoWorkspace, userID, "user.app.upgrade", app.ID, auditDetails(app.Slug, reason, map[string]any{
		"from": installed, "to": app.Version,
	}))
	return installed, app.Version, nil
}

// SetEnabledForUser switches an installed app on or off without forgetting
// it.
func (ai *AppInstaller) SetEnabledForUser(ctx context.Context, userID, slug string, enabled bool, reason string) error {
	app, err := ai.userApp(slug)
	if err != nil {
		return err
	}
	if !enabled && IsCore(app.ID) {
		return fmt.Errorf("%w: %s", ErrCoreApp, slug)
	}
	if enabled {
		if err := ai.requireLocal(ctx, app.ID, ErrNotUserApp); err != nil {
			return err
		}
		if err := ai.requireOpenToUser(ctx, userID, app.ID); err != nil {
			return err
		}
	}
	tag, err := ai.db.Exec(ctx,
		`UPDATE workspace.user_app_installations SET enabled = $1, updated_at = NOW()
		   WHERE user_id = $2 AND app_id = $3`, enabled, userID, app.ID)
	if err != nil {
		return fmt.Errorf("set enabled on a person's installation of %s: %w", app.ID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: %s", ErrNotInstalled, slug)
	}
	action := "user.app.disable"
	if enabled {
		action = "user.app.enable"
	}
	audit.Record(ctx, audit.NoWorkspace, userID, action, app.ID, auditDetails(app.Slug, reason, nil))
	ai.syncPackages(ctx)
	return nil
}

// UninstallForUser removes an app from this user's own store.
//
// A default app (DefaultUserApps) keeps its row, switched off:
// deleting it would let ensureUserDefaults put it straight back on the next
// read, and "uninstall" would last one page load.
func (ai *AppInstaller) UninstallForUser(ctx context.Context, userID, slug, reason string) error {
	app, err := ai.userApp(slug)
	if err != nil {
		return err
	}
	if IsCore(app.ID) {
		return fmt.Errorf("%w: %s", ErrCoreApp, slug)
	}
	query := `DELETE FROM workspace.user_app_installations WHERE user_id = $1 AND app_id = $2`
	if isUserDefault(app.ID) {
		query = `UPDATE workspace.user_app_installations SET enabled = FALSE, updated_at = NOW()
		          WHERE user_id = $1 AND app_id = $2`
	}
	tag, err := ai.db.Exec(ctx, query, userID, app.ID)
	if err != nil {
		return fmt.Errorf("uninstall a person's installation of %s: %w", app.ID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: %s", ErrNotInstalled, slug)
	}
	audit.Record(ctx, audit.NoWorkspace, userID, "user.app.uninstall", app.ID, auditDetails(app.Slug, reason, nil))
	ai.syncPackages(ctx)
	return nil
}

// GetEnabledAppIDsForUser is what Task 4's menu builds a personal
// caller's app-derived groups from.
func (ai *AppInstaller) GetEnabledAppIDsForUser(ctx context.Context, userID string) ([]string, error) {
	if err := ai.ensureUserDefaults(ctx, userID); err != nil {
		return nil, err
	}
	rows, err := ai.db.Query(ctx,
		`SELECT app_id FROM workspace.user_app_installations
		  WHERE user_id = $1 AND enabled = TRUE AND `+userAudienceSQL("user_id", "app_id"), userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// auditDetails folds the app's slug and, when given, the caller's reason into
// an audit event's details — the one place every person.app.* write shapes
// its payload, so the history screen can rely on both keys being spelled the
// same way from every write site.
func auditDetails(slug, reason string, extra map[string]any) map[string]any {
	details := map[string]any{"app_slug": slug}
	if reason != "" {
		details["reason"] = reason
	}
	for k, v := range extra {
		details[k] = v
	}
	return details
}
