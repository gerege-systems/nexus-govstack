/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package me

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
)

// Signing in to a connector the way MCP's authorisation spec has a client do
// it, so any provider that follows it works without a line of its own:
//
//  1. the MCP address, asked without a token, names its protected-resource
//     metadata (RFC 9728) — or the well-known address is tried;
//  2. that names the authorisation server, whose metadata (RFC 8414) names
//     the authorize, token and registration endpoints;
//  3. Nexus registers itself as a client there (RFC 7591), with the
//     deployment's /connectors/callback as its return address;
//  4. the person signs in with PKCE (S256); the code comes back to that page,
//     which hands it here, and the tokens are kept sealed.
//
// A provider that does not offer registration cannot be signed in to this way;
// the person can still add its address with a token as their own connector.

func allowedOrigins() string {
	return strings.Join([]string{os.Getenv("ALLOWED_ORIGINS"), config.WebOrigin()}, ",")
}

type serverMeta struct {
	Authorize    string   `json:"authorization_endpoint"`
	Token        string   `json:"token_endpoint"`
	Registration string   `json:"registration_endpoint"`
	Scopes       []string `json:"scopes_supported"`
}

var resourceMetadataParam = regexp.MustCompile(`resource_metadata="([^"]+)"`)

// connectorStateTTL bounds how long a started sign-in can be finished. The
// workspace's connectors keep an expires_at beside their state
// (integration.oauthStateTTL); this table has no such column, so the state
// carries the moment it was issued and is read back from the stored value.
const connectorStateTTL = 15 * time.Minute

// errInsecureEndpoint refuses an address the code, the verifier or a token
// would cross in the clear.
var errInsecureEndpoint = errors.New("it names an address that is not https")

// newState is a sign-in's state: the second it was issued, then the random
// part that makes it unguessable. Only a state equal to the stored one is ever
// accepted, so the stamp read from it is the one this server wrote.
func newState(issued time.Time) string {
	return strconv.FormatInt(issued.Unix(), 36) + "." + randomToken(24)
}

// stateLive reports whether a state was issued within connectorStateTTL of
// now. A state without a readable stamp — one issued before states carried
// one — is not live: the person starts the sign-in again.
func stateLive(state string, now time.Time) bool {
	stamp, random, found := strings.Cut(state, ".")
	if !found || random == "" {
		return false
	}
	seconds, err := strconv.ParseInt(stamp, 36, 64)
	if err != nil {
		return false
	}
	// No lower bound: a stamp a moment ahead is another replica's clock, and
	// the stored state is this server's own in any case.
	return now.Sub(time.Unix(seconds, 0)) <= connectorStateTTL
}

// secureEndpoint reports whether an address a provider named may be called or
// sent the person to: https, with a host and no credentials in it. Plain http
// is left to a developer's machine and a test run, as for the e-ID callback.
func secureEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || len(raw) > 500 {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && !config.IsProduction()
}

