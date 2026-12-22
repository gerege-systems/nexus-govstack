/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package apps

import (
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

func tabbed(id, launchURL string) catalog.CatalogApp {
	return catalog.CatalogApp{ID: id, Slug: "mini", Manifest: catalog.Manifest{
		ID: id, Type: catalog.TypeExternal,
		External: &catalog.ExternalSpec{LaunchURL: launchURL, Embed: "iframe"},
	}}
}

// An app's tab on the deployment's own site is refused under enforce, and under
// warn opens as before with an administrator told which app it is.
func TestATabOnTheDeploymentsOwnSiteOpensUnderWarnAndNotUnderEnforce(t *testing.T) {
	own := []string{"https://nexus.example.mn"}
	sibling := tabbed("mn.example.loyalty", "https://loyalty.example.mn/nexus")
	elsewhere := tabbed("mn.other.shop", "https://shop.other.mn/")

	t.Setenv("APPS_ISOLATION", "enforce")
	ai := NewAppInstaller(nil, nil, "1.0.0")
	if !ai.refuseEmbed(sibling, own, isolationEnforced()) {
		t.Error("under enforce an app's tab on the deployment's own site was framed")
	}
	if ai.refuseEmbed(elsewhere, own, isolationEnforced()) {
		t.Error("under enforce an app's tab on another site was refused")
	}
	if w := ai.IsolationWarnings(); len(w) != 0 {
		t.Errorf("under enforce the console was warned: %q", w)
	}

	t.Setenv("APPS_ISOLATION", "warn")
	if ai.refuseEmbed(sibling, own, isolationEnforced()) {
		t.Error("under warn an app's tab on the deployment's own site was refused")
	}
	if ai.refuseEmbed(elsewhere, own, isolationEnforced()) {
		t.Error("under warn an app's tab on another site was refused")
	}
	w := ai.IsolationWarnings()
	if len(w) != 1 || !strings.Contains(w[0], "("+ruleSameSite+"): mn.example.loyalty — ") {
		t.Errorf("the console's warnings: %q; want the same-site rule for mn.example.loyalty alone", w)
	}
	// Reported once per process, however often it opens.
	ai.refuseEmbed(sibling, own, false)
	if again := ai.IsolationWarnings(); len(again) != 1 {
		t.Errorf("a second launch added a warning: %q", again)
	}
}

// The default is enforce: a package's HTML does not run on the platform's
// origin unless a deployment chooses warn. A value the setting does not have
// falls back to that default, not to the weaker mode.
func TestAppsIsolationIsEnforcedByDefault(t *testing.T) {
	t.Setenv("APPS_ISOLATION", "")
	if !isolationEnforced() {
		t.Error("apps.isolation is not enforce by default")
	}
	t.Setenv("APPS_ISOLATION", "strict")
	if !isolationEnforced() {
		t.Error("a value apps.isolation does not have was read as warn")
	}
	t.Setenv("APPS_ISOLATION", "warn")
	if isolationEnforced() {
		t.Error("a deployment that chose warn was enforced")
	}
}
