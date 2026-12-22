/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// An app's tab is an external app this platform frames instead of linking to.
// It needs to know who opened it without bouncing through /oauth2/auth: inside
// a frame this platform's session cookie is a third-party cookie, and the
// redirect dance would land on a sign-in page the frame cannot show. So the
// platform, which already knows who the person is, hands the frame an id_token
// for the app's client — the same token the code flow would end in, signed
// with the same keys, verifiable against the same JWKS.

// launchTokenTTL is how long a launch token is good for. It travels in a URL
// fragment and a postMessage, and the app is expected to trade it for a session
// of its own on arrival; anything longer is a bearer credential lying around.
const launchTokenTTL = 5 * time.Minute

var (
	// ErrConsentRequired means the person has not granted the client the
	// scopes the app asks for. The caller shows the consent and asks again
	// with approve set.
	ErrConsentRequired = errors.New("the person has not granted these scopes")
	// ErrLaunchRefused covers everything else that stops a launch: an
	// unknown or disabled client, a scope it did not register.
	ErrLaunchRefused = errors.New("this application cannot be opened")
)

// LaunchGrant is what a launch needs to show a consent screen or open the app.
type LaunchGrant struct {
	ClientName string
	Scopes     []string
}

// MintLaunchToken issues a short-lived id_token for clientID on behalf of the
// signed-in person, recording their consent first when approve is set.
//
// The caller has already decided the app is installed for this person — the
// install gate is the store's question, not the token's. What is decided here
// is everything /oauth2/auth would have decided: the client exists and is
// enabled, the scopes are ones it registered, and the person consented to them.
func (s *SSOProvider) MintLaunchToken(ctx context.Context, claims auth.UserClaims, clientID string,
	scopes []string, approve bool) (string, LaunchGrant, error) {

	// On the platform path, as parseConsentQuery reads it: a client belongs to
	// the workspace that registered it, and row-level security on the
	// caller's workspace hid every other workspace's.
	client, err := s.store.GetClient(nexus.WithoutWorkspace(ctx), clientID)
	if err != nil || client.Disabled {
		return "", LaunchGrant{}, ErrLaunchRefused
	}
	if !slices.Contains(scopes, "openid") {
		scopes = append([]string{"openid"}, scopes...)
	}
	for _, scope := range scopes {
		if !slices.Contains(client.Scopes, scope) {
			return "", LaunchGrant{}, ErrLaunchRefused
		}
	}
	grant := LaunchGrant{ClientName: client.ClientName, Scopes: scopes}

	personal, granted, err := s.store.Granted(ctx, claims.WorkspaceID, claims.UserID, clientID)
	if err != nil {
		return "", grant, err
	}
	if !isSubset(scopes, granted) {
		if !approve {
			return "", grant, ErrConsentRequired
		}
		if err := s.store.SaveConsent(ctx, claims.WorkspaceID, claims.UserID, clientID, union(personal, scopes)); err != nil {
			return "", grant, err
		}
		record(ctx, claims.WorkspaceID, "oauth2.consent_granted", map[string]any{"client_id": clientID, "scopes": scopes, "via": "launch"})
	}

	now := time.Now()
	token, err := s.mintIDTokenFor(ctx, client, claims.WorkspaceID, claims.UserID, scopes,
		generateRandomString(32), now, nil, launchTokenTTL)
	return token, grant, err
}

// packageTokenTTL is how long the token the proxy attaches to one forwarded
// request lives. It never reaches a browser; a minute covers a slow upload.
const packageTokenTTL = time.Minute

// MintPackageToken signs what the platform's proxy attaches to a request it
// forwards to a package app (docs/PACKAGES.md): an id_token whose audience is
// the app's id, verifiable against this issuer's JWKS by pkg/appsdk.
//
// No client and no consent screen: the caller has already decided the app is
// installed for this person, and an installation is the workspace's — or
// the person's — consent.
//
// ponytail: three lookups per request (slug, profile, roles); cache per
// person and app if proxied traffic makes them show.
func (s *SSOProvider) MintPackageToken(ctx context.Context, claims auth.UserClaims, appID string) (string, error) {
	key, err := s.signingKey(ctx)
	if err != nil {
		return "", err
	}
	token, err := s.idTokenClaims(ctx, &Client{ClientID: appID}, claims.WorkspaceID, claims.UserID,
		[]string{"openid", "profile", "email", "roles"}, "", time.Now(), nil, packageTokenTTL)
	if err != nil {
		return "", err
	}
	// Who e-ID proved the person to be. A compiled module reads it from
	// registry.own_eid_identity; a package cannot reach the platform's tables,
	// so it travels in the token. Absent for an account e-ID never proved.
	var reg, given, surname string
	err = s.store.db.QueryRow(ctx, `SELECT COALESCE(reg_number, ''), COALESCE(given_name, ''), COALESCE(surname, '')
		FROM registry.own_eid_identity($1::uuid) LIMIT 1`, claims.UserID).Scan(&reg, &given, &surname)
	switch {
	case err == nil && reg != "":
		token["eid_reg_number"] = strings.ToUpper(strings.TrimSpace(reg))
		token["eid_given_name"], token["eid_surname"] = given, surname
	case err != nil && !errors.Is(err, pgx.ErrNoRows):
		return "", err
	}
	return signJWT(key.KID, key.Private, token)
}
