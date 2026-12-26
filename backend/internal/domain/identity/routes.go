/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package identity

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/federation"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/config"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/security"
)

// SignInRoutes are every unauthenticated path by which somebody arrives with an
// identity somebody else vouches for.
//
// login and poll are the two budgets, passed in rather than built here: they
// are shared with routes in other packages (the recovery links, device
// enrolment, the password change), and a budget built twice is two budgets.
// eidStart is the QR/App2App start's own — see auth.EIDStartRatePerMinute —
// and formPost Apple's return, see auth.FormPostRatePerMinute.
//
// /auth/login is here although its handler is the sign-in package's, because
// what decides whether it answers at all is RequireLocalLogin — identity's
// rule about federation — and the rule reads better beside the other routes it
// closes.
func (h *Handlers) SignInRoutes(r chi.Router, login, poll, eidStart, eidQR, formPost func(http.Handler) http.Handler) {
	// Nobody is signed in on these, so the CSRF gate has no cookie to defend
	// and stands aside — and a cross-site form could sign the person in as
	// somebody else. A body must be JSON, which a form cannot send without a
	// preflight; see security.RequireJSONBody.
	// Apple returns with a cross-site form POST, which is everything this
	// guard exists to refuse; that handler only turns it into a GET on the
	// same callback, where the flow cookie is checked (social.go).
	for _, s := range federation.Socials {
		if s.FormPost && !OwnButtons() {
			r.With(formPost).Post("/auth/"+s.Key+"/callback", AppleFormPost)
		}
	}
	// The SSO provider's word that somebody signed out there: a form, from its
	// server and no browser. The signed token in it is the whole authority.
	r.Post("/auth/sso/backchannel-logout", h.HandleSSOBackchannelLogout)
	r = r.With(security.RequireJSONBody)
	// Auth with rate limiting
	// Every path by which this deployment establishes an identity of its
	// own. On a deployment that federates, requireLocalLogin closes all of
	// them and says where sign-in actually happens — see
	// sso_client_handlers.go for why that is all or nothing.
	// Each sign-in route also answers to its switch in /admin (auth.SignInMethods):
	// e-ID on by default, username/password off by default.
	r.With(login).Post("/auth/login", h.RequireLocalLogin(auth.RequireSignInMethod(auth.MethodUsername, h.authn.HandleLogin)))
	// One click as the demo account, on a developer's machine. Anywhere else
	// the route does not exist (config.DevLoginEnabled).
	if config.DevLoginEnabled() {
		r.With(login).Post("/auth/dev-login", h.RequireLocalLogin(h.authn.HandleDevLogin))
	}
	// The second half of a password sign-in for an account with a TOTP
	// (auth/secondfactor.go). Same gates and budget as the first half: a
	// guessed code is the same attack as a guessed password.
	r.With(login).Post("/auth/login/second-factor", h.RequireLocalLogin(auth.RequireSignInMethod(auth.MethodUsername, h.authn.HandleLoginSecondFactor)))
	// A passkey sign-in (auth/passkey.go): a whole sign-in on its own, closed
	// with the other local ways in when the deployment federates.
	r.With(login).Post("/auth/passkey/begin", h.RequireLocalLogin(auth.RequireSignInMethod(auth.MethodPasskey, h.authn.HandlePasskeyLoginBegin)))
	r.With(login).Post("/auth/passkey/finish", h.RequireLocalLogin(auth.RequireSignInMethod(auth.MethodPasskey, h.authn.HandlePasskeyLoginFinish)))
	// Not the login limiter either: a QR start pushes nothing and guesses
	// nothing, and behind a carrier NAT the sign-in budget turned citizens
	// away at the QR code. start-id below pushes to a named person's phone,
	// so it stays on login.
	r.With(eidStart).Post("/auth/eid/start", h.RequireLocalLogin(auth.RequireSignInMethod(auth.MethodEID, h.HandleEIDStart)))
	r.With(login).Post("/auth/eid/start-id", h.RequireLocalLogin(auth.RequireSignInMethod(auth.MethodEID, h.HandleEIDStartByNationalID)))
	// Not the login limiter: a citizen polls for as long as it takes them to
	// reach their phone, and sharing that budget with sign-in attempts made
	// a busy office throttle itself out of signing in at all.
	//
	// The poll is where an e-ID sign-in actually issues the session, so it
	// answers to the switch as well as start does: a session started a
	// minute before an administrator turned e-ID off must not finish after it.
	r.With(poll).Post("/auth/eid/poll", h.RequireLocalLogin(auth.RequireSignInMethod(auth.MethodEID, h.HandleEIDPoll)))
	// The v3 QR code, redrawn once a second while a screen waits — for the
	// sign-in, the binding and the profile link alike. It answers to neither
	// switch: it finishes nothing, the flow token is its whole authority, and
	// the profile link (which RequireLocalLogin does not gate) must keep its
	// code fresh on a federated deployment too. Its own budget: a waiting
	// screen asks sixty times a minute and nothing else should share that.
	r.With(eidQR).Post("/auth/eid/qr", h.HandleEIDQR)
	// The mock rail's «Dev нэвтрэх»: approves a mock session, which waits for
	// it. 404 anywhere but the mock rail outside production.
	r.With(poll).Post("/auth/eid/mock-approve", h.HandleEIDMockApprove)

	// Signing in through the provider this deployment is a client of.
	//
	// All three are unauthenticated, and each carries its own authority:
	// the config endpoint says nothing secret, the start endpoint mints the
	// state it later requires, and the callback is answerable only to a
	// browser holding the cookie that start set. They are registered
	// whether or not client mode is on — the handlers answer 404 when it is
	// off, which is a truthful answer that does not depend on the routing
	// table having been built differently.
	//
	// Deliberately not on the login budget. None of them checks a
	// credential — the guessing this deployment has to ration happens at
	// the provider, and starting a sign-in here costs a cookie and a
	// redirect. Sharing the sign-in budget would have meant an office
	// behind one address running itself out of sign-ins by clicking a
	// button that only ever redirects.
	r.Get("/auth/sso/config", h.HandleSSOConfig)
	// Google, when this deployment offers it. Same shape as the federated
	// pair above and public for the same reasons.
	// None of the core's own provider routes when the distribution brought
	// its buttons (federated.go): those paths are its to serve.
	if !OwnButtons() {
		h.providerRoutes(r)
	}

	// Completing a first sign-in from an external provider by proving a
	// national identity. Unauthenticated for the same reason the rest of
	// this group is — nobody is signed in yet — and the binding token in
	// the request is the authority. The e-ID pair is budgeted like the
	// ordinary e-ID pair: starting pushes a notification at somebody's
	// phone, polling waits for them to reach it.
	// The binding token is the authority on these two, so they are
	// budgeted like the other credential routes: reading the screen on
	// the poll budget, agreeing on the sign-in one.
	//
	// The e-ID pair answers to RequireLocalLogin, like the Google routes
	// that park a binding in the first place: a binding parked minutes
	// before federation was switched on must not still finish a local
	// sign-in. It deliberately does NOT answer to the e-ID switch. A binding
	// exists only after a verified Google sign-in; e-ID there is proof of
	// who that Google account belongs to, not a way in on its own, and
	// gating it would leave the Google button (which the card still shows
	// with e-ID off) ending on a refusal for every first-time user.
	r.With(poll).Get("/auth/identity-binding/session", h.HandleBindingSession)
	r.With(login).Post("/auth/identity-binding/consent", h.HandleBindingConsent)
	r.With(login).Post("/auth/identity-binding/eid/start", h.RequireLocalLogin(h.HandleBindingEIDStart))
	r.With(poll).Post("/auth/identity-binding/eid/poll", h.RequireLocalLogin(h.HandleBindingEIDPoll))
	r.Get("/auth/sso/start", h.HandleSSOStart)
	r.Get("/auth/sso/callback", h.HandleSSOCallback)
}

