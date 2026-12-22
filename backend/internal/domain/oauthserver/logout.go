/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * RP-initiated logout (OpenID Connect RP-Initiated Logout 1.0).
 *
 * The discovery document has advertised end_session_endpoint since it was
 * written, and nothing served it: a relying party that ended its own session
 * and sent the person here — which is what a conformant client does — landed on
 * a 404 while staying signed in at the provider. That is worse than not
 * advertising it at all, because the next click on "sign in" walks straight
 * back into the still-live session and looks like the logout was ignored.
 */

package oauthserver

import (
	"context"
	"crypto/rsa"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/jwtverify"
)

// Why an id_token_hint was not believed. They are never shown to the caller —
// the hint is optional, so a bad one costs the caller nothing but a log line.
var (
	errMalformedToken       = errors.New("id_token_hint is not a compact JWS")
	errUnsupportedAlgorithm = errors.New("id_token_hint is not a kid-bearing RS256 token")
	errUnknownKey           = errors.New("id_token_hint names a key this provider never published")
	errBadSignature         = errors.New("id_token_hint signature does not verify")
)

// SessionEnder ends the platform session a browser is holding.
//
// It is separate from SessionResolver because the two are needed by different
// endpoints and a provider wired with only the first is still a working
// authorization server — it simply cannot honour a logout, and says so in the
// log rather than pretending it did.
type SessionEnder interface {
	Revoke(ctx context.Context, token string) error
}

// AttachSessionEnder wires session revocation into the logout endpoint.
func (s *SSOProvider) AttachSessionEnder(ender SessionEnder) { s.endSessions = ender }

// HandleEndSession implements RP-initiated logout.
//
// The contract is narrow on purpose: it ends the *provider's* session for the
// browser making the request, and then returns the person to the relying party
// that sent them, if that relying party registered somewhere to return them to.
// It does not revoke the client's tokens — those have their own endpoint
// (RFC 7009) and their own short lifetime, and a logout that silently killed a
// backend integration's refresh token would break a machine grant every time a
// person closed a tab.
//
// Both GET and POST are served. The specification allows either, and a client
// redirecting a browser can only produce the first.
//
// Serving GET is also why the session is not ended unconditionally. The
// session cookie is SameSite=Lax, which a top-level navigation carries, so an
// <a href> or a Location header on any page on the web could sign a person out
// of the platform. The session ends only when the request shows a relying
// party asked for it: an id_token_hint this provider signed, naming the
// person this browser is signed in as. A client_id with a registered
// post_logout_redirect_uri is not proof — both are public (the client's own
// sign-out link carries them), so anybody can put that pair in an <a href>.
// Such a request, and one that shows nothing at all, is answered with the
// sign-in page and a hint the front end may render as "sign out?", and the
// session stays. A hint that verifies but names somebody else's account is
// suspect (RP-Initiated Logout §2) and ends nothing.
func (s *SSOProvider) HandleEndSession(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "malformed request")
		return
	}
	ctx := r.Context()

	client, vouched, subject := s.logoutClient(ctx, r.Form.Get("client_id"), r.Form.Get("id_token_hint"))
	requested := strings.TrimSpace(r.Form.Get("post_logout_redirect_uri"))
	registered := requested != "" && client != nil && slices.Contains(client.PostLogoutRedirectURIs, requested)

	if vouched && !s.sessionBelongsTo(r, subject) {
		slog.Info("ignored an id_token_hint that names a different account than the session")
		vouched = false
	}
	if vouched {
		// End the session before anything else can fail. Whatever happens to
		// the redirect afterwards, the person asked to be signed out and must
		// be.
		s.endBrowserSession(r)
		auth.ClearSessionCookie(w)
	} else if requested == "" || registered {
		// Nothing here proves a relying party is behind the request, so the
		// session is left alone and the person is shown where they could sign
		// out themselves. A refused-not-revoked answer rather than a 400: this
		// is a browser, not an API client, and the person in front of it did
		// nothing wrong.
		http.Redirect(w, r, s.issuer+"/login?logout=confirm", http.StatusFound)
		return
	}

	if requested == "" {
		// Nothing to return to. The person is signed out and lands on the
		// platform they signed out of, which is the only page we know is ours.
		http.Redirect(w, r, s.issuer+"/", http.StatusFound)
		return
	}

	// An unregistered return address is refused rather than followed. This is
	// the whole security question the endpoint poses: a logout URL is one a
	// client hands out freely, so anybody can put a post_logout_redirect_uri on
	// it, and following one unchecked would make the provider forward browsers
	// wherever a phishing page asked.
	if !registered {
		slog.Info("refused a post-logout redirect that no client has registered",
			"post_logout_redirect_uri", requested, "client_known", client != nil)
		writeOAuthError(w, http.StatusBadRequest, "invalid_request",
			"post_logout_redirect_uri is not registered for this client")
		return
	}

	target := requested
	if state := r.Form.Get("state"); state != "" {
		if parsed, err := url.Parse(requested); err == nil {
			q := parsed.Query()
			q.Set("state", state)
			parsed.RawQuery = q.Encode()
			target = parsed.String()
		}
	}
	http.Redirect(w, r, target, http.StatusFound)
}

