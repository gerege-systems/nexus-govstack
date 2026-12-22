/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// The wire says what the code says.
//
// On 2026-12-19, before any client shipped, the JSON tags moved with the Go
// names: a workspace is "workspace_id" on the wire, not "workspace_id". This
// keeps the two from drifting apart again — a tag copied from old code would
// otherwise bring the retired word back, and every test that only reads the
// Go field would still pass.
func TestTheWireNamesMatchTheGoNames(t *testing.T) {
	for _, payload := range []any{
		nexus.UserClaims{WorkspaceID: "w", AllowedWorkspaceIDs: []string{"w"}},
		nexus.DirectoryUser{WorkspaceID: "w", WorkspaceName: "n"},
		nexus.SSOClient{WorkspaceID: "w"},
	} {
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %T: %v", payload, err)
		}
		for _, retired := range []string{"tenant", "organisation", "membership"} {
			if strings.Contains(string(encoded), retired) {
				t.Errorf("%T serialises a %q key: %s", payload, retired, encoded)
			}
		}
		if !strings.Contains(string(encoded), "workspace_id") {
			t.Errorf("%T does not serialise workspace_id: %s", payload, encoded)
		}
	}
}
