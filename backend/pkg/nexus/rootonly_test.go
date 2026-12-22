/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// RootOnly names one person; AdminOnly and DefaultRoles name others.
func TestARootOnlyPermissionNamesNobodyElse(t *testing.T) {
	for _, p := range []nexus.PermissionDefinition{
		{Code: "seal.manage", RootOnly: true, AdminOnly: true},
		{Code: "seal.manage", RootOnly: true, DefaultRoles: []string{nexus.DefaultRoleManager}},
	} {
		if p.Validate() == nil {
			t.Errorf("%+v was accepted", p)
		}
	}
	if err := (nexus.PermissionDefinition{Code: "seal.manage", RootOnly: true}).Validate(); err != nil {
		t.Errorf("a plain RootOnly permission was refused: %v", err)
	}
}

type rootOnlyModule struct{ probeModule }

func (rootOnlyModule) Permissions() []nexus.PermissionDefinition {
	return []nexus.PermissionDefinition{{Code: "rootprobe.seal", RootOnly: true}, {Code: "rootprobe.read"}}
}

type heldPermissions map[string]bool

func (h heldPermissions) GetUserPermissions(context.Context, string, string) (map[string]bool, error) {
	return h, nil
}

// An administrator passes RequirePermission without a lookup — except for a
// root-only permission, which the administrator role does not hold.
func TestAnAdministratorIsNotWavedThroughARootOnlyPermission(t *testing.T) {
	nexus.Register(rootOnlyModule{probeModule{id: "mn.example.rootprobe"}})
	if !nexus.IsRootOnly("rootprobe.seal") || nexus.IsRootOnly("rootprobe.read") {
		t.Fatal("IsRootOnly does not read the registered module's declaration")
	}
	status := func(held heldPermissions, code string) int {
		h := nexus.RequirePermission(held, code)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req = req.WithContext(nexus.WithUser(req.Context(), nexus.UserClaims{UserID: "u", WorkspaceID: "w", IsAdmin: true}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if got := status(nil, "rootprobe.read"); got != http.StatusOK {
		t.Errorf("an administrator was refused an ordinary permission: %d", got)
	}
	if got := status(nil, "rootprobe.seal"); got != http.StatusForbidden {
		t.Errorf("an administrator without root passed a root-only permission: %d", got)
	}
	if got := status(heldPermissions{"rootprobe.seal": true}, "rootprobe.seal"); got != http.StatusOK {
		t.Errorf("the root was refused its own permission: %d", got)
	}
}
