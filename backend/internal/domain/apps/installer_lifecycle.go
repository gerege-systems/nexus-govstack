package apps

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/jackc/pgx/v5"
)

// UpgradeApp moves one workspace's installation to the version the catalogue now
// carries, and reports which version it came from.
//
// The work is InstallApp's: dependencies are resolved again (a new version may
// have gained one), every version in the resolved order moves, and each app
// whose version actually changed records an 'upgraded' event. What is added
// here is the two refusals — an app this workspace never installed, and an
// installation that is already on the catalogue version — because "upgrade"
// has to be able to say no rather than quietly reinstall.
func (ai *AppInstaller) UpgradeApp(ctx context.Context, workspaceID, appSlug, userID string) (from string, to string, err error) {
	targetApp, ok := ai.GetAppBySlug(appSlug)
	if !ok {
		return "", "", fmt.Errorf("%w: %s", ErrAppNotFound, appSlug)
	}

	var installed string
	err = ai.db.QueryRow(ctx,
		`SELECT installed_version
		   FROM workspace.app_installations WHERE workspace_id = $1 AND app_id = $2`,
		workspaceID, targetApp.ID).Scan(&installed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", fmt.Errorf("%w: %s", ErrNotInstalled, appSlug)
	}
	if err != nil {
		return "", "", fmt.Errorf("read installation of %s: %w", targetApp.ID, err)
	}

	if !catalog.IsNewerVersion(targetApp.Version, installed) {
		return installed, targetApp.Version, ErrAlreadyCurrent
	}

	// A pinned installation that is upgraded on purpose stays pinned — to the
	// version the administrator has just approved. Clearing the pin instead
	// would turn one deliberate upgrade into consent for every future one,
	// which is the opposite of what pinning was asked for. The pin moves in the
	// upgrade's own transaction, with the version.
	//
	// An upgrade, not an install: an app switched off stays off, and only the
	// permissions the new version adds are granted (installRun.upgrade).
	if err := ai.installOrUpgradeWith(ctx, workspaceID, appSlug, userID, installRun{movePin: true, upgrade: true}); err != nil {
		return installed, targetApp.Version, err
	}

	audit.Record(ctx, workspaceID, userID, "app.upgrade", targetApp.ID, map[string]any{
		"app_slug": targetApp.Slug,
		"from":     installed,
		"to":       targetApp.Version,
	})

	return installed, targetApp.Version, nil
}

// SetEnabled switches an installed app on or off for a workspace, keeping its
// row: a disabled app is a gate, not a deletion.
func (ai *AppInstaller) SetEnabled(ctx context.Context, workspaceID, appSlug, userID string, enabled bool) error {
	targetApp, ok := ai.GetAppBySlug(appSlug)
	if !ok {
		return fmt.Errorf("%w: %s", ErrAppNotFound, appSlug)
	}

	status, action := "disabled", "app.disable"
	if !enabled && IsCore(targetApp.ID) {
		return fmt.Errorf("%w: %s", ErrCoreApp, targetApp.Slug)
	}
	if !enabled {
		if err := ai.refuseWhileNeeded(ctx, workspaceID, targetApp); err != nil {
			return err
		}
	}
	if enabled {
		status, action = "installed", "app.enable"
		// Switching off is always allowed; switching on an app an administrator has
		// not allowed would be a way round the list.
		if err := ai.requireAllowed(ctx, workspaceID, targetApp.ID); err != nil {
			return err
		}
		if err := ai.requireLocal(ctx, targetApp.ID, ErrAppNotFound); err != nil {
			return err
		}
	}
	res, err := ai.db.Exec(ctx,
		`UPDATE workspace.app_installations SET enabled = $4, status = $5, updated_at = $1
		 WHERE workspace_id = $2 AND app_id = $3`,
		time.Now(), workspaceID, targetApp.ID, enabled, status)
	if err != nil {
		return fmt.Errorf("update the installation of %s: %w", targetApp.Slug, err)
	}
	if res.RowsAffected() == 0 {
		return fmt.Errorf("%w: %s", ErrNotInstalled, targetApp.Slug)
	}

	audit.Record(ctx, workspaceID, userID, action, targetApp.ID, map[string]any{
		"app_slug": targetApp.Slug,
	})

	ai.syncPackages(ctx)
	return nil
}
