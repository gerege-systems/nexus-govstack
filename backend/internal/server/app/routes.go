/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package app

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/oauthclients"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/oauthserver"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/config"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/security"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

// AuthMiddleware is "who is making this request, and for which workspace".
//
// Exported for one caller: internal/server, which mounts internal/domain/me
// behind it. A port rather than an import in the other direction — person asks a
// question and gets an answer, and does not gain the ability to run this plane's
// queries. The same shape a module's RegisterRoutes takes.
func (s *Service) AuthMiddleware() func(http.Handler) http.Handler { return s.signedIn }

// signedIn is authentication and then the person's own request budget
// (settings.APIRequestsPerMinute): every signed-in route passes both.
func (s *Service) signedIn(next http.Handler) http.Handler {
	if s.perUser != nil {
		next = s.perUser(next)
	}
	return s.authn.Middleware(next)
}

// Connector is the authorization server an AI assistant's token is checked
// against (ssoprovider/connector.go), for the person's MCP endpoint.
func (s *Service) Connector() *oauthserver.SSOProvider { return s.ssoProvider }

// Routes mounts this plane's HTTP surface on the router the seam gives it.
//
// The global middleware, /health, /ready and /metrics are not here: they belong
// to the process, and the administration (/api/v1/admin) is mounted beside
// this by the same seam. See pkg/host.
func (s *Service) Routes(r chi.Router) {
	// Each subpackage says which paths it serves; this says where they are
	// mounted, in which group, and with which budget in front of them. The
	// split is what keeps two features from editing the same three hundred
	// lines: a new route is a line in its own package, and this file changes
	// only when the plane's shape does.
	//
	// The budgets are built here because they are shared across packages — the
	// sign-in bucket is spent by recovery links and the
	// password change as well as by /auth/login — and a budget built twice is
	// two budgets. SharedRateLimitMiddleware holds no state of its own, so one
	// value per bucket is the same guard the per-route calls used to build.
	//
	// Nothing routes by declaration order — the patterns are distinct — so the
	// calls are grouped by package rather than interleaved as the lines were.
	// What does matter is which group a route is in and the order of the
	// middleware in front of it, and internal/server/app/testdata/route_chains.txt
	// is what says both are unchanged.

	// The back-channel endpoints check a client secret for anyone who asks, so
	// they are budgeted — per replica and, with Redis, per deployment. Not with
	// the sign-in budget: see ssoprovider/ratelimit.go for why.
	tokenLimit := security.SharedRateLimitMiddleware(oauthserver.NewTokenEndpointLimiter(),
		security.NewSharedLimiter(s.bus.Client(), "oauth2-token", oauthserver.TokenEndpointRatePerMinute, time.Minute))
	introspectLimit := security.SharedRateLimitMiddleware(oauthserver.NewIntrospectionLimiter(),
		security.NewSharedLimiter(s.bus.Client(), "oauth2-introspect", oauthserver.IntrospectionRatePerMinute, time.Minute))
	registerLimit := security.SharedRateLimitMiddleware(oauthserver.NewRegistrationLimiter(),
		security.NewSharedLimiter(s.bus.Client(), "oauth2-register", oauthserver.RegistrationRatePerMinute, time.Minute))
	// The forms a browser posts from another site: one budget for both.
	formPost := security.SharedRateLimitMiddleware(auth.NewFormPostLimiter(),
		security.NewSharedLimiter(s.bus.Client(), "form-post", auth.FormPostRatePerMinute, time.Minute))
	s.ssoProvider.ProtocolRoutes(r, tokenLimit, introspectLimit, registerLimit, formPost)

	login := security.SharedRateLimitMiddleware(s.loginLimiter, s.sharedLogin)
	poll := security.SharedRateLimitMiddleware(s.pollLimiter, s.sharedPoll)
	eidStart := security.SharedRateLimitMiddleware(s.eidStartLimiter, s.sharedEIDStart)
	eidQR := security.SharedRateLimitMiddleware(s.eidQRLimiter, s.sharedEIDQR)

	// Platform API
	r.Route("/api/v1", func(api chi.Router) {
		s.identity.SignInRoutes(api, login, poll, eidStart, eidQR, formPost)
		s.authn.PublicRoutes(api)
		s.ssoProvider.PublicRoutes(api)
		s.appinstall.PublicRoutes(api)

		// Protected endpoints
		api.Group(func(pr chi.Router) {
			pr.Use(s.signedIn)

			s.authn.Routes(pr)
			s.profile.Routes(pr, login, s.authn.RequireAdmin)
			s.identity.Routes(pr, poll)
			s.appinstall.Routes(pr)
			s.ssoProvider.Routes(pr)
			s.ssoProvider.AdminRoutes(pr, s.authn.RequireAdmin)
			// Registering apps and taking trial keys are for the platform that is
			// made for developers; the others do not have them at all.
			if config.HasPlace(config.PlaceDeveloper) {
				oauthclients.New(oauthserver.AsClientRegistry(s.ssoProvider)).Routes(pr, s.authn.RequirePermissionOrOwnHome)
				// Trial keys belong to the person, not to the workspace they are in.
				s.sandbox.Routes(pr)
			}
			s.access.Routes(pr)
			s.aiSvc.Routes(pr, s.permissions)
			s.chat.Routes(pr, s.permissions)
		})
	})

	// Register compile-time Business App Routes with Workspace & App Gate protection
	s.registerAppModuleRoutes(r)
}

// registerAppModuleRoutes mounts every compile-time business module behind the
// workspace app gate. Billing, Documents and the Developer Portal used to be wired
// straight into the protected group, so their endpoints stayed reachable for
// workspaces that had never installed the app.
func (s *Service) registerAppModuleRoutes(r chi.Router) {
	known := map[string]bool{}
	newRoutes(r, known) // what is mounted so far is the platform's own
	for _, module := range nexus.List() {
		gate, userGate := s.appinstall.GateMiddleware(module.ID()), s.appinstall.UserGateMiddleware(module.ID())
		module.RegisterRoutes(r, gate)
		if pa, ok := module.(nexus.UserApp); ok {
			pa.RegisterUserRoutes(r, userGate)
		}
		if ps, ok := module.(nexus.PageServer); ok {
			mountPages(r, "/r/"+pageSlug(module.ID()), gate, ps.RegisterPages)
		}
		if ps, ok := module.(nexus.UserPageServer); ok {
			mountPages(r, "/r/me/"+pageSlug(module.ID()), userGate, ps.RegisterUserPages)
		}
		warnUndeclaredRoutes(module, newRoutes(r, known))
	}
}

// mountPages mounts a module's own pages (nexus.PageServer) at prefix. The
// gate closes the whole mount, and is still
// handed to the module so the contract matches RegisterRoutes.
func mountPages(r chi.Router, prefix string, gate func(http.Handler) http.Handler, register func(chi.Router, func(http.Handler) http.Handler)) {
	r.Route(prefix, func(pr chi.Router) {
		pr.Use(gate)
		register(pr, gate)
	})
}

// pageSlug is nexus.AppSlug, refused for the slugs the person and admin
// trees are mounted under: an app called "me" would sit on top of every
// person page. A startup failure, because the alternative is a page that
// quietly belongs to somebody else.
func pageSlug(appID string) string {
	slug := nexus.AppSlug(appID)
	if slug == "me" || slug == "cp" || slug == "" {
		panic("nexus: app " + appID + " serves pages under the reserved slug /r/" + slug + "/; give it another id")
	}
	return slug
}
