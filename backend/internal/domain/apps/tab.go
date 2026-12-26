/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * An app's tab: an external app opened inside the shell. See docs/APPS.md.
 */

package apps

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/oauthserver"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/config"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/httpx"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/security"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/settings"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/catalog"
)

// Launcher mints the identity an app's tab opens with. The SSO provider is the
// one implementation; it is an interface so the store need not build one.
type Launcher interface {
	MintLaunchToken(ctx context.Context, claims auth.UserClaims, clientID string,
		scopes []string, approve bool) (string, oauthserver.LaunchGrant, error)
}

// AttachLauncher wires the SSO provider in once both exist. Without one a mini
// app that names an sso_client_id cannot be opened.
func (h *Handlers) AttachLauncher(l Launcher) { h.launcher = l }

// opensInTab reports whether an app opens in the shell's frame.
func opensInTab(app catalog.CatalogApp) bool {
	return app.Manifest.IsExternal() && app.Manifest.External != nil && app.Manifest.External.Embed == "iframe"
}

// refuseEmbed reports whether app may not be framed here: its launch URL is on
// one of the deployment's own sites (own), and enforce is apps.isolation's.
//
// Framed with allow-scripts and allow-same-origin, a page on this deployment's
// own site could lift its sandbox or ride the session. Refused under enforce;
// under warn — the default, until distributions have moved such apps — framed
// as before and reported (ruleSameSite).
func (ai *AppInstaller) refuseEmbed(app catalog.CatalogApp, own []string, enforce bool) bool {
	err := catalog.ValidateEmbedOrigin(app.Manifest, own)
	switch {
	case err == nil:
		return false
	case enforce:
		slog.Warn("an app tab's launch URL is on this deployment's own site; not framed", "app_id", app.ID, "error", err)
		return true
	}
	ai.isolation.violation(ruleSameSite, app.ID)
	return false
}

// HandleOpenTab answers the shell's /apps/{slug} screen: where to point the frame
// and, for an app with an OAuth2 client, the launch token that tells it who
// opened it.
//
// POST because it can record consent ({"approve": true}) and because a token
// should not come back from something a link can trigger. A person who has not
// yet granted the app its scopes gets 403 consent_required with what to show;
// an app that is not installed for them, or is not an app's tab, is a 404 like an
// unknown slug.
func (h *Handlers) HandleOpenTab(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims, err := auth.UserFromContext(ctx)
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	slug := chi.URLParam(r, "slug")
	if !security.IsValidSlug(slug) {
		httpx.Error(w, http.StatusBadRequest, "invalid app slug format")
		return
	}
	var body struct {
		Approve bool `json:"approve"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&body); err != nil {
			httpx.Error(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}

	app, ok := h.installer.GetAppBySlug(slug)
	if !ok || !opensInTab(app) {
		httpx.Error(w, http.StatusNotFound, "app not found")
		return
	}
	allowed, err := h.NewExternalAppGate().allowApp(ctx, claims.WorkspaceID, claims.UserID, app)
	if err != nil {
		slog.Error("could not check an app tab's installation", "error", err, "app_id", app.ID)
		httpx.Error(w, http.StatusInternalServerError, "could not open the app")
		return
	}
	if !allowed {
		httpx.Error(w, http.StatusNotFound, "app not found")
		return
	}
	enforce := isolationEnforced()
	if h.installer.refuseEmbed(app, config.OwnOrigins(), enforce) {
		httpx.Error(w, http.StatusForbidden, "this application cannot be opened")
		return
	}

	external := app.Manifest.External
	launch, _ := url.Parse(external.LaunchURL) // validated with the manifest
	response := map[string]any{
		"app_id":     app.ID,
		"name":       app.Localized(config.LocaleFromRequest(r)).Name,
		"launch_url": external.LaunchURL,
		"block":      app.Manifest.Block,
		"origin":     launch.Scheme + "://" + launch.Host,
		// How the shell holds the launch URL to the same rule
		// (web/src/apps/Tab.tsx): it refuses one on its own site
		// only under enforce.
		"isolation": settings.IsolationWarn,
	}
	if enforce {
		response["isolation"] = settings.IsolationEnforce
	}
	if external.SSOClientID != "" {
		owns, err := h.ownsClient(ctx, app)
		if err != nil {
			slog.Error("could not check an app tab's client", "error", err, "app_id", app.ID)
			httpx.Error(w, http.StatusInternalServerError, "could not open the app")
			return
		}
		if !owns {
			httpx.Error(w, http.StatusForbidden, "this application cannot be opened")
			return
		}
		if h.launcher == nil {
			httpx.Error(w, http.StatusServiceUnavailable, "sign-in for this app is not available")
			return
		}
		token, grant, err := h.launcher.MintLaunchToken(ctx, claims, external.SSOClientID, external.Scopes, body.Approve)
		switch {
		case errors.Is(err, oauthserver.ErrConsentRequired):
			httpx.JSON(w, http.StatusForbidden, map[string]any{
				"error": "consent_required", "client_name": grant.ClientName, "scopes": grant.Scopes,
			})
			return
		case errors.Is(err, oauthserver.ErrLaunchRefused):
			httpx.Error(w, http.StatusForbidden, "this application cannot be opened")
			return
		case err != nil:
			slog.Error("could not mint an app's tab launch token", "error", err, "app_id", app.ID)
			httpx.Error(w, http.StatusInternalServerError, "could not open the app")
			return
		}
		response["token"] = token
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, response)
}
