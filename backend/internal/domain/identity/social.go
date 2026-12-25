/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Signing in with Apple, Facebook, X and GitHub — and with the peers
 * SSO_PEERS names (ssoclient/peer.go), which follow the same rail.
 *
 * Google's rail (google.go) with the provider as a parameter. Every rule is
 * Google's: an additional button that federation closes, a first sign-in that
 * waits on e-ID rather than matching anybody by address, linking only to the
 * session that asked, and never moving an identity off somebody else's
 * account. What is not carried over is Google's domain list, which is about
 * Google Workspace addresses and means nothing at these four.
 *
 * An email is kept only when the provider says it verified it (Apple, GitHub's
 * verified primary); Facebook's and X's never are. Nothing here matches an
 * account by address in any case — the subject is the key — but an unverified
 * one is not written next to the identity either, where something later might.
 */

package identity

import (
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/audit"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/federation"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/config"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/httpx"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/security"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/settings"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/telemetry"
)

// socialProvider is the provider behind s's button, or nil when an administrator
// has it switched off or its credentials are incomplete. A peer has no switch:
// naming it in SSO_PEERS is what turns it on.
func socialProvider(s federation.Social) federation.Provider {
	if OwnButtons() {
		return nil
	}
	if !s.Peer && !settings.Bool(s.Setting) {
		return nil
	}
	provider, err := s.Provider()
	if err != nil {
		// A key that does not parse is the operator's to fix; the button stays
		// away rather than failing under somebody's finger.
		slog.Error("a sign-in provider's credentials do not work", "provider", s.Key, "error", err)
		return nil
	}
	return provider
}

// SocialLogins are the buttons the sign-in screen offers beside Google's, for
// GET /auth/sso/config.
func (h *Handlers) SocialLogins() []map[string]string {
	logins := []map[string]string{}
	if !h.LocalLoginAllowed() {
		return logins
	}
	if OwnButtons() {
		return ownLogins()
	}
	for _, s := range federation.All() {
		if socialProvider(s) != nil {
			login := map[string]string{
				"key": s.Key, "name": s.Name,
				"start_url": config.SelfOrigin() + "/api/v1/auth/" + s.Key + "/start",
			}
			// A peer's button is labelled with its name; the screen has no
			// translation for a key an operator chose.
			if s.Peer {
				login["peer"] = "true"
			}
			logins = append(logins, login)
		}
	}
	return logins
}

func (h *Handlers) socialStart(s federation.Social) http.HandlerFunc {
	fail := socialFailure(s)
	return func(w http.ResponseWriter, r *http.Request) {
		provider := socialProvider(s)
		if provider == nil {
			httpx.Error(w, http.StatusNotFound, s.Name+" sign-in is not configured on this deployment")
			return
		}
		if !h.LocalLoginAllowed() {
			h.refuseFederated(w)
			return
		}
		beginOIDC(w, r, provider, s.Flow(),
			federation.Flow{Next: federation.SafeNext(r.URL.Query().Get("next"), defaultLandingPath)},
			"could not start a sign-in at "+s.Name, fail)
	}
}

// socialLinkStart adds the provider to the account somebody is in; see
// HandleGoogleLinkStart, whose every refusal this repeats.
func (h *Handlers) socialLinkStart(s federation.Social) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		next := linkNext(r)
		if !security.OwnNavigation(r) {
			failSocialLink(w, r, next, linkNotAskedFor)
			return
		}
		provider := socialProvider(s)
		if provider == nil {
			failSocialLink(w, r, next, "provider_not_configured")
			return
		}
		if !h.LocalLoginAllowed() {
			failSocialLink(w, r, next, "sso_required")
			return
		}
		claims, err := h.sessions.Resolve(r.Context(), auth.TokenFromRequest(r))
		if err != nil {
			failSocialLink(w, r, next, "session_expired")
			return
		}
		if reason := h.linkRefusal(r, claims.UserID); reason != "" {
			failSocialLink(w, r, next, reason)
			return
		}
		beginOIDC(w, r, provider, s.Flow(), federation.Flow{Next: next, Link: true},
			"could not start a "+s.Name+" link", func(w http.ResponseWriter, r *http.Request, reason string) {
				failSocialLink(w, r, next, reason)
			})
	}
}

// AppleFormPost turns Apple's cross-site POST back into a GET on the same
// callback. The flow cookie and the session are SameSite=Lax, which a
// cross-site POST does not carry and a top-level GET does — so the callback
// proper runs with both, as Google's does. The name Apple posts once, on the
// first sign-in, waits in a cookie of its own: the id_token never carries it,
// and a person's name does not belong in a URL that proxies log.
func AppleFormPost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid form")
		return
	}
	q := url.Values{}
	for _, key := range []string{"code", "state", "error"} {
		if value := r.PostForm.Get(key); value != "" {
			q.Set(key, value)
		}
	}
	if name := clipName(federation.AppleName(r.PostForm.Get("user"))); name != "" {
		httpx.SetCookie(w, appleNameCookie, base64.RawURLEncoding.EncodeToString([]byte(name)), r.URL.Path, 60)
	}
	http.Redirect(w, r, r.URL.Path+"?"+q.Encode(), http.StatusSeeOther)
}

func (h *Handlers) socialCallback(s federation.Social) http.HandlerFunc {
	fail := socialFailure(s)
	return func(w http.ResponseWriter, r *http.Request) {
		provider := socialProvider(s)
		if provider == nil || !h.LocalLoginAllowed() {
			httpx.Error(w, http.StatusNotFound, s.Name+" sign-in is not configured on this deployment")
			return
		}
		var postedName string
		if s.FormPost {
			postedName = takeAppleName(w, r)
		}
		flow, identity, ok := finishOIDC(w, r, provider, s.Flow(), s.Name, "a "+s.Name, fail)
		if !ok {
			return
		}
		if identity.Name == "" {
			identity.Name = postedName
		}
		if !identity.EmailVerified {
			identity.Email = ""
		}

		if flow.Link {
			h.linkSocialToCurrentAccount(w, r, s, identity, federation.SafeNext(flow.Next, ""))
			return
		}
		h.signInSocial(w, r, s, identity, flow.Next, fail)
	}
}

