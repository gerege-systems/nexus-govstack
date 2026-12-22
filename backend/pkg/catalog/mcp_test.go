/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package catalog

import "testing"

// An app's tools are on its own host, over https, and called in somebody's
// name — so an mcp_url elsewhere, in the clear, or without a client is refused.
func TestAnAppsToolsAreOnItsOwnHost(t *testing.T) {
	manifest := func(mcp, client string) Manifest {
		return Manifest{
			ID: "mn.example.payroll", Name: "Payroll", Version: "1.0.0", Type: TypeExternal,
			External: &ExternalSpec{LaunchURL: "https://payroll.example.mn/", SSOClientID: client, MCPURL: mcp},
		}
	}
	if err := ValidateManifest(manifest("https://payroll.example.mn/mcp", "app_payroll"), "1.0.0"); err != nil {
		t.Errorf("a good mcp_url was refused: %v", err)
	}
	for name, m := range map[string]Manifest{
		"another host":  manifest("https://evil.example/mcp", "app_payroll"),
		"plain http":    manifest("http://payroll.example.mn/mcp", "app_payroll"),
		"no client":     manifest("https://payroll.example.mn/mcp", ""),
		"with userinfo": manifest("https://u:p@payroll.example.mn/mcp", "app_payroll"),
	} {
		if err := ValidateManifest(m, "1.0.0"); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// A client belongs to one app: a second app naming it, or a client id that is
// an app's id, would receive tokens another app accepts as its own.
func TestAClientBelongsToOneApp(t *testing.T) {
	entry := func(id, client string) CatalogApp {
		m := Manifest{ID: id, Name: id, Version: "1.0.0", Type: TypeExternal,
			External: &ExternalSpec{LaunchURL: "https://" + id + ".example.mn/", SSOClientID: client}}
		return CatalogApp{ID: id, Slug: id, Name: id, Version: "1.0.0", Manifest: m}
	}
	if err := ValidateCatalog([]CatalogApp{entry("notes", "app_notes"), entry("shop", "app_shop")}, "1.0.0"); err != nil {
		t.Fatalf("two apps, two clients: %v", err)
	}
	if err := ValidateCatalog([]CatalogApp{entry("notes", "app_notes"), entry("thief", "app_notes")}, "1.0.0"); err == nil {
		t.Error("two apps declaring one client were accepted")
	}
	if err := ValidateCatalog([]CatalogApp{entry("notes", "app_notes"), entry("thief", "notes")}, "1.0.0"); err == nil {
		t.Error("a client id that is an app id was accepted")
	}
}
