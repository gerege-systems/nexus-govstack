/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthclients

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// Handlers is where a workspace registers the systems that sign people in
// through this platform: the management surface for the OAuth2 clients the
// platform's authorization server then authenticates. The developer site
// (/dev) is its screen.
//
// It is the platform's own, not an App Store app. It was one
// (io.gerege.nexus.sso_clients, appstore-gerege-nexus) from 2026-08-25, and a
// deployment that had not installed it showed a developer site whose every
// screen answered 404. The developer site is the platform's, so the surface it
// stands on is too: mounted in the authenticated group, with nothing to
// install.
type Handlers struct {
	sso nexus.SSOClientRegistry
	svc *Service
}

// New builds the handlers over the platform's authorization server. A nil
// registry is answered with 503 per request (available), never a panic.
func New(sso nexus.SSOClientRegistry) *Handlers {
	return &Handlers{sso: sso, svc: NewService(vocabulary{sso}, identifiers{sso})}
}

// vocabulary is Vocabulary over the authorization server: what it implements,
// what it renders, and what its operator allows.
type vocabulary struct{ sso nexus.SSOClientRegistry }

func (v vocabulary) SupportedGrantTypes() []string { return v.sso.SupportedGrantTypes() }

func (v vocabulary) IsSupportedScope(scope string) bool { return v.sso.IsSupportedScope(scope) }

func (v vocabulary) AllowedRedirect(raw string) error { return v.sso.AllowedRedirect(raw) }

// identifiers is the platform's randomness, the only source this deployment
// has and the only one an audit has looked at.
type identifiers struct{ sso nexus.SSOClientRegistry }

func (i identifiers) New(length int) string { return i.sso.NewIdentifier(length) }

// The two permissions, as the app declared them: reading the registrations,
// and changing them. A workspace administrator holds both.
const (
	PermRead   = "sso_clients.read"
	PermManage = "sso_clients.manage"
)

// Routes mounts /oauth-clients inside the authenticated API group. require is
// the workspace's permission gate (auth.Handlers.RequirePermission): a read
// asks for PermRead, anything that changes a registration for PermManage.
//
// The registrations are the collection itself (/oauth-clients/{clientID}); the
// authorization server's vocabulary sits beside them as fixed words. A static
// segment wins over {clientID} in chi, which costs nothing: client IDs are
// "app_<name>_<random>" (Service.Credentials), never one of those four words.
func (m *Handlers) Routes(r chi.Router, require func(code string) func(http.Handler) http.Handler) {
	read, manage := require(PermRead), require(PermManage)
	r.Route("/oauth-clients", func(dr chi.Router) {
		dr.With(read).Get("/scopes", m.handleListScopes)
		dr.With(read).Get("/endpoints", m.handleEndpoints)
		dr.With(read).Get("/audit", m.handleAudit)
		dr.With(read).Get("/signing-keys", m.handleSigningKeys)

		dr.With(read).Get("/", m.handleListApps)
		dr.With(manage).Post("/", m.handleCreateApp)
		dr.With(read).Get("/{clientID}", m.handleGetApp)
		dr.With(manage).Put("/{clientID}", m.handleUpdateApp)
		dr.With(manage).Delete("/{clientID}", m.handleDeleteApp)
		dr.With(manage).Post("/{clientID}/rotate-secret", m.handleRotateSecret)
		dr.With(manage).Delete("/{clientID}/tokens", m.handleRevokeTokens)
		dr.With(manage).Delete("/{clientID}/consents/{userID}", m.handleWithdrawConsent)
	})
}

// available answers 503 once, in one place, when this deployment has no
// authorization server for the app to administer.
//
// Every handler asks, because the alternative is a nil dereference on the first
// request to whichever screen somebody opened. New already logged why.
func (m *Handlers) available(w http.ResponseWriter) bool {
	if m.sso == nil {
		nexus.Error(w, http.StatusServiceUnavailable,
			"this deployment has no authorization server to register clients with")
		return false
	}
	return true
}

// handleListApps returns the clients belonging to the caller's workspace.
func (m *Handlers) handleListApps(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := nexus.RequireWorkspace(w, r)
	if !ok || !m.available(w) {
		return
	}

	clients, err := m.sso.ListClients(r.Context(), workspaceID)
	if err != nil {
		slog.Error("failed to list oauth2 clients", "error", err, "workspace_id", workspaceID)
		nexus.Error(w, http.StatusInternalServerError, "could not load applications")
		return
	}
	nexus.JSON(w, http.StatusOK, clients)
}

func (m *Handlers) handleGetApp(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := nexus.RequireWorkspace(w, r)
	if !ok || !m.available(w) {
		return
	}

	client, err := m.sso.GetClient(r.Context(), workspaceID, chi.URLParam(r, "clientID"))
	if errors.Is(err, nexus.ErrSSOClientNotFound) {
		nexus.Error(w, http.StatusNotFound, "application not found")
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "could not load the application", "error", err)
		nexus.Error(w, http.StatusInternalServerError, "could not load the application")
		return
	}
	nexus.JSON(w, http.StatusOK, client)
}

