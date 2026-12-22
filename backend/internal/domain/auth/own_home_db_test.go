/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * RequirePermissionOrOwnHome: a person's own home lets them through without a
 * role (a home has none), and somebody else's workspace still asks for the
 * permission.
 */

package auth_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/google/uuid"
)

type noGrants struct{}

func (noGrants) GetUserPermissions(context.Context, string, string) (map[string]bool, error) {
	return map[string]bool{}, nil
}

func TestOwnHomePassesAndAnWorkspaceAsksForThePermission(t *testing.T) {
	pool := openPool(t)
	ctx := context.Background()
	h := auth.New(auth.Deps{DB: pool, Permissions: noGrants{}})
	userID := seedUser(t, pool)
	home, err := h.HomeFor(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	var orgID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1,$1) RETURNING id::text`, "work-"+suffix).Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id=$1`, orgID) })

	gate := h.RequirePermissionOrOwnHome("sso_clients.manage")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	status := func(workspaceID string) int {
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		req = req.WithContext(nexus.WithUser(req.Context(), nexus.UserClaims{UserID: userID, WorkspaceID: workspaceID}))
		rec := httptest.NewRecorder()
		gate.ServeHTTP(rec, req)
		return rec.Code
	}
	if got := status(home); got != http.StatusNoContent {
		t.Errorf("in their own home: %d, want 204", got)
	}
	if got := status(orgID); got != http.StatusForbidden {
		t.Errorf("in a workspace with no grant: %d, want 403", got)
	}
}
