/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package apps

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
	"github.com/go-chi/chi/v5"
)

// runnableHere reports whether this binary could actually run the app.
//
// The catalogue is not this repository's list. It arrives signed from a store
// that serves every deployment in the field, so it advertises apps built from
// other repositories — and after a distribution split it goes on advertising
// the app that left for as long as the store's document says so, which is a
// decision somebody makes deliberately rather than a side effect of a merge.
//
// Offering one of those is offering a button that cannot work: the installer
// checks for a compiled module and refuses, correctly, with an error about
// binary registries that means nothing to the administrator who pressed
// Install. Not listing it is the honest answer — this deployment does not have
// that app, and the fix is to run a distribution that does.
//
// External apps are the deliberate exception. They have no Go module by
// definition, because they are somebody else's running service reached over
// OIDC; requiring one would hide the whole category.
func runnableHere(app catalog.CatalogApp) bool {
	if app.Manifest.IsExternal() {
		return true
	}
	// A package needs a package-runner beside this deployment to run it.
	if app.Manifest.IsPackage() {
		return PackagesEnabled()
	}
	_, compiled := lookupModule(app.ID)
	return compiled
}

// orgStoreApps narrows a catalogue to what the workspace's store may offer:
// apps that declare the workspace surface, or declare nothing and so default
// to it. A person-only app is not this store's to show — it has no screens
// here.
func orgStoreApps(available []catalog.CatalogApp) []catalog.CatalogApp {
	out := make([]catalog.CatalogApp, 0, len(available))
	for _, app := range available {
		if app.Manifest.HasSurface(catalog.SurfaceWorkspace) {
			out = append(out, app)
		}
	}
	return out
}

func (h *Handlers) HandleListStoreApps(w http.ResponseWriter, r *http.Request) {
	workspaceID, _ := nexus.WorkspaceID(r.Context())
	available := orgStoreApps(h.installer.GetCatalog())

	// "installed" and "enabled" are distinct states: an app can be installed
	// and then disabled. Deriving both from the enabled-only query reported
	// disabled apps as never installed, so the UI offered "Install" again.
	installedStates, err := h.installer.GetInstallationsForWorkspace(r.Context(), workspaceID)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to load installed apps")
		return
	}
	// An app an administrator has not allowed this workspace is not one this
	// store has (allowed.go).
	allowed, err := h.installer.AllowedApps(r.Context(), workspaceID)
	if err != nil {
		slog.Error("could not read the apps allowed to a workspace", "error", err, "workspace_id", workspaceID)
		httpx.Error(w, http.StatusInternalServerError, "failed to load the store")
		return
	}
	// Only what the operator put in this deployment's store (local.go). An
	// installed app that left it is still on the installed-apps screen
	// (HandleListInstalledApps), where it is switched off, updated or removed.
	local, err := h.installer.LocalApps(r.Context())
	if err != nil {
		slog.Error("could not read the local App Store", "error", err)
		httpx.Error(w, http.StatusInternalServerError, "failed to load the store")
		return
	}

	type StoreAppResponse struct {
		catalog.CatalogApp
		Installed bool `json:"installed"`
		Enabled   bool `json:"enabled"`
		// What this workspace is running, and what the catalogue carries. They
		// were the same number for the life of the platform because an
		// installation's version never moved; now that it does, the store is
		// where the difference has to show.
		InstalledVersion string `json:"installed_version,omitempty"`
		LatestVersion    string `json:"latest_version"`
		UpdateAvailable  bool   `json:"update_available"`
		// For ?scope=global: whether the app is in this deployment's store,
		// and whether this binary could run it. Install takes both.
		Local    bool `json:"local"`
		Runnable bool `json:"runnable"`
		// Core: one of the platform's core apps (CoreApps), every workspace's and not its to switch off.
		Core bool `json:"core,omitempty"`
	}

	// ?scope=global is the whole catalogue a workspace may see, beside
	// the local store: what the operator has not added yet shows as such.
	global := r.URL.Query().Get("scope") == "global"
	locale := config.LocaleFromRequest(r)
	res := make([]StoreAppResponse, 0, len(available))
	for _, app := range available {
		runnable, inLocal := runnableHere(app), localIn(local, app.ID)
		if !allowed.has(app.ID) || (!global && (!runnable || !inLocal)) {
			continue
		}
		held, installed := installedStates[app.ID]
		res = append(res, StoreAppResponse{
			CatalogApp:       app.Localized(locale),
			Installed:        installed,
			Enabled:          held.Enabled,
			InstalledVersion: held.Version,
			LatestVersion:    app.Version,
			UpdateAvailable:  installed && catalog.IsNewerVersion(app.Version, held.Version),
			Local:            inLocal,
			Runnable:         runnable,
			Core:             IsCore(app.ID),
		})
	}

	httpx.JSON(w, http.StatusOK, res)
}

