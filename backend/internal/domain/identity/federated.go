/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A distribution's own sign-in buttons (pkg/nexus/signin.go). Named, they
 * replace every button of the core's — Google's and the Socials' — and the
 * routes behind them; the identity the distribution proves lands on the same
 * rail a Social's does (social.go), so every rule there holds for it.
 */

package identity

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/federation"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/httpx"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/secrethash"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/security"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

var buttonKey = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// buttons are host.Options.SignInButtons; set once, before the server is built.
var buttons []nexus.SignInButton

// SetSignInButtons takes the distribution's buttons. A button without a key,
// an issuer or a start, or with a key taken, is left out and logged.
func SetSignInButtons(list []nexus.SignInButton) {
	buttons = nil
	for _, b := range list {
		switch {
		case !buttonKey.MatchString(b.Key) || slices.Contains(reservedKeys, b.Key):
			slog.Error("a sign-in button's key is not usable; it is not offered", "key", b.Key)
		case b.Issuer == "" || (b.StartURL == "" && !b.Hidden):
			slog.Error("a sign-in button has no issuer or start; it is not offered", "key", b.Key)
		case slices.ContainsFunc(buttons, func(o nexus.SignInButton) bool { return o.Key == b.Key || o.Issuer == b.Issuer }):
			slog.Error("two sign-in buttons share a key or an issuer; the later is not offered", "key", b.Key)
		default:
			buttons = append(buttons, b)
		}
	}
}

// reservedKeys are the routes under /auth/ that are not a provider's.
var reservedKeys = []string{"sso", "bind", "eid", "passkey", "login", "logout"}

// OwnButtons is whether the distribution brought its own buttons, and so the
// core offers none of its own. A hidden one is no button: it takes nothing away.
func OwnButtons() bool {
	return slices.ContainsFunc(buttons, func(b nexus.SignInButton) bool { return !b.Hidden })
}

func buttonOn(b nexus.SignInButton) bool { return b.Enabled == nil || b.Enabled() }

func button(key string) (nexus.SignInButton, bool) {
	i := slices.IndexFunc(buttons, func(b nexus.SignInButton) bool { return b.Key == key })
	if i < 0 {
		return nexus.SignInButton{}, false
	}
	return buttons[i], true
}

// asSocial is the button in the shape the Socials' rail takes; only Key, Name
// and Issuer are read there.
func asSocial(b nexus.SignInButton) federation.Social {
	return federation.Social{Key: b.Key, Name: b.Name, Issuer: b.Issuer}
}

// AsFederatedSignIn is h as nexus.FederatedSignIn.
func (h *Handlers) AsFederatedSignIn() nexus.FederatedSignIn { return federated{h} }

type federated struct{ h *Handlers }

func (f federated) Allowed() bool { return f.h.LocalLoginAllowed() }

// A hidden way in is started by the distribution, often from a link a chat
// or a device sent — and a link is a thing that can be forwarded. A sign-in
// that trusted the link alone would open the sender's account in whatever
// browser clicked it (login CSRF), or park the sender's identity with a
// gerege_bind cookie in the recipient's browser, whose e-ID approval would
// then attach it to the recipient's account (binding.go). So a hidden sign-in
// has to be finished by the browser that began it: Begin sets a cookie there
// carrying the start's digest and the button's key, the distribution carries
// the start through its own flow, and SignIn requires the two to agree.
//
// Each start has a cookie of its own, named after a prefix of the start's
// digest, so two starts in one browser (two tabs, two buttons) do not
// overwrite each other; the cookies end with hiddenStartTTL.
const hiddenStartCookiePrefix = "gerege_signin_start_"

// hiddenStartTTL is how long a started hidden sign-in may take: long enough to
// switch to a chat app and back.
const hiddenStartTTL = 15 * time.Minute

// hiddenStartCookiePath is the whole plane: the distribution finishes on its
// own routes, which the core does not know.
const hiddenStartCookiePath = "/"

func hiddenStartValue(key, start string) string { return key + "." + secrethash.Hex(start) }

// hiddenStartCookieName is the cookie that carries start.
func hiddenStartCookieName(start string) string {
	return hiddenStartCookiePrefix + secrethash.Hex(start)[:16]
}

func (f federated) Begin(w http.ResponseWriter, r *http.Request, key string) string {
	b, ok := button(key)
	if !ok || !b.Hidden || !buttonOn(b) || !f.h.LocalLoginAllowed() {
		return ""
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		slog.Error("could not start a hidden sign-in", "provider", key, "error", err)
		return ""
	}
	start := hex.EncodeToString(buf)
	httpx.SetCookie(w, hiddenStartCookieName(start), hiddenStartValue(key, start), hiddenStartCookiePath, int(hiddenStartTTL.Seconds()))
	return start
}