func getJSON(ctx context.Context, address string, into any) error {
	if !secureEndpoint(address) {
		return errInsecureEndpoint
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	res, err := mcpHTTP.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", address, res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(into)
}

// discover finds the authorisation server behind an MCP address.
func discover(ctx context.Context, mcpURL string) (serverMeta, []string, error) {
	var meta serverMeta
	u, err := url.Parse(mcpURL)
	if err != nil {
		return meta, nil, err
	}
	// 1. What the server itself says, on an unauthorised call.
	var candidates []string
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, mcpURL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if res, err := mcpHTTP.Do(req); err == nil {
		_ = res.Body.Close()
		if m := resourceMetadataParam.FindStringSubmatch(res.Header.Get("WWW-Authenticate")); m != nil {
			candidates = append(candidates, m[1])
		}
	}
	origin := u.Scheme + "://" + u.Host
	path := strings.TrimSuffix(u.Path, "/")
	candidates = append(candidates, origin+"/.well-known/oauth-protected-resource"+path, origin+"/.well-known/oauth-protected-resource")
	var resource struct {
		Servers []string `json:"authorization_servers"`
		Scopes  []string `json:"scopes_supported"`
	}
	for _, candidate := range candidates {
		if getJSON(ctx, candidate, &resource) == nil && len(resource.Servers) > 0 {
			break
		}
	}
	// A server without resource metadata is its own authorisation server.
	issuer := origin
	if len(resource.Servers) > 0 {
		issuer = strings.TrimSuffix(resource.Servers[0], "/")
	}
	iu, err := url.Parse(issuer)
	if err != nil {
		return meta, nil, err
	}
	base, ipath := iu.Scheme+"://"+iu.Host, strings.TrimSuffix(iu.Path, "/")
	for _, candidate := range []string{
		base + "/.well-known/oauth-authorization-server" + ipath,
		base + "/.well-known/openid-configuration" + ipath,
		issuer + "/.well-known/openid-configuration",
	} {
		if getJSON(ctx, candidate, &meta) == nil && meta.Authorize != "" && meta.Token != "" {
			// The person's browser is sent to the first and the code and the
			// tokens to the second; register and exchange check their own.
			if !secureEndpoint(meta.Authorize) || !secureEndpoint(meta.Token) {
				return meta, nil, errInsecureEndpoint
			}
			scopes := resource.Scopes
			if len(scopes) == 0 {
				scopes = meta.Scopes
			}
			return meta, scopes, nil
		}
	}
	return meta, nil, errors.New("it publishes no OAuth metadata")
}

// register makes Nexus a client of the authorisation server (RFC 7591).
func register(ctx context.Context, endpoint, redirect string) (string, string, error) {
	if !secureEndpoint(endpoint) {
		return "", "", errInsecureEndpoint
	}
	body, _ := json.Marshal(map[string]any{
		"client_name":                config.BrandName(),
		"redirect_uris":              []string{redirect},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := mcpHTTP.Do(req)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = res.Body.Close() }()
	var out struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	if res.StatusCode >= 300 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out) != nil || out.ClientID == "" {
		return "", "", fmt.Errorf("registration answered %d", res.StatusCode)
	}
	return out.ClientID, out.ClientSecret, nil
}

func challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// startOAuth prepares a sign-in and answers where to send the person.
func (s *Store) startOAuth(ctx context.Context, userID string, d ConnectorDef, redirect string) (string, error) {
	if !security.EncryptionConfigured() {
		return "", errors.New("this deployment cannot keep tokens: INTEGRATION_ENCRYPTION_KEY is not set")
	}
	meta, scopes, err := discover(ctx, d.URL)
	if err != nil {
		return "", err
	}
	if meta.Registration == "" {
		return "", errors.New("it does not let an app register itself; add its address with a token instead")
	}
	clientID, clientSecret, err := register(ctx, meta.Registration, redirect)
	if err != nil {
		return "", err
	}
	state, verifier := newState(time.Now()), randomToken(48)
	sealedVerifier, err := security.Seal([]byte(verifier))
	if err != nil {
		return "", err
	}
	var sealedSecret []byte
	if clientSecret != "" {
		if sealedSecret, err = security.Seal([]byte(clientSecret)); err != nil {
			return "", err
		}
	}
	if _, err := s.db.Exec(ctx,
		`INSERT INTO registry.user_connectors (user_id, catalog, name, url, client_id, client_secret, token_endpoint, oauth_state, oauth_verifier, redirect_uri)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		 ON CONFLICT (user_id, catalog) DO UPDATE SET client_id = excluded.client_id, client_secret = excluded.client_secret,
		     token_endpoint = excluded.token_endpoint, oauth_state = excluded.oauth_state,
		     oauth_verifier = excluded.oauth_verifier, redirect_uri = excluded.redirect_uri, url = excluded.url`,
		userID, d.Key, d.Name, d.URL, clientID, sealedSecret, meta.Token, state, sealedVerifier, redirect); err != nil {
		return "", err
	}
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirect},
		"state":                 {state},
		"code_challenge":        {challenge(verifier)},
		"code_challenge_method": {"S256"},
		"resource":              {d.URL},
	}
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	sep := "?"
	if strings.Contains(meta.Authorize, "?") {
		sep = "&"
	}
	return meta.Authorize + sep + q.Encode(), nil
}

type tokenAnswer struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	Expires int    `json:"expires_in"`
}