func (h *Handlers) HandleGetStoreApp(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	if !security.IsValidSlug(slug) {
		httpx.Error(w, http.StatusBadRequest, "invalid app slug format")
		return
	}

	// Same rule as the list, for the same reason: an app this binary cannot run
	// is not an app this deployment has. Answering 404 rather than a detail
	// page keeps a direct link from offering an Install button that the
	// installer will refuse.
	app, ok := h.installer.GetAppBySlug(slug)
	if !ok || !runnableHere(app) || !app.Manifest.HasSurface(catalog.SurfaceWorkspace) {
		httpx.Error(w, http.StatusNotFound, "app not found")
		return
	}
	workspaceID, _ := nexus.WorkspaceID(r.Context())
	allowed, err := h.installer.AllowedApps(r.Context(), workspaceID)
	if err != nil {
		slog.Error("could not read the apps allowed to a workspace", "error", err, "workspace_id", workspaceID)
		httpx.Error(w, http.StatusInternalServerError, "failed to load the app")
		return
	}
	if !allowed.has(app.ID) {
		httpx.Error(w, http.StatusNotFound, "app not found")
		return
	}
	if err := h.installer.requireLocal(r.Context(), app.ID, ErrAppNotFound); err != nil {
		if !errors.Is(err, ErrAppNotFound) {
			slog.Error("could not read the local App Store", "error", err)
			httpx.Error(w, http.StatusInternalServerError, "failed to load the app")
			return
		}
		httpx.Error(w, http.StatusNotFound, "app not found")
		return
	}
	httpx.JSON(w, http.StatusOK, app.Localized(config.LocaleFromRequest(r)))
}

// presentableInstallation reports whether an installation row names an app this
// deployment can actually run.
//
// It exists because the installed-apps screen was the one place the split was
// still visible as a lie. The store stopped offering apps this binary cannot run
// (see runnableHere); the list of what a workspace *has* went on showing four of
// them — State Services, Products, Inventory, Billing — as installed, active,
// with a button to disable them. They mount no routes and appear in no menu, so
// nothing about them works; the row is all that is left, and a row that says
// "Идэвхтэй" about an app with no code is worse than no row at all.
//
// Two questions, in this order. If the catalogue knows the app, runnableHere is
// the same answer the store gives — one rule, so the two screens cannot
// disagree. If the catalogue has never heard of it, a compiled module is enough:
// a distribution's own module is real and working from the moment the binary
// starts, and may reach the catalogue minutes later or never.
//
// The rows themselves are deliberately left in the database. Migration 00058's
// note explains the reasoning where an app was absorbed; here the apps went to
// distributions that this deployment may yet run, and deleting an installation
// because the screen cannot render it is the wrong way round.
func (h *Handlers) presentableInstallation(appID string) bool {
	if app, ok := h.installer.GetAppByID(appID); ok {
		return runnableHere(app)
	}
	_, compiled := lookupModule(appID)
	return compiled
}

