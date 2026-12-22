/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The demo seed installs only what the shipped catalogue carries. A slug that
// names nothing here is a warning per app per boot and an empty sidebar —
// which has now happened often enough to be a test rather than a comment.
func TestTheDemoSeedInstallsOnlyCatalogueApps(t *testing.T) {
	raw, err := os.ReadFile(filepath.FromSlash("../../../catalog/apps.json"))
	if err != nil {
		t.Fatal(err)
	}
	var catalogue []struct {
		Slug string `json:"slug"`
	}
	if err := json.Unmarshal(raw, &catalogue); err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{}
	for _, app := range catalogue {
		known[app.Slug] = true
	}
	for _, workspace := range demoWorkspaces {
		for _, slug := range workspace.apps {
			if !known[slug] {
				t.Errorf("the demo seed installs %q into %s, which the catalogue does not carry", slug, workspace.slug)
			}
		}
	}
}
