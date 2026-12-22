/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Signing in through a provider that speaks OAuth2 and not OpenID Connect.
 *
 * Facebook, X and GitHub issue no id_token. What proves who somebody is there
 * is an access token redeemed over TLS from the provider's own token endpoint,
 * spent at once on the provider's own profile endpoint — which is as strong as
 * a signed token for the one thing a sign-in needs, because this server, not
 * the browser, made both requests. Everything around it is the OIDC client's:
 * state, PKCE, the flow cookie and the callback's checks, so the one place the
 * two kinds differ is the exchange.
 */

package federation

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Provider is what a sign-in button needs from whoever answers it: where to
// send the browser, and who came back. *Client (OpenID Connect) and *OAuth2
// both are one; the callbacks are written against this and not either.
type Provider interface {
	BeginAuthorization(ctx context.Context) (*AuthorizationRequest, error)
	Exchange(ctx context.Context, code, codeVerifier, nonce string) (*Identity, error)
}

// OAuth2 is a provider with no id_token: a code is redeemed for an access
// token, and Profile turns that into an identity.
type OAuth2 struct {
	AuthURL, TokenURL string

	ClientID, ClientSecret string
	RedirectURI            string
	Scopes                 []string

	// BasicAuth sends the client's credentials as HTTP Basic rather than in
	// the form body. X requires it of a confidential client; Facebook and
	// GitHub document the body.
	BasicAuth bool

	// Profile reads who the access token belongs to. It is the provider's
	// half of the identity: an email it returns is trusted for matching only
	// when it also sets EmailVerified.
	Profile func(ctx context.Context, client *http.Client, accessToken string) (*Identity, error)

	HTTP *http.Client
}

// BeginAuthorization builds the authorization request with state and PKCE.
// There is no nonce: it binds an id_token to the request, and none comes back.
func (o *OAuth2) BeginAuthorization(_ context.Context) (*AuthorizationRequest, error) {
	target, err := url.Parse(o.AuthURL)
	if err != nil {
		return nil, fmt.Errorf("unparseable authorization endpoint: %w", err)
	}
	req := &AuthorizationRequest{State: randomToken(), CodeVerifier: randomToken() + randomToken()}
	challenge := sha256.Sum256([]byte(req.CodeVerifier))
	q := target.Query()
	q.Set("response_type", "code")
	q.Set("client_id", o.ClientID)
	q.Set("redirect_uri", o.RedirectURI)
	q.Set("scope", strings.Join(o.Scopes, " "))
	q.Set("state", req.State)
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(challenge[:]))
	q.Set("code_challenge_method", "S256")
	target.RawQuery = q.Encode()
	req.URL = target.String()
	return req, nil
}

// Exchange redeems the code and reads the profile behind the token. The nonce
// is ignored; see BeginAuthorization.
func (o *OAuth2) Exchange(ctx context.Context, code, codeVerifier, _ string) (*Identity, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {o.RedirectURI},
		"code_verifier": {codeVerifier},
		"client_id":     {o.ClientID},
	}
	if !o.BasicAuth {
		form.Set("client_secret", o.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// GitHub answers form-encoded unless asked for JSON.
	req.Header.Set("Accept", "application/json")
	if o.BasicAuth {
		req.SetBasicAuth(url.QueryEscape(o.ClientID), url.QueryEscape(o.ClientSecret))
	}

	res, err := o.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("reach the provider's token endpoint: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read the provider's answer: %w", err)
	}
	// Error is any: Facebook nests an object there where the RFC has a string,
	// and GitHub answers a refused code with 200 and an error beside no token.
	var tokens struct {
		AccessToken string `json:"access_token"`
		Error       any    `json:"error"`
		Description string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &tokens)
	if res.StatusCode != http.StatusOK || tokens.AccessToken == "" {
		if tokens.Error != nil {
			return nil, fmt.Errorf("the provider refused the code exchange: %v (%s)", tokens.Error, tokens.Description)
		}
		return nil, fmt.Errorf("the provider answered %d to the code exchange with no access token", res.StatusCode)
	}

	identity, err := o.Profile(ctx, o.client(), tokens.AccessToken)
	if err != nil {
		return nil, err
	}
	if identity.Subject == "" {
		return nil, errors.New("the provider's profile carries no id")
	}
	return identity, nil
}

func (o *OAuth2) client() *http.Client {
	if o.HTTP != nil {
		return o.HTTP
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// getJSON reads one of the provider's API answers with the access token.
func getJSON(ctx context.Context, client *http.Client, target, accessToken string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	// GitHub refuses a request without one.
	req.Header.Set("User-Agent", "Gerege-Nexus")
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("reach the provider's profile: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the provider answered %d for the profile", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out); err != nil {
		return fmt.Errorf("parse the provider's profile: %w", err)
	}
	return nil
}