// appRequest is the create/update payload, which is the domain's registration:
// one struct rather than two, so the request shape and the thing the rules
// check cannot drift apart.
type appRequest = Registration

func (m *Handlers) handleCreateApp(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := nexus.RequireWorkspace(w, r)
	if !ok || !m.available(w) {
		return
	}
	claims, _ := nexus.UserFromContext(r.Context())

	var req appRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		nexus.Error(w, http.StatusBadRequest, "invalid payload")
		return
	}

	normalised, verr := m.svc.Normalise(req)
	if verr != nil {
		nexus.Error(w, http.StatusBadRequest, verr.Error())
		return
	}

	clientID, secret := m.svc.Credentials(normalised)
	created, err := m.sso.CreateClient(r.Context(), workspaceID, nexus.SSOClient{
		ClientID:               clientID,
		ClientName:             normalised.ClientName,
		ClientURI:              normalised.ClientURI,
		LogoURI:                normalised.LogoURI,
		ClientType:             normalised.ClientType,
		RedirectURIs:           normalised.RedirectURIs,
		PostLogoutRedirectURIs: normalised.PostLogoutRedirectURIs,
		GrantTypes:             normalised.GrantTypes,
		Scopes:                 normalised.Scopes,
	}, secret, claims.UserID)
	if err != nil {
		slog.Error("failed to create an oauth2 client", "error", err, "workspace_id", workspaceID)
		nexus.Error(w, http.StatusInternalServerError, "could not register the application")
		return
	}

	// created carries the plaintext secret; this is the only response that
	// ever can, because the platform stores a digest.
	nexus.JSON(w, http.StatusCreated, created)
}

func (m *Handlers) handleUpdateApp(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := nexus.RequireWorkspace(w, r)
	if !ok || !m.available(w) {
		return
	}

	existing, err := m.sso.GetClient(r.Context(), workspaceID, chi.URLParam(r, "clientID"))
	if errors.Is(err, nexus.ErrSSOClientNotFound) {
		nexus.Error(w, http.StatusNotFound, "application not found")
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "could not load the application", "error", err)
		nexus.Error(w, http.StatusInternalServerError, "could not load the application")
		return
	}

	var req appRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		nexus.Error(w, http.StatusBadRequest, "invalid payload")
		return
	}
	// The client type is fixed at registration.
	req = FixedType(req, existing.ClientType)

	normalised, verr := m.svc.Normalise(req)
	if verr != nil {
		nexus.Error(w, http.StatusBadRequest, verr.Error())
		return
	}

	existing.ClientName = normalised.ClientName
	existing.ClientURI = normalised.ClientURI
	existing.LogoURI = normalised.LogoURI
	existing.RedirectURIs = normalised.RedirectURIs
	existing.PostLogoutRedirectURIs = normalised.PostLogoutRedirectURIs
	existing.GrantTypes = normalised.GrantTypes
	existing.Scopes = normalised.Scopes
	existing.Disabled = req.Disabled

	updated, err := m.sso.UpdateClient(r.Context(), workspaceID, existing)
	if err != nil {
		slog.Error("failed to update an oauth2 client", "error", err)
		nexus.Error(w, http.StatusInternalServerError, "could not update the application")
		return
	}
	nexus.JSON(w, http.StatusOK, updated)
}

func (m *Handlers) handleDeleteApp(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := nexus.RequireWorkspace(w, r)
	if !ok || !m.available(w) {
		return
	}

	err := m.sso.DeleteClient(r.Context(), workspaceID, chi.URLParam(r, "clientID"))
	if errors.Is(err, nexus.ErrSSOClientNotFound) {
		nexus.Error(w, http.StatusNotFound, "application not found")
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "could not delete the application", "error", err)
		nexus.Error(w, http.StatusInternalServerError, "could not delete the application")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleRotateSecret issues a fresh secret and invalidates the old one. There
// was no way to do this before: a leaked secret meant deleting the integration
// and re-registering it under a new client_id.
func (m *Handlers) handleRotateSecret(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := nexus.RequireWorkspace(w, r)
	if !ok || !m.available(w) {
		return
	}

	clientID := chi.URLParam(r, "clientID")
	client, err := m.sso.GetClient(r.Context(), workspaceID, clientID)
	if errors.Is(err, nexus.ErrSSOClientNotFound) {
		nexus.Error(w, http.StatusNotFound, "application not found")
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "could not load the application", "error", err)
		nexus.Error(w, http.StatusInternalServerError, "could not load the application")
		return
	}
	secret, verr := m.svc.RotateSecret(client.ClientType)
	if verr != nil {
		nexus.Error(w, http.StatusBadRequest, verr.Error())
		return
	}

	if err := m.sso.RotateClientSecret(r.Context(), workspaceID, clientID, secret); err != nil {
		slog.Error("failed to rotate a client secret", "error", err)
		nexus.Error(w, http.StatusInternalServerError, "could not rotate the secret")
		return
	}

	client.Secret = secret
	nexus.JSON(w, http.StatusOK, client)
}

