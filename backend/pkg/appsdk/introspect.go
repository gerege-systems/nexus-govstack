/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package appsdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// EnvIntrospectURL overrides <issuer>/oauth2/introspect, like EnvJWKSURL.
const EnvIntrospectURL = "NEXUS_INTROSPECT_URL"

// ErrInactive is a token the platform does not vouch for: unknown, expired,
// revoked, or issued to another app.
var ErrInactive = errors.New("appsdk: the token is not active for this app")

var introspectHTTP = &http.Client{Timeout: 10 * time.Second}

// Introspect checks an access token the platform issued to this app — what
// the assistant calls an app's tools with (an external app's mcp_url) — and
// says whose it is. It asks the platform (RFC 7662) as the app's own public
// client, so a token issued to any other app answers inactive: a token for
// somebody's calendar cannot read their notes.
func (v *Verifier) Introspect(ctx context.Context, token string) (Caller, error) {
	endpoint := os.Getenv(EnvIntrospectURL)
	if endpoint == "" {
		endpoint = v.issuer + "/oauth2/introspect"
	}
	form := url.Values{"token": {token}, "client_id": {v.id}, "token_type_hint": {"access_token"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Caller{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := introspectHTTP.Do(req)
	if err != nil {
		return Caller{}, fmt.Errorf("appsdk: introspect: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return Caller{}, fmt.Errorf("appsdk: introspect answered %d", res.StatusCode)
	}
	var body struct {
		Active      bool   `json:"active"`
		ClientID    string `json:"client_id"`
		Sub         string `json:"sub"`
		WorkspaceID string `json:"workspace_id"`
		Scope       string `json:"scope"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		return Caller{}, fmt.Errorf("appsdk: introspect: %w", err)
	}
	if !body.Active || body.ClientID != v.id || body.Sub == "" || body.Sub == v.id {
		return Caller{}, ErrInactive
	}
	return Caller{UserID: body.Sub, WorkspaceID: body.WorkspaceID}, nil
}