// signInSocial lands a proven identity: a session for the account that holds
// it, or the e-ID binding for one nobody holds yet. A distribution's own
// buttons come here too (federated.go).
func (h *Handlers) signInSocial(w http.ResponseWriter, r *http.Request, s federation.Social, identity *federation.Identity, next string,
	fail func(http.ResponseWriter, *http.Request, string)) {
	userID, err := h.ssoIdentityOwner(r.Context(), s.Issuer, identity.Subject)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// Nobody here holds this account yet: park it and ask for eID once,
		// exactly as a first Google sign-in does (binding.go).
		token, bindErr := h.startIdentityBinding(r.Context(), s.Issuer, identity)
		if bindErr != nil {
			slog.Error("could not start an identity binding", "provider", s.Key, "error", bindErr)
			fail(w, r, "binding_failed")
			return
		}
		slog.Info("a first sign-in is waiting on eID", "provider", s.Key)
		setBindingCookie(w, token)
		target := config.WebOrigin() + "/login/bind?b=" + url.QueryEscape(token)
		if next != "" {
			target += "&next=" + url.QueryEscape(next)
		}
		http.Redirect(w, r, target, http.StatusFound)
		return
	case err != nil:
		slog.Error("could not look up a verified identity", "provider", s.Key, "error", err)
		fail(w, r, "provisioning_failed")
		return
	}
	h.touchSSOIdentity(r.Context(), s.Issuer, identity)
	workspaceID, err := h.authn.LandingWorkspaceFor(r.Context(), userID)
	if err != nil {
		slog.Error("could not find where a sign-in lands", "provider", s.Key, "error", err)
		fail(w, r, "provisioning_failed")
		return
	}

	token, expiresAt, err := h.authn.IssueSession(r, userID, workspaceID, s.Key)
	if err != nil {
		slog.Error("could not establish a session", "provider", s.Key, "error", err, "user_id", userID)
		fail(w, r, "session_failed")
		return
	}
	auth.SetSessionCookie(w, token, expiresAt)
	telemetry.RecordLogin(s.Key, true)
	audit.Record(r.Context(), workspaceID, userID, "auth.login_success", "user", map[string]any{
		"method": s.Key,
		"email":  identity.Email,
	})
	http.Redirect(w, r, config.WebOrigin()+next, http.StatusFound)
}

// linkSocialToCurrentAccount is linkGoogleToCurrentAccount for s.
func (h *Handlers) linkSocialToCurrentAccount(w http.ResponseWriter, r *http.Request, s federation.Social, identity *federation.Identity, next string) {
	claims, err := h.sessions.Resolve(r.Context(), auth.TokenFromRequest(r))
	if err != nil {
		failSocialLink(w, r, next, "session_expired")
		return
	}
	if reason := h.linkRefusal(r, claims.UserID); reason != "" {
		failSocialLink(w, r, next, reason)
		return
	}
	// Refuse rather than move: see linkGoogleToCurrentAccount.
	if owner, err := h.ssoIdentityOwner(r.Context(), s.Issuer, identity.Subject); err == nil && owner != claims.UserID {
		slog.Info("refused to move an identity between accounts", "provider", s.Key, "requested_by", claims.UserID)
		failSocialLink(w, r, next, "already_linked_elsewhere")
		return
	}
	h.linkSSOIdentity(r.Context(), claims.UserID, s.Issuer, identity)
	audit.Record(r.Context(), claims.WorkspaceID, claims.UserID, "identity."+s.Key+"_linked", "user",
		map[string]any{"issuer": s.Issuer})
	http.Redirect(w, r, config.WebOrigin()+linkLanding(next), http.StatusFound)
}

// socialFailure is failGoogle for s: the counter, then the sign-in screen.
func socialFailure(s federation.Social) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, reason string) {
		telemetry.RecordLogin(s.Key, false)
		http.Redirect(w, r, config.WebOrigin()+"/login?sso_error="+url.QueryEscape(reason), http.StatusFound)
	}
}

// failSocialLink is failGoogleLink: back to next or the profile, with the reason.
func failSocialLink(w http.ResponseWriter, r *http.Request, next, reason string) {
	slog.Info("a provider link attempt failed", "reason", reason)
	http.Redirect(w, r, linkErrorURL(next, reason), http.StatusFound)
}

// appleNameCookie carries the name from AppleFormPost to the callback it
// redirects to, on that path only.
const appleNameCookie = "nexus_apple_name"

// takeAppleName reads the name AppleFormPost left and clears it.
func takeAppleName(w http.ResponseWriter, r *http.Request) string {
	cookie, err := r.Cookie(appleNameCookie)
	if err != nil {
		return ""
	}
	httpx.ClearCookie(w, appleNameCookie, r.URL.Path)
	raw, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil || !utf8.Valid(raw) {
		return ""
	}
	return clipName(string(raw))
}

// clipName bounds the unsigned name Apple posts: a display name, not a body.
func clipName(name string) string {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > 200 {
		name = string([]rune(name)[:200])
	}
	return name
}

// socialName is BindingProviderName's answer for these issuers.
func socialName(issuer string) (string, bool) {
	for _, s := range federation.All() {
		if s.Issuer == issuer {
			return s.Name, true
		}
	}
	return "", false
}
