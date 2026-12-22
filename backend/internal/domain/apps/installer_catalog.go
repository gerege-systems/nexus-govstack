package apps

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/jackc/pgx/v5"
)

// SyncCatalog mirrors catalog/apps.json into the `apps` table.
//
// app_installations.app_id has a foreign key to apps(id), and the rows used to
// come from a hand-written INSERT in the demo seeder that only listed three of
// the six shipped apps. Installing any of the others — or any app added to the
// catalog later — failed with a foreign-key violation. The catalog file is the
// single source of truth; the table is now derived from it on every boot.
//
// One entry that cannot be written no longer takes the other eight with it.
// It used to return on the first failure, and a single stale row was enough to
// stop the whole catalogue reaching the database: a `slug` is unique across
// apps, so a catalogue naming an app under an id the platform had since
// renamed collided on the slug, the sync aborted before the rest, and every
// app the store went on offering failed to install on the foreign key it never
// got. The failures are still reported — an aggregate reaches the caller and
// each one is logged with the app it belongs to — but what can be written is.
//
// Off the workspace's binding (nexus.WithoutWorkspace): the catalogue is the
// deployment's, not the workspace's whose administrator pressed "check for
// updates" (HandleSyncCatalog), and since 00209 the workspace role only reads
// registry.apps and registry.app_versions. Boot and the timer were already on
// the platform path; the admin API's call keeps its own binding.
func (ai *AppInstaller) SyncCatalog(ctx context.Context) error {
	ctx = nexus.WithoutWorkspace(ctx)
	var failed []string
	for _, app := range ai.GetCatalog() {
		_, err := ai.db.Exec(ctx,
			`INSERT INTO registry.apps (id, slug, name, description, icon_url, category, visibility)
			 VALUES ($1, $2, $3, $4, $5, $6, $7)
			 ON CONFLICT (id) DO UPDATE SET
			     slug        = EXCLUDED.slug,
			     name        = EXCLUDED.name,
			     description = EXCLUDED.description,
			     icon_url    = EXCLUDED.icon_url,
			     category    = EXCLUDED.category,
			     visibility  = EXCLUDED.visibility`,
			app.ID, app.Slug, app.Name, app.Description, app.IconURL, app.Category, app.Visibility)
		if err != nil {
			slog.Error("could not sync a catalogue app", "error", err, "app_id", app.ID, "slug", app.Slug)
			failed = append(failed, app.ID)
			continue
		}

		// The version the catalogue currently carries is kept as history.
		// app_versions has existed since migration 00002 and nothing ever wrote
		// to it, so "which versions has this instance seen, and what did their
		// manifest say" had no answer at all — which is the question every
		// upgrade and every rollback starts from.
		//
		// DO NOTHING rather than an update: a published version is immutable.
		// A manifest that changes under a version number it has already used is
		// a publisher error, and overwriting the row here would hide it.
		manifest, err := json.Marshal(app.Manifest)
		if err != nil {
			slog.Error("could not encode a manifest", "error", err, "app_id", app.ID)
			failed = append(failed, app.ID)
			continue
		}
		platformConstraint := app.Manifest.Platform
		if platformConstraint == "" {
			platformConstraint = ">=0.1.0"
		}
		_, err = ai.db.Exec(ctx,
			`INSERT INTO registry.app_versions (app_id, version, platform_constraint, manifest)
			 VALUES ($1, $2, $3, $4)
			 ON CONFLICT (app_id, version) DO NOTHING`,
			app.ID, app.Version, platformConstraint, manifest)
		if err != nil {
			slog.Error("could not record a catalogue version",
				"error", err, "app_id", app.ID, "version", app.Version)
			failed = append(failed, app.ID)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("could not sync %d catalogue app(s): %s", len(failed), strings.Join(failed, ", "))
	}
	return nil
}

// Installation is what one workspace has of one app.
type Installation struct {
	Version    string
	Enabled    bool
	AutoUpdate bool
	// PinnedVersion is empty unless the workspace has been held at a version on
	// purpose. See migration 00033.
	PinnedVersion string
}

// GetInstallationsForWorkspace returns every installed app for the workspace.
// Presence in the map means "installed".
//
// It used to answer with enabled/not-enabled alone, which was enough for a
// store that could only install and disable. The store now has to say whether
// an installation is behind the catalogue, and that is a question about the
// version it is on.
func (ai *AppInstaller) GetInstallationsForWorkspace(ctx context.Context, workspaceID string) (map[string]Installation, error) {
	rows, err := ai.db.Query(ctx,
		`SELECT app_id, installed_version, enabled, auto_update, COALESCE(pinned_version, '')
		   FROM workspace.app_installations WHERE workspace_id = $1`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	states := make(map[string]Installation)
	for rows.Next() {
		var id string
		var held Installation
		if err := rows.Scan(&id, &held.Version, &held.Enabled, &held.AutoUpdate, &held.PinnedVersion); err != nil {
			return nil, err
		}
		states[id] = held
	}
	return states, rows.Err()
}

// EnsureDefaultApps installs the platform's default apps for every workspace that
// has no record of them.
//
// A workspace created by a path that installs nothing — the seeder, an e-ID sign-in
// that makes a membership on the spot — would otherwise start with an empty
// sidebar.
//
// The NOT EXISTS is doing two jobs, and the second one is the important one: a
// workspace that installed the app and then removed it still has its row, with
// enabled = FALSE, so this sweep passes it over. Without that, "uninstall"
// would last until the next catalogue refresh.
//
// A core app (CoreApps) is swept the same way, but past an administrator's allowed
// list, and one found switched off is switched back on: every workspace has it.
func (ai *AppInstaller) EnsureDefaultApps(ctx context.Context) error {
	// The stored core list first: this is the read that keeps every replica in step with it.
	if err := ai.LoadCoreApps(ctx); err != nil {
		slog.Warn("could not read the stored core apps; keeping the last list", "error", err)
	}
	for _, appID := range append(slices.Clone(DefaultApps), coreIDs()...) {
		app, known := ai.GetAppByID(appID)
		if !known {
			// A catalogue that does not carry a default app is a deployment
			// fault, not something to install around.
			slog.Warn("default app is missing from the catalogue", "app_id", appID)
			continue
		}
		// A default app that is the person's alone has nothing to show in an
		// workspace. The store refuses that install by hand (catalog_handlers.go),
		// and this sweep is not a second door: ensureUserDefaults puts it in
		// every personal home, which is where it belongs.
		if app.Manifest.HasSurface(catalog.SurfaceUser) && !app.Manifest.HasSurface(catalog.SurfaceWorkspace) {
			continue
		}

		allowed := allowedSQL("t.id", "$1")
		if IsCore(appID) {
			allowed = "TRUE"
			if _, err := ai.db.Exec(ctx,
				`UPDATE workspace.app_installations ai SET enabled = TRUE, status = 'installed', updated_at = NOW()
				  FROM registry.workspaces t
				 WHERE ai.workspace_id = t.id AND t.type <> 'personal' AND ai.app_id = $1 AND NOT ai.enabled`, appID); err != nil {
				return err
			}
		}
		rows, err := ai.db.Query(ctx,
			// Not a person's own workspace: its menu is built from the
			// person's store (/me/apps), so a workspace app installed
			// there is a row nothing reads.
			`SELECT t.id::text FROM registry.workspaces t
			  WHERE t.type <> 'personal'
			    AND NOT EXISTS (SELECT 1 FROM workspace.app_installations ai
			                     WHERE ai.workspace_id = t.id AND ai.app_id = $1)
			    AND `+allowed, appID)
		if err != nil {
			return err
		}
		workspaces, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}

		for _, workspaceID := range workspaces {
			if err := ai.installOrUpgrade(ctx, workspaceID, app.Slug, SystemActor); err != nil {
				// One workspace's failure is not the sweep's.
				slog.Error("could not install a default app for a workspace",
					"error", err, "app_id", appID, "workspace_id", workspaceID)
				continue
			}
			slog.Info("installed a default app", "app_id", appID, "workspace_id", workspaceID)
		}
	}
	return nil
}

func (ai *AppInstaller) GetEnabledAppIDsForWorkspace(ctx context.Context, workspaceID string) ([]string, error) {
	rows, err := ai.db.Query(ctx,
		`SELECT i.app_id FROM workspace.app_installations i
		  WHERE i.workspace_id = $1 AND i.enabled = TRUE AND `+allowedSQL("i.workspace_id", "i.app_id"), workspaceID)
	if err != nil {
		return nil, err
	}

	// Both errors are reported rather than skipped. This list is what the menu
	// is built from, so a row that failed to scan — or a stream that broke
	// partway, which leaves rows.Next() returning false exactly as a clean end
	// does — used to reach the caller as a short list with a nil error, and the
	// apps that fell off it read as ones the workspace had never installed.
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
