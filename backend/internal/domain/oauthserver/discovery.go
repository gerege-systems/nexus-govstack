/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"log/slog"
	"net/http"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

// HandleOIDCDiscovery advertises exactly what is implemented.
//
// The earlier document listed an empty response_types_supported and only
// client_credentials, which told conformant clients that interactive sign-in
// was impossible. It is now implemented, so it is now advertised.
//
// The same rule takes registration_endpoint out while an operator has closed
// dynamic registration (registrationOpen): the field is optional (RFC 8414
// §2), and an assistant that reads no endpoint says it cannot connect rather
// than registering into a refusal.
func (s *SSOProvider) HandleOIDCDiscovery(w http.ResponseWriter, r *http.Request) {
	doc := map[string]any{
		"issuer":                                s.issuer,
		"authorization_endpoint":                s.issuer + "/oauth2/auth",
		"token_endpoint":                        s.issuer + "/oauth2/token",
		"userinfo_endpoint":                     s.issuer + "/oauth2/userinfo",
		"jwks_uri":                              s.issuer + "/.well-known/jwks.json",
		"introspection_endpoint":                s.issuer + "/oauth2/introspect",
		"revocation_endpoint":                   s.issuer + "/oauth2/revoke",
		"end_session_endpoint":                  s.issuer + "/oauth2/logout",
		"registration_endpoint":                 s.issuer + "/oauth2/register",
		"response_types_supported":              []string{"code"},
		"response_modes_supported":              []string{"query"},
		"grant_types_supported":                 SupportedGrantTypes,
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post", "none"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"scopes_supported":                      scopeNames(),
		"claims_supported": []string{
			"iss", "sub", "aud", "exp", "iat", "nonce", "auth_time",
			"email", "email_verified", "name", "workspace_id", "workspace_slug",
			// The citizen's number in the Gerege register, for an account that
			// signed in with e-ID. Advertised so a relying party can discover it
			// rather than finding it by accident in a token.
			"ge_id",
			"phone_number", "phone_number_verified",
		},
		// No service_documentation: the developer site is on its own host
		// (DEVELOPER_HOST), which the API does not know, and the old
		// issuer + "/developer/apps" pointed at a page that does not exist.
	}
	if !registrationOpen() {
		delete(doc, "registration_endpoint")
	}
	httpx.JSON(w, http.StatusOK, doc)
}

// HandleJWKS publishes the public halves of the id_token signing keys.
func (s *SSOProvider) HandleJWKS(w http.ResponseWriter, r *http.Request) {
	keys, err := s.store.PublicKeys(r.Context())
	if err != nil {
		slog.Error("failed to load JWKS", "error", err)
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"keys": []any{}})
		return
	}
	// Ensure a key exists even on a provider that has not signed anything yet,
	// so a client integrating against us never fetches an empty set.
	if len(keys) == 0 {
		if _, err := s.signingKey(r.Context()); err == nil {
			keys, _ = s.store.PublicKeys(r.Context())
		}
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	httpx.JSON(w, http.StatusOK, map[string]any{"keys": keys})
}
