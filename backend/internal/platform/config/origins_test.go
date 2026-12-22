/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package config

import (
	"slices"
	"testing"
)

// Every host the deployment is configured to answer on is one of its own.
func TestOwnOriginsNameEveryConfiguredHost(t *testing.T) {
	t.Setenv("SSO_ISSUER", "")
	t.Setenv("PUBLIC_ORIGIN", "https://nexus.example.mn/")
	t.Setenv("ALLOWED_ORIGINS", "https://nexus.example.mn, https://app.example.mn")
	t.Setenv("CONTROL_PLANE_HOST", "admin.example.mn")
	t.Setenv("MCP_HOST", "mcp.example.mn")
	t.Setenv("DEVELOPER_CONSOLE_ORIGIN", "https://dev.example.mn/")
	own := OwnOrigins()
	for _, want := range []string{"https://nexus.example.mn", "https://app.example.mn", "admin.example.mn", "mcp.example.mn", "https://dev.example.mn"} {
		if !slices.Contains(own, want) {
			t.Errorf("OwnOrigins() = %q, missing %q", own, want)
		}
	}
}
