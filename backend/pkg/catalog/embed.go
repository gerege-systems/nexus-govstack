/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package catalog

import (
	"fmt"
	"net"
	"net/url"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// ValidateEmbedOrigin refuses an app's tab (external, embed "iframe") whose
// launch URL is on one of the deployment's own sites.
//
// The shell frames an app's tab with allow-scripts and allow-same-origin
// (docs/APPS.md). On the shell's own origin that pair lets the page lift
// its own sandbox and reach the shell; on a sibling host it is same-site with
// the person's session. own are the deployment's origins or hosts as it is
// configured. One catalogue serves many deployments, and a launch URL foreign
// to one is another's own, so each deployment asks this for itself rather than
// ValidateManifest asking it of the catalogue.
func ValidateEmbedOrigin(m Manifest, own []string) error {
	if !m.IsExternal() || m.External == nil || m.External.Embed != "iframe" {
		return nil
	}
	launch, err := url.Parse(m.External.LaunchURL)
	if err != nil || launch.Hostname() == "" {
		return fmt.Errorf("external app %s has no launch host to frame", m.ID)
	}
	for _, origin := range own {
		if host := hostOf(origin); host != "" && SameSite(launch.Hostname(), host) {
			return fmt.Errorf("external app %s: launch_url host %s is on this deployment's own site (%s)", m.ID, launch.Hostname(), host)
		}
	}
	return nil
}

// SameSite reports whether two hosts are one site as a browser counts it: the
// same registrable domain by the public suffix list, or — for an IP address,
// or a name the list cannot place, such as localhost — the same host.
func SameSite(a, b string) bool {
	a, b = normaliseHost(a), normaliseHost(b)
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if net.ParseIP(a) != nil || net.ParseIP(b) != nil {
		return false
	}
	siteA, errA := publicsuffix.EffectiveTLDPlusOne(a)
	siteB, errB := publicsuffix.EffectiveTLDPlusOne(b)
	return errA == nil && errB == nil && siteA == siteB
}

func normaliseHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}

// hostOf is the host of an origin ("https://nexus.example:8443") or of a bare
// host, with or without a port ("admin.nexus.example", "nexus.example:443").
func hostOf(s string) string {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		return u.Hostname()
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		return host
	}
	return s
}
