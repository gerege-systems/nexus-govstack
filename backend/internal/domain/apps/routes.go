/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package apps

import (
	"github.com/go-chi/chi/v5"
)

// Routes are the store screens' routes, inside the authenticated group: the
// sidebar, a person's own App Store and the workspace's.
//
// The gate every module's routes sit behind is not here — it is GateMiddleware,
// applied by the composition root to each module as it is mounted.
func (h *Handlers) Routes(r chi.Router) {

	// Opening an app's tab: where its frame points and who opened it. Any
	// signed-in person; the handler checks the app is installed for them.
	r.Post("/tabs/{slug}", h.HandleOpenTab)

	// A package app's API and screens, forwarded to its container. Any
	// signed-in person; the handler checks the app is installed for them.
	// CONNECT and TRACE are not an app's to answer.
	for _, method := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"} {
		r.MethodFunc(method, "/apps/{slug}/*", h.HandlePackage)
	}

	// A person's own App Store — installed against the caller, not
	// against a workspace. Every signed-in user, in a workspace or
	// none: installing a person-surface app for yourself needs no
	// administrator's say-so. See appinstall/person_*.go.
	r.Group(func(pr chi.Router) {
		pr.Get("/me/apps", h.HandleListUserApps)
		pr.Get("/me/apps/{slug}/history", h.HandleUserAppHistory)
		pr.Post("/me/apps/{slug}/install", h.HandleInstallUserApp)
		pr.Post("/me/apps/{slug}/upgrade", h.HandleUpgradeUserApp)
		pr.Post("/me/apps/{slug}/enable", h.HandleEnableUserApp)
		pr.Post("/me/apps/{slug}/disable", h.HandleDisableUserApp)
		pr.Delete("/me/apps/{slug}", h.HandleUninstallUserApp)
	})

	// Store — reads are open to any workspace member, mutations are
	// tenant-administrator only. Previously every authenticated user
	// could install, enable or disable apps for the whole workspace.
	r.Get("/catalog/apps", h.HandleListStoreApps)
	r.Get("/catalog/apps/{slug}", h.HandleGetStoreApp)
	// The workspace's installed apps. Full paths under /workspace, never a
	// Route("/workspace") here: the active workspace's own routes are mounted
	// by other packages on the same router.
	r.Get("/workspace/apps", h.HandleListInstalledApps)
	// What changed in an app, and what this workspace did about it.
	// A member-level read on purpose: "why did this move" is asked by
	// the people using the app, and the answer names nobody outside
	// their own workspace.
	r.Get("/catalog/apps/{slug}/history", h.HandleAppHistory)

	r.Group(func(ar chi.Router) {
		ar.Use(h.authn.RequireAdmin)
		ar.Post("/workspace/apps/{slug}/install", h.HandleInstallApp)
		ar.Post("/workspace/apps/{slug}/upgrade", h.HandleUpgradeApp)
		// Whether an app follows the catalogue on its own. Reading it
		// is part of the workspace apps list; deciding it is
		// administrative, like every other store mutation.
		ar.Post("/workspace/apps/{slug}/auto-update", h.HandleSetAutoUpdate)
		// Asking the registry for a new catalogue on demand. Admin-only
		// like the rest: it reaches out of this deployment and changes
		// what every workspace on it is offered.
		ar.Post("/catalog/sync", h.HandleSyncCatalog)
		// Where the catalogue comes from and how the last refresh
		// went. A read, but an administrative one: it names the
		// registry and reports its failures.
		ar.Get("/catalog/status", h.HandleCatalogStatus)
		// The whole store in one view: which versions the binary, the
		// catalogue and this workspace each hold, and where they disagree.
		// It is what makes a stale catalogue visible — from every other
		// screen a week-old one looks exactly like a current one.
		ar.Get("/catalog/overview", h.HandleStoreOverview)
		ar.Post("/workspace/apps/{slug}/enable", h.HandleEnableApp)
		ar.Post("/workspace/apps/{slug}/disable", h.HandleDisableApp)
	})
}

// PublicRoutes are mounted outside the session: what a package app serves to
// anybody (HandlePackagePublic). Reads only.
func (h *Handlers) PublicRoutes(r chi.Router) {
	r.Get("/apps/{slug}/public/*", h.HandlePackagePublic)
	r.Head("/apps/{slug}/public/*", h.HandlePackagePublic)
}