// handleAudit reports what this workspace's clients are actually doing: live
// tokens, standing consents, and when each credential was last exchanged.
//
// A credential nobody has used in months is the one worth deleting, and a
// consent nobody remembers granting is the one worth withdrawing; neither was
// visible anywhere before.
func (m *Handlers) handleAudit(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := nexus.RequireWorkspace(w, r)
	if !ok || !m.available(w) {
		return
	}

	activity, err := m.sso.ClientActivity(r.Context(), workspaceID)
	if err != nil {
		slog.Error("failed to load oauth2 client activity", "error", err, "workspace_id", workspaceID)
		nexus.Error(w, http.StatusInternalServerError, "could not load activity")
		return
	}
	consents, err := m.sso.Consents(r.Context(), workspaceID, 200)
	if err != nil {
		slog.Error("failed to load oauth2 consents", "error", err, "workspace_id", workspaceID)
		nexus.Error(w, http.StatusInternalServerError, "could not load consents")
		return
	}

	nexus.JSON(w, http.StatusOK, map[string]any{"clients": activity, "consents": consents})
}

// handleRevokeTokens invalidates every live token a client holds without
// deleting the registration, so a suspected leak can be contained while the
// integration keeps its client_id.
func (m *Handlers) handleRevokeTokens(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := nexus.RequireWorkspace(w, r)
	if !ok || !m.available(w) {
		return
	}

	clientID := chi.URLParam(r, "clientID")
	if _, err := m.sso.GetClient(r.Context(), workspaceID, clientID); err != nil {
		nexus.Error(w, http.StatusNotFound, "application not found")
		return
	}

	revoked, err := m.sso.RevokeClientTokens(r.Context(), workspaceID, clientID)
	if err != nil {
		slog.Error("failed to revoke client tokens", "error", err, "client_id", clientID)
		nexus.Error(w, http.StatusInternalServerError, "could not revoke tokens")
		return
	}
	nexus.JSON(w, http.StatusOK, map[string]any{"revoked": revoked})
}

// handleWithdrawConsent removes one user's standing grant to a client.
func (m *Handlers) handleWithdrawConsent(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := nexus.RequireWorkspace(w, r)
	if !ok || !m.available(w) {
		return
	}

	err := m.sso.WithdrawConsent(r.Context(), workspaceID,
		chi.URLParam(r, "clientID"), chi.URLParam(r, "userID"))
	if errors.Is(err, nexus.ErrSSOClientNotFound) {
		nexus.Error(w, http.StatusNotFound, "consent not found")
		return
	}
	if err != nil {
		slog.Error("failed to withdraw consent", "error", err)
		nexus.Error(w, http.StatusInternalServerError, "could not withdraw the consent")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleSigningKeys lists the keys the JWKS publishes, so an integrator can see
// which kid their library should be pinning and when it appeared. Only public
// metadata: the contract carries no private material.
func (m *Handlers) handleSigningKeys(w http.ResponseWriter, r *http.Request) {
	if _, ok := nexus.RequireWorkspace(w, r); !ok || !m.available(w) {
		return
	}

	keys, err := m.sso.SigningKeys(r.Context())
	if err != nil {
		slog.Error("failed to load signing keys", "error", err)
		nexus.Error(w, http.StatusInternalServerError, "could not load signing keys")
		return
	}
	nexus.JSON(w, http.StatusOK, map[string]any{
		"keys":     keys,
		"jwks_uri": m.sso.Issuer() + "/.well-known/jwks.json",
	})
}

// handleListScopes gives the screen's scope picker the same vocabulary the
// consent page renders, so the two cannot drift.
func (m *Handlers) handleListScopes(w http.ResponseWriter, _ *http.Request) {
	if !m.available(w) {
		return
	}
	nexus.JSON(w, http.StatusOK, map[string]any{
		"scopes":      m.sso.SupportedScopes(),
		"grant_types": m.sso.SupportedGrantTypes(),
	})
}

// handleEndpoints hands the screen the exact URLs an integrator has to paste
// into their client library, rather than making them assemble the origin.
func (m *Handlers) handleEndpoints(w http.ResponseWriter, _ *http.Request) {
	if !m.available(w) {
		return
	}
	issuer := m.sso.Issuer()
	nexus.JSON(w, http.StatusOK, map[string]string{
		"issuer":                 issuer,
		"discovery":              issuer + "/.well-known/openid-configuration",
		"jwks_uri":               issuer + "/.well-known/jwks.json",
		"authorization_endpoint": issuer + "/oauth2/auth",
		"token_endpoint":         issuer + "/oauth2/token",
		"userinfo_endpoint":      issuer + "/oauth2/userinfo",
		"introspection_endpoint": issuer + "/oauth2/introspect",
		"revocation_endpoint":    issuer + "/oauth2/revoke",
	})
}
