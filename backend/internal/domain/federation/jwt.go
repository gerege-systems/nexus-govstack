/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * id_token verification (OpenID Connect Core 1.0 §3.1.3.7).
 *
 * Hand-rolled, and deliberately narrow, for the same reason the provider's
 * signing is: this is the side of JWT where the sharp edges live — alg
 * confusion, "none", key substitution — and every one of them is a decision
 * about what to *accept*. One algorithm, one key source, every claim checked
 * before the token is believed, is a hundred lines that can be read in full.
 */

package federation

import (
	"context"
	"crypto/rsa"
	"crypto/subtle"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/jwtverify"
)

// clockSkew is how far ahead of us a provider's clock may be before its freshly
// minted token looks like it comes from the future.
const clockSkew = 2 * time.Minute

// verifyIDToken checks a compact RS256 JWS against the provider's published
// keys and every claim OpenID Connect requires a client to check.
func (c *Client) verifyIDToken(ctx context.Context, meta *Metadata, token, nonce string) (map[string]any, error) {
	header, claims, err := jwtverify.RS256(token, func(kid string) (*rsa.PublicKey, error) {
		return c.keys.Key(ctx, meta.JWKSURI, kid)
	})
	// Nothing here reaches a client — the callers log it and answer with a
	// code — so jwtverify's own sentinels (or the key lookup's error) say what
	// failed. The algorithm is spelled out because the sentinel cannot name it.
	switch {
	case errors.Is(err, jwtverify.ErrAlgorithm):
		return nil, fmt.Errorf("the id_token is signed with %q; this client accepts only RS256", header.Alg)
	case err != nil:
		return nil, fmt.Errorf("verify the id_token: %w", err)
	}

	// Issuer. The signature proves the token came from a holder of that key;
	// this proves the key's owner meant to be the provider we asked.
	if strings.TrimRight(stringClaim(claims, "iss"), "/") != strings.TrimRight(meta.Issuer, "/") {
		return nil, fmt.Errorf("the id_token was issued by %q, not %q", stringClaim(claims, "iss"), meta.Issuer)
	}

	// Audience. A token minted for another client of the same provider is a
	// valid token and still not ours; accepting one is how a hostile relying
	// party replays somebody else's identity into this deployment.
	if !audienceContains(claims["aud"], c.cfg.ClientID) {
		return nil, errors.New("the id_token was not issued for this client")
	}
	// azp names which client a multi-audience token was actually for.
	if azp := stringClaim(claims, "azp"); azp != "" && azp != c.cfg.ClientID && !slices.Contains(c.cfg.AuthorizedParties, azp) {
		return nil, errors.New("the id_token is authorised for a different client")
	}

	now := time.Now()
	expiry, ok := timeClaim(claims, "exp")
	if !ok {
		return nil, errors.New("the id_token carries no expiry")
	}
	if now.After(expiry.Add(clockSkew)) {
		return nil, errors.New("the id_token has expired")
	}
	if issued, ok := timeClaim(claims, "iat"); ok && issued.After(now.Add(clockSkew)) {
		return nil, errors.New("the id_token was issued in the future")
	}

	// Nonce. This is what ties the token to the authorization request this
	// deployment started, and it is the whole defence against a code or token
	// captured from one sign-in being replayed into another.
	returned := stringClaim(claims, "nonce")
	if nonce != "" && subtle.ConstantTimeCompare([]byte(returned), []byte(nonce)) != 1 {
		return nil, errors.New("the id_token answers a different sign-in request")
	}

	return claims, nil
}

// audienceContains handles both shapes the aud claim is allowed to take: a
// single string, or an array of them.
func audienceContains(aud any, clientID string) bool {
	switch value := aud.(type) {
	case string:
		return value == clientID
	case []any:
		for _, entry := range value {
			if text, ok := entry.(string); ok && text == clientID {
				return true
			}
		}
	}
	return false
}

// timeClaim reads a NumericDate. JSON numbers arrive as float64, which is exact
// for every second-precision timestamp any of these claims will ever hold.
func timeClaim(claims map[string]any, name string) (time.Time, bool) {
	seconds, ok := claims[name].(float64)
	if !ok {
		return time.Time{}, false
	}
	return time.Unix(int64(seconds), 0), true
}

// VerifyIDToken checks an id_token this deployment did not ask for: one a host
// platform hands over when it opens this one inside itself (identity/embed.go).
// Every check of the code flow applies except the nonce, which only a request
// this deployment started could carry.
func (c *Client) VerifyIDToken(ctx context.Context, token string) (map[string]any, error) {
	meta, err := c.discovery.get(ctx)
	if err != nil {
		return nil, err
	}
	return c.verifyIDToken(ctx, meta, token, "")
}

// logoutEvent is what makes a token of the provider's a logout token.
const logoutEvent = "http://schemas.openid.net/event/backchannel-logout"

// VerifyLogoutToken checks the token with which the provider says that somebody
// signed out there, and gives the sid of the session that ended. A token
// without one names every session of a person, which Gerege Nexus does not take:
// it asks for sid when it is registered.
func (c *Client) VerifyLogoutToken(ctx context.Context, token string) (string, error) {
	claims, err := c.VerifyIDToken(ctx, token)
	if err != nil {
		return "", err
	}
	// An id_token has a nonce and no events: neither passes for the other.
	events, _ := claims["events"].(map[string]any)
	if _, ok := events[logoutEvent].(map[string]any); !ok {
		return "", errors.New("the token does not say that somebody signed out")
	}
	if _, has := claims["nonce"]; has {
		return "", errors.New("a logout token carries no nonce")
	}
	sid := stringClaim(claims, "sid")
	if sid == "" {
		return "", errors.New("the logout token names no session")
	}
	return sid, nil
}
