/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 *
 * The app gate, continued into applications that run somewhere else.
 */

package apps

import (
	"context"
	"errors"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache/memo"
	"github.com/jackc/pgx/v5"
)

// AppInstalled reports whether a workspace has an app installed and enabled.
//
// It is asked on the way into every request a module app serves, and again at
// the authorization endpoint for every external one, so it is cached: the row
// changes when an administrator presses a button, a few times in the life of a
// deployment. The negative answer is cached too — a client polling an app the
// workspace does not have should not cost a query each time — but only a definite
// one is. A database that is down would otherwise pin "not installed" onto the
// workspace for the length of the entry, and the app would stay missing after it
// came back.
func (h *Handlers) AppInstalled(ctx context.Context, workspaceID, appID string) (bool, error) {
	cacheKey := memo.Key(workspaceID, appID)
	if enabled, cached := h.appGate.Get(cacheKey); cached {
		return enabled, nil
	}

	var enabled bool
	err := h.db.QueryRow(ctx,
		`SELECT i.enabled AND `+allowedSQL("i.workspace_id", "i.app_id")+`
		   FROM workspace.app_installations i WHERE i.workspace_id = $1 AND i.app_id = $2`,
		workspaceID, appID).Scan(&enabled)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		h.appGate.Put(cacheKey, false)
		return false, nil
	case err != nil:
		return false, err
	}
	h.appGate.Put(cacheKey, enabled)
	return enabled, nil
}

// UserAppInstalled reports whether a person has an app installed and enabled
// for themselves.
//
// The query runs bound to that person rather than to whatever the context
// carried: workspace.person_app_installations is readable only by the person
// it belongs to (00111, FORCE since 00128), and the authorization endpoint that
// asks this has no session middleware in front of it to have bound anybody.
// Uncached, because it is asked once per sign-in to a third-party app.
func (h *Handlers) UserAppInstalled(ctx context.Context, userID, appID string) (bool, error) {
	if userID == "" {
		return false, nil
	}
	ctx = nexus.WithUserScope(nexus.WithUser(nexus.WithoutWorkspace(ctx), nexus.UserClaims{UserID: userID}))
	var enabled bool
	err := h.db.QueryRow(ctx,
		`SELECT enabled AND `+userAudienceSQL("user_id", "app_id")+`
		   FROM workspace.user_app_installations WHERE user_id = $1 AND app_id = $2`,
		userID, appID).Scan(&enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return enabled, err
}

// InstalledAppSet answers "which apps does this workspace have" in one query.
//
// The per-app gate above is the cached one, asked once per request for one
// known app. The reports module needs the whole set, and asking the cache
// twelve times would be twelve round trips on a cold cache to build a list.
// Uncached deliberately: it is one query per report listing, and a stale answer
// here would show a report for an app that had just been uninstalled.
func (h *Handlers) InstalledAppSet(ctx context.Context, workspaceID string) (map[string]bool, error) {
	rows, err := h.db.Query(ctx,
		`SELECT i.app_id FROM workspace.app_installations i
		  WHERE i.workspace_id = $1 AND i.enabled AND `+allowedSQL("i.workspace_id", "i.app_id"), workspaceID)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	installed := make(map[string]bool, len(ids))
	for _, id := range ids {
		installed[id] = true
	}
	return installed, nil
}

// externalAppGate answers the SSO provider's question: may this workspace's user
// sign in to this client?
//
// A module app is kept from an uninstalled workspace by GateMiddleware, which
// stands in front of the routes the module serves. An external app serves no
// routes here — the only thing this platform does for it is say who somebody is
// — so the authorization endpoint is where the same rule has to be applied, and
// this is what applies it.
//
// It takes its two dependencies as functions rather than reaching into the
// server, so the decision can be tested without a database behind it.
type externalAppGate struct {
	catalog   func() []catalog.CatalogApp
	installed func(ctx context.Context, workspaceID, appID string) (bool, error)
	// personal answers the same question for an app a person installed for
	// themselves from /me/apps. Nil means only workspaces install.
	personal func(ctx context.Context, userID, appID string) (bool, error)
}

func (h *Handlers) NewExternalAppGate() externalAppGate {
	return externalAppGate{catalog: h.installer.GetCatalog, installed: h.AppInstalled, personal: h.UserAppInstalled}
}

// AllowClient reports whether the client is reachable for the workspace.
//
// A client that belongs to no external app is allowed: first-party clients, the
// developer portal's own, anything a workspace registered for itself. The mapping
// is rebuilt from the catalogue on each call rather than kept, because a
// registry sync can replace the catalogue at any moment and this list is a
// handful of entries long.
//
// Either installation is enough: the workspace's, or — for an app that
// offers itself to people (surface "user") — the user's own. Before the
// second was asked, an app a person installed from /me/apps showed in their
// menu and then refused them at sign-in.
func (g externalAppGate) AllowClient(ctx context.Context, workspaceID, userID, clientID string) (bool, error) {
	var app *catalog.CatalogApp
	for _, candidate := range g.catalog() {
		external := candidate.Manifest.External
		if candidate.Manifest.IsExternal() && external != nil && external.SSOClientID == clientID {
			app = &candidate
			break
		}
	}
	if app == nil {
		return true, nil
	}
	return g.allowApp(ctx, workspaceID, userID, *app)
}

// allowApp is the installation half of AllowClient, for a caller that already
// holds the app — opening an app's tab, which starts from a slug.
func (g externalAppGate) allowApp(ctx context.Context, workspaceID, userID string, app catalog.CatalogApp) (bool, error) {
	if workspaceID != "" {
		allowed, err := g.installed(ctx, workspaceID, app.ID)
		if err != nil || allowed {
			return allowed, err
		}
	}
	if g.personal == nil || !app.Manifest.HasSurface(catalog.SurfaceUser) {
		return false, nil
	}
	return g.personal(ctx, userID, app.ID)
}
