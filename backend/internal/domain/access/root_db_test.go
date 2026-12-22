/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package access

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// Access control hands out neither the root role nor a root-only permission,
// and takes neither away: both are the founder's, set by founding (00194).
func TestAccessControlLeavesRootAlone(t *testing.T) {
	pool := joinPool(t)
	ctx := context.Background()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	seal := "zzroot" + suffix + ".seal"

	var orgID, rootRole, managerRole string
	if err := pool.QueryRow(ctx, `INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`,
		"root-"+suffix).Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id=$1`, orgID) })
	if _, err := pool.Exec(ctx, `INSERT INTO registry.permissions (code, name, root_only) VALUES ($1, 'Seal', TRUE)`, seal); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.permissions WHERE code=$1`, seal) })
	if err := pool.QueryRow(ctx, `INSERT INTO workspace.roles (workspace_id, code, name, is_system) VALUES ($1, 'root', 'Root', TRUE) RETURNING id::text`,
		orgID).Scan(&rootRole); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO workspace.role_permissions (role_id, permission_id) SELECT $1, id FROM registry.permissions WHERE code=$2`,
		rootRole, seal); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT id::text FROM workspace.roles WHERE workspace_id=$1 AND code='manager'`, orgID).Scan(&managerRole); err != nil {
		t.Fatal(err)
	}

	member := func(name string) (userID, memberID string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `INSERT INTO registry.users (email, password_hash, name) VALUES ($1,'x',$2) RETURNING id::text`,
			name+"-"+suffix+"@example.mn", name).Scan(&userID); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, userID) })
		if err := pool.QueryRow(ctx, `INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1, $2) RETURNING id::text`,
			orgID, userID).Scan(&memberID); err != nil {
			t.Fatal(err)
		}
		return userID, memberID
	}
	founder, founderMember := member("founder")
	_, staffMember := member("staff")
	if _, err := pool.Exec(ctx, `INSERT INTO workspace.member_roles (member_id, role_id)
		SELECT $1, id FROM workspace.roles WHERE workspace_id=$2 AND code IN ('admin','root')`, founderMember, orgID); err != nil {
		t.Fatal(err)
	}

	h := New(pool, cache.NewBus(ctx, nil), auth.New(auth.Deps{DB: pool}))
	call := func(handler http.HandlerFunc, id string, body any) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(string(raw)))
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", id)
		c := context.WithValue(req.Context(), chi.RouteCtxKey, rc)
		c = nexus.WithWorkspaceID(c, orgID)
		c = nexus.WithUser(c, nexus.UserClaims{UserID: founder, WorkspaceID: orgID, IsAdmin: true})
		rec := httptest.NewRecorder()
		handler(rec, req.WithContext(c))
		return rec
	}
	for _, c := range []struct {
		name    string
		handler http.HandlerFunc
		id      string
		body    any
		want    int
	}{
		{"grant a root-only permission to a role", h.HandleSetRolePermissions, managerRole, map[string]any{"permissions": []string{seal}}, http.StatusForbidden},
		{"edit the root role's permissions", h.HandleSetRolePermissions, rootRole, map[string]any{"permissions": []string{}}, http.StatusForbidden},
		{"make somebody else root", h.HandleSetMemberRoles, staffMember, map[string]any{"roles": []string{rootRole}}, http.StatusForbidden},
		{"take root from the founder", h.HandleSetMemberRoles, founderMember, map[string]any{"roles": []string{}}, http.StatusForbidden},
		{"create a role called root", h.HandleCreateRole, "", map[string]any{"code": "root", "name": "Root"}, http.StatusConflict},
		{"an ordinary permission change still works", h.HandleSetRolePermissions, managerRole, map[string]any{"permissions": []string{}}, http.StatusOK},
	} {
		if rec := call(c.handler, c.id, c.body); rec.Code != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, rec.Code, rec.Body.String(), c.want)
		}
	}

	var held int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM workspace.member_roles WHERE role_id=$1 AND member_id=$2`,
		rootRole, founderMember).Scan(&held); err != nil || held != 1 {
		t.Errorf("the founder no longer holds root (%d, %v)", held, err)
	}

	rec := call(h.HandleAccessOverview, "", nil)
	var overview struct {
		Roles       []accessRole       `json:"roles"`
		Permissions []accessPermission `json:"permissions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &overview); err != nil {
		t.Fatalf("overview: %v (%s)", err, rec.Body.String())
	}
	sawRoot, sawSeal := false, false
	for _, r := range overview.Roles {
		sawRoot = sawRoot || (r.Code == "root" && r.System)
	}
	for _, p := range overview.Permissions {
		sawSeal = sawSeal || (p.Code == seal && p.RootOnly)
	}
	if !sawRoot || !sawSeal {
		t.Errorf("the overview shows root %v, the root-only permission marked %v", sawRoot, sawSeal)
	}
}