// Routes are identity's routes inside the authenticated group: the ways in
// already attached to the account in front of them.
func (h *Handlers) Routes(r chi.Router, poll func(http.Handler) http.Handler) {
	// The ways into this account (linked.go): e-ID and every provider.
	r.Get("/me/identities", h.HandleListIdentities)
	r.Post("/me/identities/unlink", h.HandleUnlinkIdentity)
	// A workspace's invitation to this account (invitations.go): the
	// person's own e-ID's offers, joined or declined by them, never by an
	// operator acting as them.
	r.Get("/me/invitations", h.HandlePendingInvitations)
	r.Post("/me/invitations/{id}", h.HandleAnswerInvitation)
	// The account's passkeys (auth/passkey.go). Adding one needs a recent
	// sign-in and passkey sign-in on; none of it is for an operator acting as the person.
	r.Get("/me/authentication/passkeys", h.authn.HandlePasskeyList)
	r.Post("/me/authentication/passkeys/begin", auth.RequireSignInMethod(auth.MethodPasskey, h.authn.HandlePasskeyRegisterBegin))
	r.Post("/me/authentication/passkeys", auth.RequireSignInMethod(auth.MethodPasskey, h.authn.HandlePasskeyRegisterFinish))
	r.Delete("/me/authentication/passkeys/{id}", h.authn.HandlePasskeyDelete)
	// Linking an e-ID to the account already signed in. Both halves are the
	// account's: the start draws the account's name into the prompt the
	// citizen approves, and the finish is written to whoever is asking. The
	// start is not on the sign-in budget — like /auth/eid/start it pushes
	// nothing by itself, and a push is budgeted per number (push_limit.go).
	r.With(poll).
		Post("/me/identities/eid/start", h.HandleLinkEIDStart)
	r.With(poll).
		Post("/me/identities/eid", h.HandleLinkEID)
}

// providerRoutes are Google's and the Socials' start, link and callback.
func (h *Handlers) providerRoutes(r chi.Router) {
	r.Get("/auth/google/start", h.HandleGoogleStart)
	// Adding Google to an account that already exists. Registered beside
	// the sign-in routes rather than in the authenticated group because it
	// is a navigation that ends at Google, and the handler resolves the
	// session itself — see handleGoogleLinkStart.
	r.Get("/auth/google/link", h.HandleGoogleLinkStart)
	r.Get("/auth/google/callback", h.HandleGoogleCallback)
	// Apple, Facebook, X and GitHub, and the peers SSO_PEERS names: Google's
	// three routes each, public for the same reasons (social.go).
	for _, s := range federation.All() {
		r.Get("/auth/"+s.Key+"/start", h.socialStart(s))
		r.Get("/auth/"+s.Key+"/link", h.socialLinkStart(s))
		r.Get("/auth/"+s.Key+"/callback", h.socialCallback(s))
	}
}
