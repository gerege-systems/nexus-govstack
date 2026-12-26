/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Signing in through another OpenID Connect provider — the deployment-level
 * counterpart to the e-ID and DAN sign-in paths next door.
 *
 * The shape is the same as those: a protocol package (ssoclient) proves who
 * somebody is, and these handlers decide what that means here — which account
 * it is, which workspace it belongs to, and what session it gets. What is
 * different is that this one is not an option on the sign-in screen. When
 * SSO_CLIENT_ISSUER names a provider, it *is* the sign-in screen: the local
 * paths stop answering, because a deployment that federates its identity and
 * also keeps its own password login has not federated anything — it has two
 * front doors and one of them is unmanaged.
 */

package identity

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/audit"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/federation"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/config"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/httpx"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/settings"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/telemetry"
)

// defaultLandingPath is where somebody who signed in without asking for
// anywhere in particular ends up.
//
// The dashboard of the workspace the session opened in — the person's own, or
// the workspace they last worked in (auth.LandingWorkspaceFor) — which the
// frontend's /dashboard resolves, since only the session knows which it is. A
// person heading for a particular screen still gets it: `next` is honoured, and
// this is only the fallback.
const defaultLandingPath = "/dashboard"

// SsoClientEnabled reports whether this deployment signs people in elsewhere.
func (h *Handlers) SsoClientEnabled() bool {
	return h.ssoClient != nil && h.ssoClient.Config().Enabled()
}

// LocalLoginAllowed reports whether this deployment's own sign-in paths answer.
//
// They always do unless a provider has been named, and even then an operator
// can keep them with SSO_CLIENT_LOCAL_LOGIN — the way back in when the provider
// is the thing that is broken.
func (h *Handlers) LocalLoginAllowed() bool {
	return !h.SsoClientEnabled() || h.ssoClient.Config().LocalLogin
}

// RequireLocalLogin wraps the sign-in handlers this deployment may have given
// away. It answers rather than 404s: a native client or a stale browser tab
// posting a password to a federated deployment needs to be told where sign-in
// actually happens, not that the endpoint has vanished.
func (h *Handlers) RequireLocalLogin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.LocalLoginAllowed() {
			next(w, r)
			return
		}
		h.refuseFederated(w)
	}
}

// refuseFederated tells a client that sign-in happens at the provider, and
// where to start it.
func (h *Handlers) refuseFederated(w http.ResponseWriter) {
	httpx.JSON(w, http.StatusForbidden, map[string]any{
		"error":     "this deployment signs in through its SSO provider",
		"code":      "sso_required",
		"start_url": h.SsoStartURL(),
	})
}

// SsoStartURL is the address a client sends somebody to in order to sign in.
func (h *Handlers) SsoStartURL() string {
	// The flow cookie is set where the sign-in starts and read where the
	// provider returns, so both have to be the callback's host — which on a
	// deployment that is its own provider (developer.gerege.mn → gerege.mn)
	// is not the platform's origin.
	if h.SsoClientEnabled() {
		if u, err := url.Parse(h.ssoClient.Config().RedirectURI); err == nil && u.Host != "" {
			return u.Scheme + "://" + u.Host + "/api/v1/auth/sso/start"
		}
	}
	return config.SelfOrigin() + "/api/v1/auth/sso/start"
}

