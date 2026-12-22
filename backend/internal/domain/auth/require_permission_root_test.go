/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// rootOnlyProbe is a module that declares one permission for the root alone
// and one ordinary permission beside it.
type rootOnlyProbe struct{}

func (rootOnlyProbe) ID() string                       { return "mn.example.authrootprobe" }
func (rootOnlyProbe) Name() string                     { return "Root probe" }
func (rootOnlyProbe) Version() string                  { return "1.0.0" }
func (rootOnlyProbe) Dependencies() []nexus.Dependency { return nil }
func (rootOnlyProbe) Permissions() []nexus.PermissionDefinition {
	return []nexus.PermissionDefinition{
		{Code: "authrootprobe.seal", Name: "Seal", RootOnly: true},
		{Code: "authrootprobe.read", Name: "Read"},
	}
}
func (rootOnlyProbe) Menus() []nexus.MenuDefinition                              { return nil }
func (rootOnlyProbe) RegisterRoutes(chi.Router, func(http.Handler) http.Handler) {}

// countedGrants is a permission store that says how often it was asked.
type countedGrants struct {
	held  map[string]bool
	asked int
}

func (c *countedGrants) GetUserPermissions(context.Context, string, string) (map[string]bool, error) {
	c.asked++
	return c.held, nil
}

// Being an administrator does not imply a root-only permission: the store is
// asked, so only somebody who holds it — the root — passes. Ordinary codes are
// as they were, and this gate answers exactly as nexus.RequirePermission does.
func TestRequirePermissionDoesNotWaveAnAdministratorThroughARootOnlyCode(t *testing.T) {
	nexus.Register(rootOnlyProbe{})
	const seal, read = "authrootprobe.seal", "authrootprobe.read"
	if !nexus.IsRootOnly(seal) || nexus.IsRootOnly(read) {
		t.Fatal("the probe module's declaration is not what IsRootOnly reads")
	}

	admin := UserClaims{UserID: "u", WorkspaceID: "w", IsAdmin: true}
	member := UserClaims{UserID: "u", WorkspaceID: "w"}
	cases := []struct {
		name   string
		claims UserClaims
		held   map[string]bool
		code   string
		want   int
		// asked is whether the store must have been consulted.
		asked bool
	}{
		{"an administrator without it is refused the root-only code", admin, nil, seal, http.StatusForbidden, true},
		{"the root who also administers passes", admin, map[string]bool{seal: true}, seal, http.StatusOK, true},
		{"the root who does not administer passes", member, map[string]bool{seal: true}, seal, http.StatusOK, true},
		{"a member without it is refused", member, map[string]bool{read: true}, seal, http.StatusForbidden, true},
		{"an administrator still passes an ordinary code unasked", admin, nil, read, http.StatusOK, false},
		{"a member with an ordinary code passes", member, map[string]bool{read: true}, read, http.StatusOK, true},
		{"a member without an ordinary code is refused", member, nil, read, http.StatusForbidden, true},
	}
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	serve := func(gate func(http.Handler) http.Handler, claims UserClaims) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		gate(ok).ServeHTTP(rec, req.WithContext(WithUserContext(req.Context(), claims)))
		return rec.Code
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			store := &countedGrants{held: c.held}
			if got := serve((&Handlers{permissions: store}).RequirePermission(c.code), c.claims); got != c.want {
				t.Fatalf("got %d, want %d", got, c.want)
			}
			if (store.asked > 0) != c.asked {
				t.Errorf("the store was asked %d times, want asked=%v", store.asked, c.asked)
			}
			// The SDK's gate, which a module's routes go through, decides the same.
			if got := serve(nexus.RequirePermission(&countedGrants{held: c.held}, c.code), c.claims); got != c.want {
				t.Errorf("nexus.RequirePermission answered %d, this gate %d", got, c.want)
			}
		})
	}
}