// holdsHiddenStart says whether r's browser was given start for key by Begin.
// Constant-time: the cookie carries a digest of the secret.
func holdsHiddenStart(r *http.Request, key, start string) bool {
	if start == "" {
		return false
	}
	cookie, err := r.Cookie(hiddenStartCookieName(start))
	if err != nil || cookie.Value == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(hiddenStartValue(key, start))) == 1
}

func (f federated) SignIn(w http.ResponseWriter, r *http.Request, key string, id nexus.FederatedIdentity, next string) {
	b, ok := f.ready(w, r, key, id, false)
	if !ok {
		return
	}
	if b.Hidden {
		if !holdsHiddenStart(r, key, id.Start) {
			slog.Warn("a hidden sign-in was finished by a browser that did not begin it", "provider", key)
			f.Fail(w, r, key, linkNotAskedFor, false)
			return
		}
		// Spent: one start, one sign-in.
		httpx.ClearCookie(w, hiddenStartCookieName(id.Start), hiddenStartCookiePath)
	}
	f.h.signInSocial(w, r, asSocial(b), proven(id), federation.SafeNext(next, defaultLandingPath), socialFailure(asSocial(b)))
}

func (f federated) CanLink(r *http.Request) string {
	// A link start is a top-level GET; one another site asked for would add
	// that site's account to this person's (security.OwnNavigation).
	if !security.OwnNavigation(r) {
		return linkNotAskedFor
	}
	if !f.h.LocalLoginAllowed() {
		return "sso_required"
	}
	claims, err := f.h.sessions.Resolve(r.Context(), auth.TokenFromRequest(r))
	if err != nil {
		return "session_expired"
	}
	return f.h.linkRefusal(r, claims.UserID)
}

func (f federated) Link(w http.ResponseWriter, r *http.Request, key string, id nexus.FederatedIdentity, next string) {
	b, ok := f.ready(w, r, key, id, true)
	if !ok {
		return
	}
	f.h.linkSocialToCurrentAccount(w, r, asSocial(b), proven(id), federation.SafeNext(next, ""))
}

func (f federated) Fail(w http.ResponseWriter, r *http.Request, key, reason string, link bool) {
	if link {
		failSocialLink(w, r, "", reason)
		return
	}
	// The login counter is labelled by key: only a button's, so a caller's
	// typo is not a new series.
	if _, ok := button(key); !ok {
		key = "federated"
	}
	socialFailure(federation.Social{Key: key})(w, r, reason)
}

// ready is the button behind key, switched on, on a deployment whose own
// ways in are open, with an identity that has a subject; otherwise the
// refusal is written.
func (f federated) ready(w http.ResponseWriter, r *http.Request, key string, id nexus.FederatedIdentity, link bool) (nexus.SignInButton, bool) {
	b, ok := button(key)
	switch {
	case !ok || !buttonOn(b):
		f.Fail(w, r, key, "provider_not_configured", link)
	case !f.h.LocalLoginAllowed():
		f.Fail(w, r, key, "sso_required", link)
	case id.Subject == "":
		// The subject is the key the account is found by; without one there is
		// nothing to find, and an empty one must not match an empty one.
		slog.Error("a distribution's provider proved no subject", "provider", key)
		f.Fail(w, r, key, "provisioning_failed", link)
	default:
		return b, true
	}
	return nexus.SignInButton{}, false
}

// proven is id as the rail stores it: an address the provider did not verify
// is not kept.
func proven(id nexus.FederatedIdentity) *federation.Identity {
	out := &federation.Identity{Subject: id.Subject, Name: clipName(id.Name), Claims: id.Claims}
	if id.EmailVerified {
		out.Email, out.EmailVerified = id.Email, true
	}
	return out
}

// ownLogins are the distribution's buttons for GET /auth/sso/config.
func ownLogins() []map[string]string {
	logins := []map[string]string{}
	for _, b := range buttons {
		if !buttonOn(b) || b.Hidden {
			continue
		}
		login := map[string]string{"key": b.Key, "name": b.Name, "start_url": b.StartURL}
		// The screen has its own words for the core's providers only; any
		// other is labelled with its name, as a peer is.
		if b.Key != "google" && !slices.ContainsFunc(federation.Socials, func(s federation.Social) bool { return s.Key == b.Key }) {
			login["peer"] = "true"
		}
		logins = append(logins, login)
	}
	return logins
}

// ownName is BindingProviderName's answer for a distribution's issuer.
func ownName(issuer string) (string, bool) {
	for _, b := range buttons {
		if b.Issuer == issuer {
			return b.Name, true
		}
	}
	return "", false
}
