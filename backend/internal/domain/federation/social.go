/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The sign-in buttons beside Google's: Apple, Facebook, X and GitHub.
 *
 * Each is one entry here, and what it means is the same as Google: a button on
 * this platform's own screen that says which account at that provider somebody
 * holds, never who they are. A first sign-in still waits on e-ID; see the
 * identity package. Their credentials are read from /admin on every
 * request, so turning one on is the switch and its keys — no restart.
 */

package federation

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/credentials"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
)

// Social is one sign-in button that is not Google.
type Social struct {
	// Key names it everywhere this platform does: the route segment
	// (/auth/<key>/…), the session's auth_method and the audit code.
	Key  string
	Name string
	// Issuer is what registry.user_sso_identities keys its accounts under,
	// beside Google's https://accounts.google.com.
	Issuer string
	// Setting is the switch in /admin.
	Setting string
	// Credentials all have to be set for the button to be offered.
	Credentials []string
	// FormPost says the provider returns with a POST (Apple).
	FormPost bool
	// Peer says the entry came from SSO_PEERS (peer.go): no switch in /admin,
	// no credentials, a provider built once from the environment.
	Peer bool
	peer Provider

	// Build makes the provider from the credentials' values, in order, and the
	// callback this deployment registered there.
	Build func(values []string, redirectURI string) (Provider, error)
}

// Socials are the buttons, in the order the sign-in screen shows them.
var Socials = []Social{
	{Key: "apple", Name: "Apple", Issuer: AppleIssuer, Setting: settings.AppleLogin, FormPost: true,
		Credentials: []string{credentials.AppleClientID, credentials.AppleTeamID, credentials.AppleKeyID, credentials.ApplePrivateKey},
		Build:       newApple},
	{Key: "facebook", Name: "Facebook", Issuer: "facebook", Setting: settings.FacebookLogin,
		Credentials: []string{credentials.FacebookClientID, credentials.FacebookClientSecret},
		Build:       newFacebook},
	{Key: "x", Name: "X", Issuer: "x", Setting: settings.XLogin,
		Credentials: []string{credentials.XClientID, credentials.XClientSecret},
		Build:       newX},
	{Key: "github", Name: "GitHub", Issuer: "github", Setting: settings.GitHubLogin,
		Credentials: []string{credentials.GitHubClientID, credentials.GitHubClientSecret},
		Build:       newGitHub},
}

// Flow is the cookie this provider's sign-in parks in, confined to its routes.
func (s Social) Flow() CookieSpec {
	return CookieSpec{Name: s.Key + "_flow", Path: "/api/v1/auth/" + s.Key}
}

// CallbackPath is where the provider returns the browser — the address an
// operator registers there, after this deployment's origin.
func (s Social) CallbackPath() string { return "/api/v1/auth/" + s.Key + "/callback" }

// Provider builds the provider from the stored credentials (/admin) as they are now.
// Nil, with no error, when any of them is unset: the button is not offered.
// The switch is the caller's to check.
func (s Social) Provider() (Provider, error) {
	if s.Peer {
		return s.peer, nil
	}
	values := make([]string, len(s.Credentials))
	for i, name := range s.Credentials {
		if values[i] = strings.TrimSpace(credentials.Get(name)); values[i] == "" {
			return nil, nil
		}
	}
	return s.Build(values, config.SelfOrigin()+s.CallbackPath())
}

// The providers' endpoints. Variables so the tests can point them at a stub.
var (
	facebookAuthURL = "https://www.facebook.com/v19.0/dialog/oauth"
	// #nosec G101 -- a public endpoint URL, not a credential.
	facebookTokenURL = "https://graph.facebook.com/v19.0/oauth/access_token"
	facebookGraphURL = "https://graph.facebook.com/v19.0"

	xAuthURL = "https://x.com/i/oauth2/authorize"
	// #nosec G101 -- a public endpoint URL, not a credential.
	xTokenURL = "https://api.x.com/2/oauth2/token"
	xAPIURL   = "https://api.x.com/2"

	githubAuthURL = "https://github.com/login/oauth/authorize"
	// #nosec G101 -- a public endpoint URL, not a credential.
	githubTokenURL = "https://github.com/login/oauth/access_token"
	githubAPIURL   = "https://api.github.com"
)

