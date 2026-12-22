/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

import "testing"

// Outside production the device lines' screens are always offered; in
// production only when an administrator's setting (off by default) says so.
func TestEdgeViewsAreAlwaysOnOutsideProduction(t *testing.T) {
	t.Setenv("ENVIRONMENT", "development")
	if !edgeViews() {
		t.Error("development: edge views off; want on whatever the setting says")
	}
	t.Setenv("ENVIRONMENT", "test")
	if !edgeViews() {
		t.Error("a test run: edge views off; want on")
	}
	t.Setenv("ENVIRONMENT", "production")
	if edgeViews() {
		t.Error("production with the setting at its default: edge views on; want off")
	}
	// No ENVIRONMENT is production, not a local run.
	t.Setenv("ENVIRONMENT", "")
	if edgeViews() {
		t.Error("no ENVIRONMENT with the setting at its default: edge views on; want off")
	}
}
