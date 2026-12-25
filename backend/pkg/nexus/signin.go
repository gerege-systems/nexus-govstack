/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import "net/http"

// Sign-in buttons a distribution brings itself.
//
// The core offers Google, Apple, Facebook, X, GitHub and the SSO_PEERS buttons
// on its own. A distribution that wants those to be its own — another
// provider, another scope, a profile it reads further — names its buttons in
// host.Options.SignInButtons, and from then on the core offers those instead
// of every one of its own. The distribution runs the provider's flow (OAuth,
// OIDC, anything) on its own routes and hands the account it proved to
// FederatedSignIn.
//
// What stays the core's is what decides who somebody is: a first sign-in
// waits on e-ID, a link goes only to the session that asked, an identity is
// never moved off somebody else's account, and the session, its cookie and
// the audit line are written here. A distribution cannot loosen any of that,
// because it never holds the pieces.

// SignInButton is one button on the sign-in screen.
type SignInButton struct {
	// Key names the button: the screen's key, the audit line's method and the
	// login counter's label. Lower-case letters, digits and '-'.
	Key string
	// Name is what the screen and the e-ID binding screen call the provider.
	Name string
	// Issuer is what the identity is stored under (registry.user_sso_identities).
	// Keep the core's for a provider it offered before — "https://accounts.google.com",
	// "https://appleid.apple.com", "facebook", "x", "github" — or every account
	// linked to it is a stranger again.
	Issuer string
	// StartURL is where the button goes; ?next=<path> is appended.
	StartURL string
	// Enabled is asked on every request; nil is always on.
	Enabled func() bool
	// Hidden is a way in with no button: the distribution starts it itself,
	// from somewhere the person already is (a chat that proved who wrote to
	// it, a device it paired). It is not on the screen and does not take the
	// core's buttons away; StartURL may be empty. The rest is any button's: a
	// first sign-in waits on e-ID, then the identity alone opens a session.
	//
	// It must begin in the browser that will finish it. The distribution calls
	// FederatedSignIn.Begin from that browser's request, carries the start it
	// returns through its own flow (the chat's deep link, the pairing code)
	// and hands it back in FederatedIdentity.Start; SignIn refuses a hidden
	// sign-in whose start this browser was not given. Without that, a sign-in
	// link proved for one person's chat and forwarded to another would sign
	// the second into the first's account, or bind the first's identity to
	// the second's on their e-ID approval.
	Hidden bool
}

// FederatedIdentity is an account at a provider, as the provider proved it.
type FederatedIdentity struct {
	// Subject is the provider's id for the account. It, with the button's
	// Issuer, is the only key an account is found by — never the address.
	Subject string
	Name    string
	// Email is kept only when EmailVerified.
	Email         string
	EmailVerified bool
	// Claims is what the provider said, shown to the person on their profile.
	Claims map[string]any
	// Start is what FederatedSignIn.Begin returned for this sign-in, carried
	// through the provider's flow. Required for a Hidden button; ignored for
	// any other.
	Start string
}

// FederatedSignIn finishes what a distribution's button started. Each method
// writes the whole answer — a redirect to the shell — so the handler that
// calls it returns right after.
type FederatedSignIn interface {
	// Allowed is false on a deployment that federates (SSO_CLIENT_ISSUER): its
	// own ways in are closed, the distribution's buttons with them.
	Allowed() bool
	// Begin starts a Hidden button's sign-in in the browser r came from: it
	// sets a short-lived cookie there and returns the start the distribution
	// carries to SignIn in FederatedIdentity.Start. Empty when key is not a
	// hidden button that is on, on a deployment whose own ways in are open.
	Begin(w http.ResponseWriter, r *http.Request, key string) (start string)
	// SignIn opens a session for the account that holds id, or parks id and
	// sends the person to prove themselves with e-ID once. next is a path in
	// the shell. For a Hidden button it first requires id.Start to be the one
	// Begin gave this browser, and spends it.
	SignIn(w http.ResponseWriter, r *http.Request, key string, id FederatedIdentity, next string)
	// CanLink is whether r's session may add a provider: empty when it may,
	// otherwise the reason to hand Fail(link: true). It may when it was signed
	// in within ten minutes and, once the account has a passkey, an e-ID or an
	// authenticator app, with one of them. Link asks the same again.
	CanLink(r *http.Request) (reason string)
	// Link adds id to the account r's session is in.
	Link(w http.ResponseWriter, r *http.Request, key string, id FederatedIdentity, next string)
	// Fail sends the person back with a reason the shell renders: to the
	// sign-in screen, or for a link to their profile.
	Fail(w http.ResponseWriter, r *http.Request, key, reason string, link bool)
}

// SignIns is the core's FederatedSignIn.
func SignIns() (FederatedSignIn, error) { return Capability[FederatedSignIn]() }
