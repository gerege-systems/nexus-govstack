/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// ------------------------------------------------------------- fresh sign-in

// FreshSignInRequiredCode is the code a refusal for a stale session carries.
//
// The shell knows it: an action answered with it opens the sign-in sheet
// (passkey or e-ID) and, once the person has signed in again, sends the same
// request a second time. A module that refuses for this reason itself rather
// than through RequireFreshSignIn must use this code, or the person is shown an
// error where they should have been shown the sheet.
const FreshSignInRequiredCode = "fresh_sign_in_required"

// FreshSignIn reports when the caller's session was opened, and whether that
// was within the last `within` by a sign-in that proves who the person is.
//
// It is the platform's step-up, published. The core guards adding a passkey, a
// second factor, a first password and a device grant this way, and a module
// has actions of the same weight — a live API key, a payout account — that a
// stolen cookie must not be able to perform. A cookie is old; somebody who
// signed in with e-ID or a passkey five minutes ago is a person.
//
// ok is false — never an error — for a request with no session behind it, for one opened by a method that does not authenticate the
// person (a refreshed device grant), and for one older than within. at is the
// sign-in's time when the session is known, zero otherwise; an audit row can
// record it beside the act.
//
// The clock is the database's, so no replica decides by its own. A session a
// switch of workspace produced counts from the original sign-in.
//
// err means the question could not be answered: the deployment provides no
// FreshSignInChecker, or the lookup failed. Treat it as a refusal — a step-up
// that fails open is no step-up.
func FreshSignIn(ctx context.Context, within time.Duration) (at time.Time, ok bool, err error) {
	// The checker first: a deployment that cannot answer (a package beside the
	// platform, pkg/appsdk/modulehost, holds no session) must say so rather
	// than answer "not fresh" — the person would sign in again and be refused
	// again, for ever.
	checker, err := Capability[FreshSignInChecker]()
	if err != nil {
		return time.Time{}, false, err
	}
	token, _ := ctx.Value(sessionTokenKey).(string)
	if token == "" {
		return time.Time{}, false, nil
	}
	return checker.SignedInWithin(ctx, token, within)
}

// RequireFreshSignIn is FreshSignIn as middleware.
//
// A request whose session is not fresh is answered 403
//
//	{"error": "…", "code": "fresh_sign_in_required", "within_seconds": 600}
//
// which the shell turns into "sign in again" and then repeats. A request with
// no caller is 401; a deployment that cannot answer is 503 rather than a pass.
// Layer it on the dangerous routes only: revoking, disabling — anything that
// protects — must never be slowed down by it.
func RequireFreshSignIn(within time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := UserFromContext(r.Context()); err != nil {
				Error(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			_, fresh, err := FreshSignIn(r.Context(), within)
			if err != nil {
				slog.ErrorContext(r.Context(), "nexus: could not tell how recently the caller signed in", "error", err)
				Error(w, http.StatusServiceUnavailable, "could not check how recently you signed in")
				return
			}
			if !fresh {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error":          "this needs a fresh sign-in",
					"code":           FreshSignInRequiredCode,
					"within_seconds": int64(within / time.Second),
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// FreshSignInChecker is what the platform installs for FreshSignIn to use.
type FreshSignInChecker interface {
	// SignedInWithin answers for the session behind token: when it was signed
	// in, and whether that was within `within` by a method that proves the
	// person, by the person themselves.
	SignedInWithin(ctx context.Context, token string, within time.Duration) (at time.Time, fresh bool, err error)
}

// WithSessionToken records the session a request arrived with, so that
// FreshSignIn can ask about it.
//
// The platform's session middleware calls it. There is no getter outside this
// package on purpose: a module asks whether the session is fresh, it never
// holds the token that is the session's whole authority.
func WithSessionToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, sessionTokenKey, token)
}

// sessionTokenKey carries the caller's session token; see WithSessionToken.
const sessionTokenKey contextKey = "session_token"

// ------------------------------------------------------------------ client IP

// ClientIP is the address the request came from, as this deployment decides it.
//
// Published because a module that keeps an IP allowlist, or writes the caller's
// address into its audit, must not read X-Forwarded-For itself: the header is
// whatever the caller typed unless a proxy the deployment trusts wrote it, and
// which proxies are trusted (TRUST_PROXY_HEADERS, TRUSTED_PROXY_CIDRS) is the
// platform's configuration. This is the same answer the rate limiter counts by.
//
// A deployment that provides no ClientAddresses gets the peer address alone —
// never a header. The zero Addr means the address could not be read; it is
// never in an allowlist.
func ClientIP(r *http.Request) netip.Addr {
	raw := ""
	if resolve, err := Capability[ClientAddresses](); err == nil {
		raw = resolve.ClientAddress(r)
	} else {
		raw = r.RemoteAddr
		if host, _, splitErr := net.SplitHostPort(r.RemoteAddr); splitErr == nil {
			raw = host
		}
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil {
		return netip.Addr{}
	}
	return addr.Unmap().WithZone("")
}

// ClientAddresses is what the platform installs for ClientIP to use.
type ClientAddresses interface {
	// ClientAddress is the caller's address as text, from the peer and the
	// forwarding headers of the proxies this deployment trusts.
	ClientAddress(r *http.Request) string
}
