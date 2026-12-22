/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A team's members, as Claude and ChatGPT teams manage them (members.go).
 *
 * Run through the guarded pool, bound to gerege_nexus_workspace as a request
 * is: the list joins registry.users and the role checks read other members'
 * roles, and a policy that hid either from the workspace role would show here.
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

// Anybody in a team reads its members with their roles; an admin — not only
// the owner — makes and unmakes admins and removes people; the owner is
// neither demoted nor removed; only an admin sees the pending invitations.
func TestAdminsManageATeamsMembers(t *testing.T) {
	plain := joinPool(t)
	guarded := guardedJoinPool(t)
	ctx := context.Background()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]

	var founder, orgID string
	if err := plain.QueryRow(ctx, `INSERT INTO registry.users (email, password_hash, name) VALUES ($1,'x','A Founder') RETURNING id::text`,
		"founder-"+suffix+"@example.mn").Scan(&founder); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = plain.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, founder) })
	if err := plain.QueryRow(ctx, `SELECT registry.create_team($1::uuid, $2)::text`, founder, "Team "+suffix).Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = plain.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id=$1`, orgID) })

	member := func(name string, admin bool) (userID, memberID string) {
		t.Helper()
		if err := plain.QueryRow(ctx, `INSERT INTO registry.users (email, password_hash, name) VALUES ($1,'x',$2) RETURNING id::text`,
			name+"-"+suffix+"@example.mn", name).Scan(&userID); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = plain.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, userID) })
		if err := plain.QueryRow(ctx, `INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1, $2) RETURNING id::text`,
			orgID, userID).Scan(&memberID); err != nil {
			t.Fatal(err)
		}
		if admin {
			if _, err := plain.Exec(ctx, `INSERT INTO workspace.member_roles (member_id, role_id)
				SELECT $1, id FROM workspace.roles WHERE workspace_id = $2 AND code = 'admin'`, memberID, orgID); err != nil {
				t.Fatal(err)
			}
		}
		return userID, memberID
	}
	var founderMember string
	if err := plain.QueryRow(ctx, `SELECT id::text FROM workspace.members WHERE workspace_id=$1 AND user_id=$2`, orgID, founder).Scan(&founderMember); err != nil {
		t.Fatal(err)
	}
	admin, adminMember := member("B Admin", true)
	staff, staffMember := member("C Staff", false)

	h := New(guarded, cache.NewBus(ctx, nil), auth.New(auth.Deps{DB: guarded}))
	call := func(actor string, isAdmin bool, method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		router := chi.NewRouter()
		router.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c := nexus.WithWorkspaceID(r.Context(), orgID)
				c = nexus.WithAllowedWorkspaces(c, []string{orgID})
				c = nexus.WithUser(c, nexus.UserClaims{UserID: actor, WorkspaceID: orgID, IsAdmin: isAdmin})
				next.ServeHTTP(w, r.WithContext(c))
			})
		})
		h.Routes(router)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}
	expect := func(rec *httptest.ResponseRecorder, status int, contains string) {
		t.Helper()
		if rec.Code != status || !strings.Contains(rec.Body.String(), contains) {
			t.Fatalf("got %d %s, want %d containing %q", rec.Code, rec.Body.String(), status, contains)
		}
	}
	type listed struct {
		Members []struct {
			MemberID, Name, Email, Role string
		} `json:"members"`
		Invitations *[]pendingInvitation `json:"invitations"`
	}
	list := func(actor string, isAdmin bool) listed {
		t.Helper()
		rec := call(actor, isAdmin, http.MethodGet, "/workspace/members", "")
		expect(rec, http.StatusOK, "")
		var l listed
		if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		return l
	}
	roles := func(l listed) string {
		var out []string
		for _, m := range l.Members {
			out = append(out, m.Name+":"+m.Role)
		}
		return strings.Join(out, ",")
	}

	// A member reads the list, owner first, and no invitations.
	asStaff := list(staff, false)
	if got := roles(asStaff); got != "A Founder:owner,B Admin:admin,C Staff:member" {
		t.Fatalf("members %s", got)
	}
	if asStaff.Invitations != nil {
		t.Fatal("a member who is not an admin sees the invitations")
	}
	if l := list(admin, true); l.Invitations == nil {
		t.Fatal("an admin does not see the invitations")
	}

	// A member changes nobody's role.
	expect(call(staff, false, http.MethodPut, "/members/"+staffMember+"/role", `{"role":"admin"}`), http.StatusForbidden, "")
	// An admin who is not the owner makes and unmakes admins.
	expect(call(admin, true, http.MethodPut, "/members/"+staffMember+"/role", `{"role":"admin"}`), http.StatusOK, "updated")
	expect(call(admin, true, http.MethodPut, "/members/"+staffMember+"/role", `{"role":"owner"}`), http.StatusBadRequest, "")
	if got := roles(list(staff, true)); got != "A Founder:owner,B Admin:admin,C Staff:admin" {
		t.Fatalf("after promoting: %s", got)
	}
	expect(call(admin, true, http.MethodPut, "/members/"+staffMember+"/role", `{"role":"member"}`), http.StatusOK, "updated")
	// The owner is neither demoted nor removed, whichever way it is asked.
	expect(call(admin, true, http.MethodPut, "/members/"+founderMember+"/role", `{"role":"member"}`), http.StatusForbidden, `"owner"`)
	expect(call(admin, true, http.MethodDelete, "/members/"+founderMember, ""), http.StatusForbidden, `"owner"`)
	expect(call(admin, true, http.MethodPut, "/members/"+founderMember+"/roles", `{"roles":[]}`), http.StatusForbidden, "")
	if got := roles(list(admin, true)); got != "A Founder:owner,B Admin:admin,C Staff:member" {
		t.Fatalf("after the refusals: %s", got)
	}
	expect(call(admin, true, http.MethodPut, "/members/"+uuid.NewString()+"/role", `{"role":"admin"}`), http.StatusNotFound, "")

	// Removing: the membership is switched off, its sessions and the person's
	// open invitations here end, and the list no longer shows them.
	if _, err := plain.Exec(ctx, `INSERT INTO workspace.member_invitations (workspace_id, email, expires_at)
		VALUES ($1, $2, now() + interval '1 day')`, orgID, "c staff-"+suffix+"@example.mn"); err != nil {
		t.Fatal(err)
	}
	expect(call(staff, false, http.MethodDelete, "/members/"+adminMember, ""), http.StatusForbidden, "")
	expect(call(admin, true, http.MethodDelete, "/members/"+staffMember, ""), http.StatusOK, "removed")
	var active bool
	var open, held int
	if err := plain.QueryRow(ctx, `SELECT active,
		       (SELECT count(*) FROM workspace.member_invitations WHERE workspace_id = $2 AND revoked_at IS NULL),
		       (SELECT count(*) FROM workspace.member_roles WHERE member_id = $1)
		  FROM workspace.members WHERE id = $1`, staffMember, orgID).Scan(&active, &open, &held); err != nil {
		t.Fatal(err)
	}
	if active || open != 0 || held != 0 {
		t.Fatalf("after removing: active %v, open invitations %d, roles %d", active, open, held)
	}
	if got := roles(list(admin, true)); got != "A Founder:owner,B Admin:admin" {
		t.Fatalf("after removing: %s", got)
	}
	expect(call(admin, true, http.MethodDelete, "/members/"+staffMember, ""), http.StatusNotFound, "")
}
