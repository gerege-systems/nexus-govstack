/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The gate in front of a person-surface module's own routes.
 */

package apps

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

func TestUserGate(t *testing.T) {
	const appID = "io.example.person"
	installed := func(_ context.Context, userID, id string) (bool, error) {
		if userID == "u-broken" {
			return true, errors.New("database down")
		}
		return userID == "u-1" && id == appID, nil
	}
	var reached bool
	var sawUser, sawWorkspace bool
	var sawClaims nexus.UserClaims
	gate := userGate(appID, installed, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		reached = true
		sawUser = nexus.IsUserScoped(r.Context())
		_, err := nexus.WorkspaceID(r.Context())
		sawWorkspace = err == nil
		sawClaims, _ = nexus.UserFromContext(r.Context())
	}))
	// What the session middleware leaves for somebody acting in a workspace.
	as := func(method string, claims nexus.UserClaims) *httptest.ResponseRecorder {
		ctx := context.Background()
		if claims.UserID != "" {
			ctx = nexus.WithAllowedWorkspaces(nexus.WithWorkspaceID(nexus.WithUser(ctx, claims), claims.WorkspaceID), claims.AllowedWorkspaceIDs)
		}
		reached = false
		w := httptest.NewRecorder()
		gate.ServeHTTP(w, httptest.NewRequest(method, "/", nil).WithContext(ctx))
		return w
	}
	member := nexus.UserClaims{UserID: "u-1", WorkspaceID: "workspace-1", AllowedWorkspaceIDs: []string{"workspace-1", "workspace-2"}, IsAdmin: true}

	if w := as(http.MethodPost, member); w.Code != http.StatusOK || !reached {
		t.Fatalf("installed: %d, reached %v", w.Code, reached)
	}
	if !sawUser || sawWorkspace || sawClaims.WorkspaceID != "" || sawClaims.AllowedWorkspaceIDs != nil || sawClaims.IsAdmin {
		t.Fatalf("person %v workspace %v claims %+v; want the person alone, no workspace", sawUser, sawWorkspace, sawClaims)
	}
	if w := as(http.MethodGet, nexus.UserClaims{}); w.Code != http.StatusUnauthorized || reached {
		t.Fatalf("no session: %d, want 401", w.Code)
	}
	if w := as(http.MethodGet, nexus.UserClaims{UserID: "u-2"}); w.Code != http.StatusForbidden || reached {
		t.Fatalf("not installed: %d, want 403", w.Code)
	}
	if w := as(http.MethodGet, nexus.UserClaims{UserID: "u-broken"}); w.Code != http.StatusForbidden || reached {
		t.Fatalf("installation unknown: %d, want 403", w.Code)
	}
}
