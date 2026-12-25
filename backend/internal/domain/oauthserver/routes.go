/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// ProtocolRoutes are the OpenID Connect Provider & OAuth2 Authorization Server.
//
// These sit at the root rather than under /api/, which is where the
// specification puts them and what SSO_ISSUER advertises — the reverse
// proxy has to route them to this service explicitly.
//
// tokenLimit, introspectLimit, registerLimit and formLimit are built by the
// composition root, which holds the Redis client the deployment-wide half of
// each budget needs; this package does not, and should not for the sake of two
// lines. /oauth2/token and /oauth2/revoke share tokenLimit on purpose — see
// ratelimit.go. formLimit is the one browsers' forms share
// (auth.FormPostRatePerMinute).
func (s *SSOProvider) ProtocolRoutes(r chi.Router, tokenLimit, introspectLimit, registerLimit, formLimit func(http.Handler) http.Handler) {
	r.Get("/.well-known/openid-configuration", s.HandleOIDCDiscovery)
	r.Get("/.well-known/jwks.json", s.HandleJWKS)

	// The authorization endpoint is a browser destination: it reads the
	// session cookie itself and answers with redirects, so it must not sit
	// behind the API's bearer-token middleware.
	r.Get("/oauth2/auth", s.HandleAuthorize)
	// The back-channel endpoints check a client secret for anyone who asks, so
	// they are budgeted — per replica and, with Redis, per deployment. Not with
	// the sign-in budget: see ssoprovider/ratelimit.go for why.
	r.With(tokenLimit).Post("/oauth2/token", s.HandleTokenEndpoint)
	r.With(introspectLimit).Post("/oauth2/introspect", s.HandleIntrospect)
	r.With(tokenLimit).Post("/oauth2/revoke", s.HandleRevoke)
	// AI assistants register themselves (connector.go). Open, and every call
	// writes a row, so it has a budget of its own, far below the token one.
	r.With(registerLimit).Post("/oauth2/register", s.HandleRegister)
	r.Get("/oauth2/userinfo", s.HandleUserInfo)
	r.Post("/oauth2/userinfo", s.HandleUserInfo)
	// RP-initiated logout, which the discovery document has advertised since it
	// was written. Like the authorization endpoint it is a browser destination:
	// it reads the session cookie and answers with a redirect. The posted one
	// reads a body from anybody, so it is budgeted.
	r.Get("/oauth2/logout", s.HandleEndSession)
	r.With(formLimit).Post("/oauth2/logout", s.HandleEndSession)
}

// PublicRoutes are the provider's routes under the API that answer without a
// session.
func (s *SSOProvider) PublicRoutes(r chi.Router) {
	// Who is asking. The sign-in screen shows the name of the application
	// that sent somebody here, and it has to resolve it server-side —
	// see HandleClientInfo for why passing it in the redirect would be a
	// phishing kit rather than a feature.
	r.Get("/oauth2/client-info", s.HandleClientInfo)
}

// Routes are the consent screen, inside the authenticated group.
func (s *SSOProvider) Routes(r chi.Router) {
	// Consent screen. The browser endpoint at /oauth2/auth redirects
	// here; these two describe the pending grant and record the
	// answer. Both re-validate the request against the database, so
	// the frontend is a renderer rather than a source of truth.
	r.Get("/oauth2/consent", s.HandleConsentPrompt)
	// Granting an application access in somebody's name is theirs to do.
	r.Post("/oauth2/consent", s.HandleConsentDecision)
	// The applications the person let in, and taking one back (grants.go).
	r.Get("/oauth2/grants", s.HandleGrants)
	r.Delete("/oauth2/grants/{client}", s.HandleWithdraw)
}