func (h *Handlers) HandleListInstalledApps(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := nexus.RequireWorkspace(w, r)
	if !ok {
		return
	}

	rows, err := h.db.Query(r.Context(),
		`SELECT ai.id, ai.app_id, a.slug, a.name, ai.installed_version, ai.status, ai.enabled,
		        ai.installed_at, ai.auto_update, COALESCE(ai.pinned_version, ''),
		        COALESCE((SELECT e.details ->> 'added' FROM workspace.installation_events e
		                   WHERE e.installation_id = ai.id AND e.event_type = 'held'
		                   ORDER BY e.created_at DESC LIMIT 1), ''),
		        COALESCE((SELECT e.details ->> 'reason' FROM workspace.installation_events e
		                   WHERE e.installation_id = ai.id AND e.event_type = 'held'
		                   ORDER BY e.created_at DESC LIMIT 1), '')
		 FROM workspace.app_installations ai
		 JOIN registry.apps a ON a.id = ai.app_id
		 WHERE ai.workspace_id = $1 AND `+allowedSQL("ai.workspace_id", "ai.app_id"), workspaceID)
	if err != nil {
		httpx.ServerError(w, r, err, "database error")
		return
	}
	defer rows.Close()

	type InstalledApp struct {
		ID               string    `json:"id"`
		AppID            string    `json:"app_id"`
		Slug             string    `json:"slug"`
		Name             string    `json:"name"`
		InstalledVersion string    `json:"installed_version"`
		Status           string    `json:"status"`
		Enabled          bool      `json:"enabled"`
		InstalledAt      time.Time `json:"installed_at"`
		// What this app does about new versions, and what is waiting.
		AutoUpdate      bool   `json:"auto_update"`
		PinnedVersion   string `json:"pinned_version,omitempty"`
		LatestVersion   string `json:"latest_version,omitempty"`
		UpdateAvailable bool   `json:"update_available"`
		// HeldFor lists what a waiting version asks for that the installed one
		// did not, and HeldReason says why it is waiting at all. Either being
		// set means an administrator has a decision to make rather than a
		// button to press — see AutoUpdate.
		HeldFor    []string `json:"held_for,omitempty"`
		HeldReason string   `json:"held_reason,omitempty"`
	}

	locale := config.LocaleFromRequest(r)
	list := make([]InstalledApp, 0)
	for rows.Next() {
		var item InstalledApp
		// Skipping unreadable rows reported a workspace's app as not installed,
		// and the store then offered to install it again over the top.
		var heldFor, heldReason string
		if err := rows.Scan(&item.ID, &item.AppID, &item.Slug, &item.Name, &item.InstalledVersion,
			&item.Status, &item.Enabled, &item.InstalledAt, &item.AutoUpdate,
			&item.PinnedVersion, &heldFor, &heldReason); err != nil {
			httpx.ServerError(w, r, err, "failed to read installed apps")
			return
		}
		// An app that left this binary is not something this workspace has, whatever
		// the row says. See presentableInstallation.
		if !h.presentableInstallation(item.AppID) {
			continue
		}
		// apps.name is the manifest's English name, and this was the one catalogue
		// surface that answered with it: the store and the sidebar both resolve
		// through the caller's locale. So an installed app was called "Digital
		// Documents & Signatures" here and "Баримт ба тоон гарын үсэг" in the menu
		// beside it — the same app under two names, which reads as an app that is
		// installed and yet missing from the menu.
		if catalogApp, ok := h.installer.GetAppBySlug(item.Slug); ok {
			if localized := catalogApp.Localized(locale).Name; localized != "" {
				item.Name = localized
			}
			item.LatestVersion = catalogApp.Version
			item.UpdateAvailable = catalog.IsNewerVersion(catalogApp.Version, item.InstalledVersion)
			// Only report a hold that is still true: once the pin is at the
			// version being offered, or the offer is gone, the recorded reason
			// is history rather than a decision.
			if item.UpdateAvailable && item.PinnedVersion == item.InstalledVersion {
				item.HeldFor = parseHeldFor(heldFor)
				item.HeldReason = heldReason
			}
		}
		list = append(list, item)
	}
	// A partial list says "this app is not installed", and the store would
	// then offer to install it again: the same reason a row may not be
	// skipped above.
	if err := rows.Err(); err != nil {
		httpx.ServerError(w, r, err, "failed to read installed apps")
		return
	}
	if err := rows.Err(); err != nil {
		httpx.ServerError(w, r, err, "failed to read installed apps")
		return
	}

	httpx.JSON(w, http.StatusOK, list)
}
