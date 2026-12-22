/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Peers: other OpenID Connect providers — another Gerege Nexus, typically —
 * offered as sign-in buttons beside Apple's and GitHub's.
 *
 * SSO_CLIENT_ISSUER names one provider and makes it *the* sign-in, which is the
 * right shape for a deployment that federates upward and the wrong one for a
 * product that several platforms send people to. contract.mn signs people in
 * through e-property.mn and is also an app installed on nexus.gerege.net; with
 * one issuer it could be one or the other. A peer is the second kind: a button
 * that says which account at that provider somebody holds, never who they are.
 * Every rule is the Socials': a first sign-in waits on e-ID, linking only to the
 * session that asked, and an identity is never moved off somebody else's
 * account.
 *
 * Configured from the environment rather than from /admin, because a peer is a
 * deployment's relationship with another deployment — set where the rest of
 * that relationship is (the client id the other side registered, its callback):
 *
 *	SSO_PEERS=nexus
 *	SSO_PEER_NEXUS_ISSUER=https://nexus.gerege.net
 *	SSO_PEER_NEXUS_CLIENT_ID=contract-mn
 *	SSO_PEER_NEXUS_CLIENT_SECRET=          (optional; a public client uses PKCE alone)
 *	SSO_PEER_NEXUS_NAME=Gerege Nexus       (optional; the button and the binding screen)
 *	SSO_PEER_NEXUS_SCOPES=openid profile   (optional)
 *
 * The callback to register at the provider is <this origin>/api/v1/auth/<key>/callback.
 */

package federation

import (
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
)

// peerKey is what a key may be: it becomes a route segment and a cookie name.
var peerKey = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// reservedKeys are the /auth/<segment> routes that are not providers' — a peer
// named after one would mount over it.
var reservedKeys = []string{"sso", "google", "bind", "embed", "eid", "passkey", "login", "logout"}

var peers = sync.OnceValue(func() []Social {
	list, errs := peersFromEnv(os.Getenv, config.SelfOrigin())
	for _, err := range errs {
		// The button stays away rather than failing under somebody's finger,
		// as a Social with broken keys does; the log says which variable.
		slog.Error("a sign-in peer is misconfigured and is not offered", "error", err)
	}
	return list
})

// Peers are the providers SSO_PEERS names, read once per process: a provider
// holds its discovery cache, and the environment does not change under it.
func Peers() []Social { return peers() }

// All are the sign-in buttons beside Google's: the Socials, then the peers.
func All() []Social { return append(slices.Clip(Socials), Peers()...) }

// peersFromEnv parses the peers out of getenv, skipping any that cannot work.
func peersFromEnv(getenv func(string) string, origin string) ([]Social, []error) {
	var list []Social
	var errs []error
	seen := map[string]bool{}
	for _, key := range strings.FieldsFunc(getenv("SSO_PEERS"), func(r rune) bool { return r == ',' || r == ' ' }) {
		key = strings.ToLower(key)
		prefix := "SSO_PEER_" + strings.ToUpper(strings.ReplaceAll(key, "-", "_"))
		switch {
		case !peerKey.MatchString(key):
			errs = append(errs, fmt.Errorf("SSO_PEERS: %q is not a key (lower-case letters, digits, '-')", key))
			continue
		case seen[key] || slices.Contains(reservedKeys, key) || slices.ContainsFunc(Socials, func(s Social) bool { return s.Key == key }):
			errs = append(errs, fmt.Errorf("SSO_PEERS: %q is taken", key))
			continue
		}
		seen[key] = true

		s := Social{Key: key, Peer: true}
		cfg := Config{
			EnvPrefix:    prefix,
			EnvClientID:  prefix + "_CLIENT_ID",
			Issuer:       trimSlash(getenv(prefix + "_ISSUER")),
			ProviderName: strings.TrimSpace(getenv(prefix + "_NAME")),
			ClientID:     strings.TrimSpace(getenv(prefix + "_CLIENT_ID")),
			ClientSecret: strings.TrimSpace(getenv(prefix + "_CLIENT_SECRET")),
			Scopes:       strings.Fields(getenv(prefix + "_SCOPES")),
			RedirectURI:  origin + s.CallbackPath(),
		}
		if cfg.Issuer == "" {
			errs = append(errs, fmt.Errorf("%s_ISSUER is required for the peer %q", prefix, key))
			continue
		}
		if len(cfg.Scopes) == 0 {
			cfg.Scopes = []string{"openid", "profile", "email"}
		}
		if !slices.Contains(cfg.Scopes, "openid") {
			cfg.Scopes = append([]string{"openid"}, cfg.Scopes...)
		}
		if origin == "" {
			cfg.RedirectURI = ""
		}
		if err := cfg.Validate(); err != nil {
			errs = append(errs, err)
			continue
		}
		s.Name, s.Issuer, s.peer = cfg.DisplayName(), cfg.Issuer, New(cfg)
		list = append(list, s)
	}
	return list, errs
}