// endBrowserSession revokes the platform session the request carries.
func (s *SSOProvider) endBrowserSession(r *http.Request) {
	token := auth.TokenFromRequest(r)
	if token == "" {
		return
	}
	if s.endSessions == nil {
		slog.Warn("a logout request arrived but no session store is wired to end it")
		return
	}
	if err := s.endSessions.Revoke(r.Context(), token); err != nil {
		slog.Error("failed to end a session on an RP-initiated logout", "error", err)
	}
}

// sessionBelongsTo is whether the browser's session is the account the hint
// names. No session is nothing to protect, so it passes; a session store that
// cannot say (the interface only asks it to revoke) passes too, which keeps a
// provider wired for tests honest about what it checked; a session that
// resolves to somebody else fails.
func (s *SSOProvider) sessionBelongsTo(r *http.Request, subject string) bool {
	if subject == "" {
		return false
	}
	token := auth.TokenFromRequest(r)
	if token == "" {
		return true
	}
	resolver, ok := s.endSessions.(interface {
		Resolve(ctx context.Context, token string) (auth.UserClaims, error)
	})
	if !ok {
		return true
	}
	claims, err := resolver.Resolve(r.Context(), token)
	if err != nil {
		return false
	}
	return claims.UserID == subject
}

// logoutClient works out which relying party is asking, whether the request
// proves it, and whom the proof names (the id_token's sub).
//
// client_id is taken at face value — naming a client is not a permission, and
// what the caller can do with the answer is bounded by that client's registered
// return addresses. An id_token_hint is only believed if it verifies against a
// key this provider published, and a believed one vouches for the request: only
// a relying party that was handed the token can present it. An unverifiable
// hint is ignored rather than refused — the request is then judged on what
// else it carries, and failing outright would strand the person on an error
// page. A hint that verifies but names a different client than client_id does
// not vouch for that client.
func (s *SSOProvider) logoutClient(ctx context.Context, clientID, idTokenHint string) (client *Client, vouched bool, subject string) {
	if idTokenHint != "" {
		claims, err := s.verifyOwnIDToken(ctx, idTokenHint)
		if err == nil && !hintFresh(claims, s.clock()) {
			err = errHintExpired
		}
		if err == nil {
			aud, _ := claims["aud"].(string)
			if clientID == "" {
				clientID = aud
			}
			vouched = aud != "" && aud == clientID
			subject, _ = claims["sub"].(string)
		} else {
			slog.Info("ignored an id_token_hint that did not verify", "error", err)
		}
	}
	if clientID == "" {
		return nil, false, ""
	}
	client, err := s.store.GetClient(ctx, clientID)
	if err != nil {
		return nil, vouched, subject
	}
	return client, vouched, subject
}

// logoutHintGrace is how long past its exp an id_token_hint still vouches for a
// logout. OIDC RP-Initiated Logout asks a provider to accept a hint whose exp
// has passed — a relying party logs out with the token it got at sign-in, an
// hour-long token — but not one of any age: a token leaked last week would
// otherwise end its owner's session from any page, for as long as its key is
// published. A day covers a session (auth's default lifetime is 12 hours).
const logoutHintGrace = 24 * time.Hour

var errHintExpired = errors.New("the id_token_hint expired too long ago")

// hintFresh reports whether a verified hint's exp is within logoutHintGrace.
func hintFresh(claims map[string]any, now time.Time) bool {
	exp, ok := claims["exp"].(float64)
	return ok && now.Before(time.Unix(int64(exp), 0).Add(logoutHintGrace))
}

// verifyOwnIDToken checks a compact RS256 JWS this provider signed and returns
// its claims. It is the only place the provider reads a JWT, so it is
// deliberately strict: RS256 only, kid required, signature checked before a
// single claim is looked at. Expiry is not enforced — a hint's job is to say
// who was signed in, and an id_token that has just expired still says it.
func (s *SSOProvider) verifyOwnIDToken(ctx context.Context, token string) (map[string]any, error) {
	_, claims, err := jwtverify.RS256(token, func(kid string) (*rsa.PublicKey, error) {
		keys, err := s.store.VerificationKeys(ctx)
		if err != nil {
			return nil, err
		}
		key, ok := keys[kid]
		if !ok {
			return nil, errUnknownKey
		}
		return key, nil
	})
	switch {
	case err == nil:
		return claims, nil
	case errors.Is(err, jwtverify.ErrAlgorithm), errors.Is(err, jwtverify.ErrNoKeyID):
		return nil, errUnsupportedAlgorithm
	case errors.Is(err, jwtverify.ErrSignature):
		return nil, errBadSignature
	case errors.Is(err, jwtverify.ErrNotJWS), errors.Is(err, jwtverify.ErrHeader),
		errors.Is(err, jwtverify.ErrSignatureEncoding), errors.Is(err, jwtverify.ErrClaims):
		return nil, errMalformedToken
	}
	return nil, err
}