// HandleSSOConfig tells a browser how this deployment signs people in.
//
// It is unauthenticated and says nothing secret: whether sign-in is federated
// is visible from the redirect anyway, and the login screen has to know before
// it renders which of two completely different things it is.
func (h *Handlers) HandleSSOConfig(w http.ResponseWriter, r *http.Request) {
	answer := map[string]any{"enabled": false, "local_login": true}
	if h.SsoClientEnabled() {
		cfg := h.ssoClient.Config()
		answer["enabled"] = true
		answer["provider_name"] = cfg.DisplayName()
		answer["start_url"] = h.SsoStartURL()
		// Whether the screen should still offer the password and e-ID forms
		// underneath the provider's button.
		answer["local_login"] = cfg.LocalLogin
		// The host the provider sends people back to. A screen on any other
		// host leaves the provider's button out: the session it would create
		// belongs to that host, not to the one the person is on.
		if u, err := url.Parse(cfg.RedirectURI); err == nil && u.Hostname() != "" {
			answer["callback_host"] = u.Hostname()
		}
	}

	// Google is reported only when it can actually be used. A deployment that
	// federates has closed its local sign-in paths, and Google is one of them,
	// so the button would be an offer this server would refuse.
	// Whether this platform admits strangers. The sign-in screen reads it to
	// decide whether to offer a way in at all — a "sign up" affordance on a
	// private deployment is an invitation to a refusal.
	answer["access_mode"] = auth.AccessMode()

	// Which of the card's two ways in are on — settings (/admin), see
	// auth.SignInMethods. The server refuses a switched-off one as well.
	eid, username := auth.SignInMethods()
	answer["eid_login"] = eid
	answer["username_login"] = username
	answer["passkey_login"] = auth.SignInMethodEnabled(auth.MethodPasskey)
	// A one-click sign-in as a canned citizen, for local development: offered
	// only where e-ID is the mock rail (which already approves any registration
	// number) and the deployment does not say it is production.
	answer["mock_login"] = h.eidSvc != nil && h.eidSvc.Mode() == "mock" && !config.IsProduction()

	// One click as the seeded demo account, on a developer's own machine only.
	if config.DevLoginEnabled() && h.LocalLoginAllowed() {
		answer["dev_login"] = true
	}

	// Closed until an administrator launches the site: the card has nothing to
	// offer, and auth.IssueSession refuses whatever it would have.
	answer["launched"] = settings.Bool(settings.Launched)

	// What this platform is: its name, and the parts of the web it is made of.
	answer["name"] = config.BrandShortName()
	answer["places"] = config.Places()
	answer["docs_url"] = config.DocsURL()
	answer["look"] = settings.Get(settings.BrandLook)

	answer["google"] = map[string]any{"enabled": false}
	if h.GoogleLoginEnabled() && h.LocalLoginAllowed() {
		answer["google"] = map[string]any{"enabled": true, "start_url": h.GoogleStartURL()}
	}
	// Apple, Facebook, X and GitHub that are switched on and have their
	// keys, in the screen's order: [{key, name, start_url}].
	answer["social"] = h.SocialLogins()
	httpx.JSON(w, http.StatusOK, answer)
}

// HandleSSOStart begins a sign-in at the provider.
//
// It is a browser endpoint: it answers with a redirect, and the destination is
// built from the provider's own discovery document rather than from anything in
// the request.
func (h *Handlers) HandleSSOStart(w http.ResponseWriter, r *http.Request) {
	if !h.SsoClientEnabled() {
		httpx.Error(w, http.StatusNotFound, "this deployment is not a client of an SSO provider")
		return
	}

	var client federation.Provider = h.ssoClient
	if r.URL.Query().Get("again") != "" {
		client = askingAgain{client}
	}
	beginOIDC(w, r, client, federation.FederationFlow,
		federation.Flow{Next: federation.SafeNext(r.URL.Query().Get("next"), defaultLandingPath)},
		"could not start a sign-in at the SSO provider", h.failSSO)
}

// askingAgain is a provider that has to ask the person even when it remembers
// them: for a step that wants a recent sign-in.
type askingAgain struct{ federation.Provider }

func (p askingAgain) BeginAuthorization(ctx context.Context) (*federation.AuthorizationRequest, error) {
	request, err := p.Provider.BeginAuthorization(ctx)
	if err == nil {
		request.AskAgain()
	}
	return request, err
}

// beginOIDC sends the browser to client's authorization endpoint with flow
// (its Next and Link; the protocol fields are filled here) parked in spec.
// fail answers a provider that cannot be reached, after logMessage.
//
// Google and the federation run the same protocol, so this is written once;
// what differs between them is only the cookie and how a failure is shown.
func beginOIDC(w http.ResponseWriter, r *http.Request, client federation.Provider, spec federation.CookieSpec,
	flow federation.Flow, logMessage string, fail func(http.ResponseWriter, *http.Request, string)) {
	request, err := client.BeginAuthorization(r.Context())
	if err != nil {
		slog.Error(logMessage, "error", err)
		fail(w, r, "provider_unreachable")
		return
	}
	flow.State, flow.Nonce, flow.CodeVerifier = request.State, request.Nonce, request.CodeVerifier
	federation.SetFlowCookie(w, spec, flow)
	http.Redirect(w, r, request.URL, http.StatusFound)
}

// finishOIDC is the half of a callback both providers share: the flow cookie
// against the returned state, the provider's own refusal, and the code
// redeemed for a verified identity. ok is false once fail has answered.
// provider and article name it in the log ("the SSO provider", "an SSO").
func finishOIDC(w http.ResponseWriter, r *http.Request, client federation.Provider, spec federation.CookieSpec,
	provider, article string, fail func(http.ResponseWriter, *http.Request, string)) (federation.Flow, *federation.Identity, bool) {
	query := r.URL.Query()

	flow, err := federation.ReadFlow(w, r, spec, query.Get("state"))
	if err != nil {
		slog.Info("refused "+article+" callback", "error", err)
		fail(w, r, "stale_request")
		return flow, nil, false
	}

	// The provider refusing is not our failure to report as one. It has already
	// told the person why on its own screen; what is left is to put them back
	// somewhere they can act.
	if providerError := query.Get("error"); providerError != "" {
		slog.Info(provider+" refused a sign-in",
			"error", providerError, "description", query.Get("error_description"))
		fail(w, r, providerError)
		return flow, nil, false
	}

	code := query.Get("code")
	if code == "" {
		fail(w, r, "no_code")
		return flow, nil, false
	}

	identity, err := client.Exchange(r.Context(), code, flow.CodeVerifier, flow.Nonce)
	if err != nil {
		slog.Error("could not redeem "+article+" authorization code", "error", err)
		fail(w, r, "exchange_failed")
		return flow, nil, false
	}
	return flow, identity, true
}

