/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package catalog_test

import (
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// An app's tab is framed only from a site that is not the deployment's own.
func TestATabOnTheDeploymentsOwnSiteIsNotFramed(t *testing.T) {
	own := []string{"https://nexus.gerege.mn", "http://localhost:3000", "admin.nexus.gerege.mn", "", "10.0.0.5:8080"}
	tabbed := func(launch, embed string) catalog.Manifest {
		m := aManifest()
		m.Type = catalog.TypeExternal
		m.External = &catalog.ExternalSpec{LaunchURL: launch, Embed: embed}
		return m
	}
	for launch, refused := range map[string]bool{
		"https://nexus.gerege.mn/apps/x":       true,  // the shell's own origin
		"https://nexus.gerege.mn:8443/x":       true,  // same host, another port: the same site
		"https://loyalty.gerege.mn/nexus":      true,  // a sibling: same-site with the session
		"https://gerege.mn/":                   true,  // the registrable domain itself
		"https://x.admin.nexus.gerege.mn/":     true,  // under an own host
		"https://NEXUS.Gerege.MN./x":           true,  // case and a trailing dot change nothing
		"https://localhost/x":                  true,  // a name the list cannot place: the same host
		"https://10.0.0.5/x":                   true,  // an address: the same address
		"https://loyalty.example.mn/nexus":     false, // another site
		"https://10.0.0.6/x":                   false, // another address
		"https://app.localhost.example.mn/":    false, // a name that only contains one of ours
		"https://loyalty.gerege.mn.example.mn": false, // a name that only begins like ours
	} {
		err := catalog.ValidateEmbedOrigin(tabbed(launch, "iframe"), own)
		if got := err != nil; got != refused {
			t.Errorf("%s: refused = %v (%v), want %v", launch, got, err, refused)
		}
	}
	if err := catalog.ValidateEmbedOrigin(tabbed("https://loyalty.gerege.mn/", "new_tab"), own); err != nil {
		t.Errorf("an app opened in its own tab is not framed, and was refused: %v", err)
	}
	if err := catalog.ValidateEmbedOrigin(aManifest(), own); err != nil {
		t.Errorf("a module was refused: %v", err)
	}
}

// Two sites under one public suffix are two sites; under one registrable domain, one.
func TestSameSiteFollowsThePublicSuffixList(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{"nexus.gerege.mn", "loyalty.gerege.mn", true},
		{"a.example.co.uk", "b.example.co.uk", true},
		{"example.co.uk", "other.co.uk", false},
		{"nexus.gerege.mn", "", false},
		{"::1", "::1", true},
		{"::1", "127.0.0.1", false},
	} {
		if got := catalog.SameSite(tc.a, tc.b); got != tc.same {
			t.Errorf("SameSite(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.same)
		}
	}
}

// Plain http is only to this machine, and only where the platform allowed it.
func TestAPlainHTTPAddressIsOnlyThisMachinesWhereAllowed(t *testing.T) {
	t.Cleanup(func() { catalog.AllowLoopbackHTTP = false })
	for _, tc := range []struct {
		allowed bool
		launch  string
		refused bool
	}{
		{true, "http://127.0.0.1:8097/", false},
		{true, "http://localhost:8097/", false},
		{true, "http://app.example.mn/", true},
		{false, "http://127.0.0.1:8097/", true},
		{false, "https://app.example.mn/", false},
	} {
		catalog.AllowLoopbackHTTP = tc.allowed
		m := aManifest()
		m.Type = catalog.TypeExternal
		m.External = &catalog.ExternalSpec{LaunchURL: tc.launch, Embed: "iframe"}
		if err := catalog.ValidateManifest(m, ""); (err != nil) != tc.refused {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