func exchange(ctx context.Context, endpoint string, form url.Values) (tokenAnswer, error) {
	var out tokenAnswer
	// Checked here as well as at discovery: a refresh uses the address kept
	// when the connector was signed in to, which may be older than the rule.
	if !secureEndpoint(endpoint) {
		return out, errInsecureEndpoint
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := mcpHTTP.Do(req)
	if err != nil {
		return out, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode >= 300 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out) != nil || out.Access == "" {
		return out, fmt.Errorf("the token endpoint answered %d", res.StatusCode)
	}
	return out, nil
}

// keep seals and stores tokens.
func (s *Store) keepTokens(ctx context.Context, id string, t tokenAnswer, previousRefresh []byte) error {
	access, err := security.Seal([]byte(t.Access))
	if err != nil {
		return err
	}
	refresh := previousRefresh
	if t.Refresh != "" {
		if refresh, err = security.Seal([]byte(t.Refresh)); err != nil {
			return err
		}
	}
	var expires *time.Time
	if t.Expires > 0 {
		at := time.Now().Add(time.Duration(t.Expires) * time.Second)
		expires = &at
	}
	_, err = s.db.Exec(ctx,
		`UPDATE registry.user_connectors SET token = $2, refresh_token = $3, token_expires_at = $4,
		        oauth_state = NULL, oauth_verifier = NULL, enabled = true
		  WHERE id = $1`, id, access, refresh, expires)
	return err
}

// finishOAuth trades the code for tokens; it answers the connector's name.
// A state older than connectorStateTTL is no sign-in at all (pgx.ErrNoRows,
// as for one never issued), and what was kept for it is dropped.
func (s *Store) finishOAuth(ctx context.Context, userID, state, code string) (string, error) {
	if !stateLive(state, time.Now()) {
		// The answer is the same whether or not the cleanup worked — the
		// sign-in is over either way — and a database error must not become
		// the caller's message, so a failure here is for the log.
		if _, err := s.db.Exec(ctx,
			`UPDATE registry.user_connectors SET oauth_state = NULL, oauth_verifier = NULL
			  WHERE user_id = $1 AND oauth_state = $2`, userID, state); err != nil {
			slog.Warn("could not drop an expired connector sign-in", "error", err)
		}
		return "", pgx.ErrNoRows
	}
	var id, name, resource, clientID, endpoint, redirect string
	var verifier, secret []byte
	if err := s.db.QueryRow(ctx,
		`SELECT id::text, name, url, client_id, token_endpoint, redirect_uri, oauth_verifier, client_secret
		   FROM registry.user_connectors WHERE user_id = $1 AND oauth_state = $2`, userID, state).
		Scan(&id, &name, &resource, &clientID, &endpoint, &redirect, &verifier, &secret); err != nil {
		return "", err
	}
	plainVerifier, err := security.Open(verifier)
	if err != nil {
		return "", err
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirect},
		"client_id":     {clientID},
		"code_verifier": {string(plainVerifier)},
		"resource":      {resource},
	}
	if len(secret) > 0 {
		plain, err := security.Open(secret)
		if err != nil {
			return "", err
		}
		form.Set("client_secret", string(plain))
	}
	answer, err := exchange(ctx, endpoint, form)
	if err != nil {
		return "", err
	}
	return name, s.keepTokens(ctx, id, answer, nil)
}

// accessToken is the token to call with, refreshed first when it has run out.
func (s *Store) accessToken(ctx context.Context, userID string, c connectorRow) (string, error) {
	if len(c.token) == 0 {
		return "", nil
	}
	if c.expires != nil && time.Until(*c.expires) < time.Minute && len(c.refresh) > 0 && c.tokenEndpoint != "" {
		refresh, err := security.Open(c.refresh)
		if err != nil {
			return "", err
		}
		form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {string(refresh)}, "client_id": {c.clientID}, "resource": {c.address}}
		if len(c.clientSecret) > 0 {
			if plain, err := security.Open(c.clientSecret); err == nil {
				form.Set("client_secret", string(plain))
			}
		}
		answer, err := exchange(ctx, c.tokenEndpoint, form)
		if err != nil {
			return "", fmt.Errorf("refresh %s: %w", c.name, err)
		}
		if err := s.keepTokens(ctx, c.id, answer, c.refresh); err != nil {
			return "", err
		}
		return answer.Access, nil
	}
	plain, err := security.Open(c.token)
	return string(plain), err
}