// HandleSSOCallback is where the provider returns the browser.
//
// Unauthenticated by definition — the person is signing in — and the authority
// here is the pair of the state cookie this deployment set and the code the
// provider issued against it. Neither alone is enough: the cookie without a
// matching state is a stale attempt, and a code without the cookie is somebody
// replaying a callback URL.
func (h *Handlers) HandleSSOCallback(w http.ResponseWriter, r *http.Request) {
	if !h.SsoClientEnabled() {
		httpx.Error(w, http.StatusNotFound, "this deployment is not a client of an SSO provider")
		return
	}
	flow, identity, ok := finishOIDC(w, r, h.ssoClient, federation.FederationFlow, "the SSO provider", "an SSO", h.failSSO)
	if !ok {
		return
	}

	userID, workspaceID, err := h.resolveOrProvisionSSOUser(r.Context(), h.ssoClient.Config(), identity)
	if err != nil {
		var refusal auth.SignInError
		if errors.As(err, &refusal) {
			slog.Info("refused a verified SSO identity", "reason", refusal.Error(), "subject", identity.Subject)
			h.failSSO(w, r, "no_account")
			return
		}
		slog.Error("could not link a verified SSO identity to an account", "error", err)
		h.failSSO(w, r, "provisioning_failed")
		return
	}

	method := "sso"
	if identity.Possession {
		method = auth.MethodSSOWithEID
	}
	token, expiresAt, err := h.authn.IssueSession(r, userID, workspaceID, method)
	if err == nil && identity.SessionID != "" {
		// So that signing out at the provider finds this session.
		err = h.authn.OpenedAtProvider(r.Context(), token, identity.SessionID)
	}
	if err == nil && !identity.AuthenticatedAt.IsZero() {
		// The provider may remember a sign-in of this morning: the session is
		// not a more recent proof than that.
		err = h.authn.SignedInAt(r.Context(), token, identity.AuthenticatedAt)
	}
	if err != nil {
		slog.Error("could not establish a session for an SSO sign-in", "error", err, "user_id", userID)
		h.failSSO(w, r, "session_failed")
		return
	}
	auth.SetSessionCookie(w, token, expiresAt)
	// Kept so that signing out here can sign the person out there. See
	// handleLogout: this is what becomes the id_token_hint.
	federation.SetIDTokenCookie(w, identity.IDToken, expiresAt)

	telemetry.RecordLogin(telemetry.LoginSSO, true)
	audit.Record(r.Context(), workspaceID, userID, "auth.login_success", "user", map[string]any{
		"method":   "sso",
		"issuer":   h.ssoClient.Config().Issuer,
		"provider": h.ssoClient.Config().DisplayName(),
	})
	http.Redirect(w, r, config.WebOrigin()+flow.Next, http.StatusFound)
}

// HandleSSOBackchannelLogout ends the sessions that a sign-in at the provider
// opened here, when that sign-in has ended there (OpenID Connect Back-Channel
// Logout 1.0). The provider calls it, not a browser.
func (h *Handlers) HandleSSOBackchannelLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.SsoClientEnabled() {
		httpx.Error(w, http.StatusNotFound, "this deployment is not a client of an SSO provider")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	session, err := h.ssoClient.VerifyLogoutToken(r.Context(), r.PostFormValue("logout_token"))
	if err != nil {
		slog.Warn("refused a sign-out from the SSO provider", "error", err)
		httpx.Error(w, http.StatusBadRequest, "invalid logout_token")
		return
	}
	ended, err := h.authn.EndProviderSession(r.Context(), session)
	if err != nil {
		slog.Error("could not end the sessions of a sign-out at the SSO provider", "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not end the session")
		return
	}
	slog.Info("a person signed out at the SSO provider", "sessions", ended)
	w.WriteHeader(http.StatusOK)
}

// failSSO puts somebody back on the sign-in screen with a reason it can render.
// The reason is a short code rather than a message: it crosses an origin as a
// query parameter, and the screen it lands on is the one that knows the
// person's language.
func (h *Handlers) failSSO(w http.ResponseWriter, r *http.Request, reason string) {
	telemetry.RecordLogin(telemetry.LoginSSO, false)
	http.Redirect(w, r, config.WebOrigin()+"/login?sso_error="+reason, http.StatusFound)
}