// newFacebook: the profile's email is whatever the person put on Facebook, and
// Facebook says nothing about having verified it, so it is never trusted.
func newFacebook(values []string, redirectURI string) (Provider, error) {
	clientID, secret := values[0], values[1]
	return &OAuth2{
		AuthURL: facebookAuthURL, TokenURL: facebookTokenURL,
		ClientID: clientID, ClientSecret: secret, RedirectURI: redirectURI,
		Scopes: []string{"public_profile", "email"},
		Profile: func(ctx context.Context, client *http.Client, accessToken string) (*Identity, error) {
			// appsecret_proof ties the call to this app's secret, which an app
			// with "Require App Secret" on insists on and any other accepts.
			mac := hmac.New(sha256.New, []byte(secret))
			mac.Write([]byte(accessToken))
			target := facebookGraphURL + "/me?" + url.Values{
				"fields":          {"id,name,email"},
				"appsecret_proof": {hex.EncodeToString(mac.Sum(nil))},
			}.Encode()
			var me map[string]any
			if err := getJSON(ctx, client, target, accessToken, &me); err != nil {
				return nil, err
			}
			return &Identity{Subject: stringClaim(me, "id"), Name: stringClaim(me, "name"),
				Email: stringClaim(me, "email"), Claims: me}, nil
		},
	}, nil
}

// newX: X gives no email at all on these scopes, only an id, a name and a
// handle.
func newX(values []string, redirectURI string) (Provider, error) {
	return &OAuth2{
		AuthURL: xAuthURL, TokenURL: xTokenURL,
		ClientID: values[0], ClientSecret: values[1], RedirectURI: redirectURI,
		// users.read is refused without tweet.read beside it.
		Scopes:    []string{"users.read", "tweet.read"},
		BasicAuth: true,
		Profile: func(ctx context.Context, client *http.Client, accessToken string) (*Identity, error) {
			var me struct {
				Data map[string]any `json:"data"`
			}
			if err := getJSON(ctx, client, xAPIURL+"/users/me", accessToken, &me); err != nil {
				return nil, err
			}
			name := stringClaim(me.Data, "name")
			if name == "" {
				name = stringClaim(me.Data, "username")
			}
			return &Identity{Subject: stringClaim(me.Data, "id"), Name: name, Claims: me.Data}, nil
		},
	}, nil
}

// newGitHub: the email is the account's primary one and only when GitHub has
// verified it. The profile's public email is a field anybody can type into.
func newGitHub(values []string, redirectURI string) (Provider, error) {
	return &OAuth2{
		AuthURL: githubAuthURL, TokenURL: githubTokenURL,
		ClientID: values[0], ClientSecret: values[1], RedirectURI: redirectURI,
		Scopes: []string{"read:user", "user:email"},
		Profile: func(ctx context.Context, client *http.Client, accessToken string) (*Identity, error) {
			var user map[string]any
			if err := getJSON(ctx, client, githubAPIURL+"/user", accessToken, &user); err != nil {
				return nil, err
			}
			identity := &Identity{Name: stringClaim(user, "name"), Claims: user}
			if id, ok := user["id"].(float64); ok && id > 0 {
				identity.Subject = strconv.FormatInt(int64(id), 10)
			}
			if identity.Name == "" {
				identity.Name = stringClaim(user, "login")
			}
			var emails []struct {
				Email    string `json:"email"`
				Primary  bool   `json:"primary"`
				Verified bool   `json:"verified"`
			}
			// Best effort: without the list the sign-in still names an account,
			// it just carries no address.
			if getJSON(ctx, client, githubAPIURL+"/user/emails", accessToken, &emails) == nil {
				for _, e := range emails {
					if e.Primary && e.Verified {
						identity.Email, identity.EmailVerified = strings.TrimSpace(e.Email), true
					}
				}
			}
			user["email"], user["email_verified"] = identity.Email, identity.EmailVerified
			return identity, nil
		},
	}, nil
}
