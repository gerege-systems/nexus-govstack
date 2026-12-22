/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import (
	"strings"
	"testing"
)

// A suggested role names the app's own permissions and nothing the platform
// places itself; anything else is refused before a workspace sees it.
func TestRoleTemplatesAreHeldToTheAppsOwnPermissions(t *testing.T) {
	perms := []PermissionDefinition{{Code: "edu.read"}, {Code: "edu.manage"}, {Code: "edu.seal", RootOnly: true}}
	ok := []RoleTemplate{{Code: "edu.teacher", Name: "Багш", Permissions: []string{"edu.read", "edu.manage"}}}
	if err := ValidateRoleTemplates(ok, perms); err != nil {
		t.Fatalf("a valid template refused: %v", err)
	}
	for name, tc := range map[string]struct {
		templates []RoleTemplate
		want      string
	}{
		"another app's permission": {[]RoleTemplate{{Code: "edu.x", Name: "X", Permissions: []string{"access.manage"}}}, "not one of the app's own"},
		"a root-only permission":   {[]RoleTemplate{{Code: "edu.x", Name: "X", Permissions: []string{"edu.seal"}}}, "root-only"},
		"a platform role":          {[]RoleTemplate{{Code: "admin", Name: "X"}}, "places that role"},
		"the root role":            {[]RoleTemplate{{Code: RoleRoot, Name: "X"}}, "places that role"},
		"a bad code":               {[]RoleTemplate{{Code: "Teacher!", Name: "X"}}, "not a role code"},
		"no name":                  {[]RoleTemplate{{Code: "edu.x", Name: "  "}}, "name is empty"},
		"twice":                    {[]RoleTemplate{{Code: "edu.x", Name: "X"}, {Code: "edu.x", Name: "Y"}}, "declared twice"},
	} {
		err := ValidateRoleTemplates(tc.templates, perms)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want an error saying %q", name, err, tc.want)
		}
	}
	if RoleTemplatesOf(struct{}{}) != nil {
		t.Error("a module that suggests nothing has templates")
	}
}
