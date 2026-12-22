/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"errors"
	"net/url"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
)

// ValidateRedirectURI enforces both transport security and the operator's host
// allowlist. settings.OAuthRedirectHosts (OAUTH_REDIRECT_HOSTS, or what an
// administrator set) is a comma-separated list of exact hostnames;
// subdomains do not inherit trust. Local loopback callbacks remain available
// for installed development clients.
//
// Unchanged from where it used to live at the top of oauthserver.go; it moved
// here when that file became the authorization server rather than a client map.
// It is the deployment-wide floor, applied on top of the per-client exact match
// that sso_clients.validateRedirectURI enforces at registration and
// HandleAuthorize enforces again on every request.
func ValidateRedirectURI(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("invalid redirect URI")
	}
	host := strings.ToLower(u.Hostname())
	loopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if u.Scheme != "https" && (u.Scheme != "http" || !loopback) {
		return errors.New("redirect URI must use HTTPS")
	}
	if loopback {
		return nil
	}
	for _, candidate := range strings.Split(settings.Get(settings.OAuthRedirectHosts), ",") {
		if strings.EqualFold(strings.TrimSpace(candidate), host) {
			return nil
		}
	}
	return errors.New("redirect URI host is not allowed")
}
