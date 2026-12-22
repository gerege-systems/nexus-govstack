/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package access

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// A team's administrator invites by e-mail, lists and revokes invitations
// (invitations.go). The handlers run on testutil.AppPool, so each request is
// the workspace role bound to the caller's workspace and
// workspace.member_invitations' workspace_isolation is what keeps two
// workspaces apart; the fixtures are written by the owner.
func TestAnAdministratorInvitesOnlyIntoTheirOwnWorkspace(t *testing.T) {
	owner := testutil.DB(t)
	app := testutil.AppPool(t)
	ctx := context.Background()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	email := "dorj-" + suffix + "@example.mn"

	org := func(name string) string {
		t.Helper()
		var orgID string
		if err := owner.QueryRow(ctx, `INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`,
			name+"-"+suffix).Scan(&orgID); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = owner.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1`, orgID)
		})
		return orgID
	}
	user := func(name, orgID string) string {
		t.Helper()
		var id string
		if err := owner.QueryRow(ctx, `INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', $2) RETURNING id::text`,
			name+"-"+suffix+"@example.mn", name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = owner.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1`, id) })
		if _, err := owner.Exec(ctx, `INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1, $2)`, orgID, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	orgA, orgB := org("invite-a"), org("invite-b")
	adminA, staffA, adminB := user("admin-a", orgA), user("staff-a", orgA), user("admin-b", orgB)

	h := New(app, cache.NewBus(ctx, nil), auth.New(auth.Deps{DB: app}))
	var (
		mailMu sync.Mutex
		mailed []string
	)
	h.UseMailer(func() Mailer {
		return func(_ context.Context, to, _, body string) error {
			mailMu.Lock()
			defer mailMu.Unlock()
			mailed = append(mailed, to+" "+body)
			return nil
		}
	})
	type caller struct {
		userID, orgID string
		admin         bool
	}
	call := func(c caller, method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		router := chi.NewRouter()
		router.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rc := nexus.WithWorkspaceID(r.Context(), c.orgID)
				rc = nexus.WithUser(rc, nexus.UserClaims{UserID: c.userID, WorkspaceID: c.orgID, IsAdmin: c.admin})
				next.ServeHTTP(w, r.WithContext(rc))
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
	open := func(orgID string) (ids []string) {
		t.Helper()
		rows, err := owner.Query(ctx, `SELECT id::text FROM workspace.member_invitations
			WHERE workspace_id = $1 AND email = $2 AND revoked_at IS NULL AND accepted_at IS NULL`, orgID, email)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return ids
	}
	audited := func(orgID, action string) bool {
		t.Helper()
		var found, leaked bool
		if err := owner.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM workspace.audit_events WHERE workspace_id = $1 AND action = $2),
			       EXISTS (SELECT 1 FROM workspace.audit_events WHERE workspace_id = $1 AND details::text LIKE '%' || $3::text || '%')`,
			orgID, action, email).Scan(&found, &leaked); err != nil {
			t.Fatal(err)
		}
		if leaked {
			t.Fatal("the address reached the audit trail")
		}
		return found
	}

	asAdminA := caller{userID: adminA, orgID: orgA, admin: true}
	asAdminB := caller{userID: adminB, orgID: orgB, admin: true}
	invite := func(role string) string { return `{"email":"` + email + `","role":"` + role + `"}` }

	// Who may not, and what is not an invitation.
	expect(call(caller{userID: staffA, orgID: orgA}, http.MethodPost, "/invitations", invite("member")), http.StatusForbidden, "")
	expect(call(asAdminA, http.MethodPost, "/invitations", `{"email":"Dorj <dorj@example.mn>"}`), http.StatusBadRequest, "bad_email")
	expect(call(asAdminA, http.MethodPost, "/invitations", invite("owner")), http.StatusBadRequest, "role")
	expect(call(asAdminA, http.MethodPost, "/invitations", `{"email":"STAFF-A-`+strings.ToUpper(suffix)+`@example.mn"}`), http.StatusConflict, "already_member")
	if len(open(orgA)) != 0 || len(open(orgB)) != 0 {
		t.Fatal("a refused invitation was recorded")
	}

	// The workspace named in the body is not where it goes: the session's is.
	// The address is folded; the letter goes to it.
	body := `{"email":" ` + strings.ToUpper(email) + ` ","role":"admin","workspace_id":"` + orgB + `"}`
	expect(call(asAdminA, http.MethodPost, "/invitations", body), http.StatusCreated, `"expires_at"`)
	first := open(orgA)
	if len(first) != 1 || len(open(orgB)) != 0 {
		t.Fatalf("open invitations: A %v, B %v; want one in A", first, open(orgB))
	}
	// The letter is sent after the answer; wait for the background send.
	if err := async.Wait(ctx); err != nil {
		t.Fatalf("wait for the invitation mail: %v", err)
	}
	mailMu.Lock()
	defer mailMu.Unlock()
	if len(mailed) != 1 || !strings.HasPrefix(mailed[0], email+" ") || !strings.Contains(mailed[0], "invite-a-"+suffix) {
		t.Fatalf("mailed %v", mailed)
	}
	var lifetime int64
	var invitedBy string
	if err := owner.QueryRow(ctx, `SELECT EXTRACT(EPOCH FROM expires_at - created_at)::bigint, invited_by::text
		FROM workspace.member_invitations WHERE id = $1`, first[0]).Scan(&lifetime, &invitedBy); err != nil {
		t.Fatal(err)
	}
	if lifetime != invitationLifetimeDays*24*3600 || invitedBy != adminA {
		t.Fatalf("lifetime %v by %s", lifetime, invitedBy)
	}
	if !audited(orgA, "access.invitation.create") {
		t.Fatal("the invitation is not on the workspace's trail")
	}

	// The list shows it with its role, to this workspace only; inviting again
	// renews the same invitation with the new role.
	members := call(asAdminA, http.MethodGet, "/workspace/members", "")
	expect(members, http.StatusOK, `"role":"admin"`)
	expect(members, http.StatusOK, first[0])
	expect(call(asAdminA, http.MethodPost, "/invitations", invite("")), http.StatusCreated, "")
	if again := open(orgA); len(again) != 1 || again[0] != first[0] {
		t.Fatalf("inviting again gave %v, want %v renewed", again, first)
	}
	expect(call(asAdminA, http.MethodGet, "/workspace/members", ""), http.StatusOK, `"role":"member"`)
	if rec := call(asAdminB, http.MethodGet, "/workspace/members", ""); strings.Contains(rec.Body.String(), first[0]) {
		t.Fatal("workspace B lists A's invitation")
	}
	// An expired invitation is not listed.
	var expired string
	if err := owner.QueryRow(ctx, `INSERT INTO workspace.member_invitations (workspace_id, email, expires_at)
		VALUES ($1, $2, now() - interval '1 minute') RETURNING id::text`, orgA, "old-"+suffix+"@example.mn").Scan(&expired); err != nil {
		t.Fatal(err)
	}
	if rec := call(asAdminA, http.MethodGet, "/workspace/members", ""); strings.Contains(rec.Body.String(), expired) {
		t.Fatal("an expired invitation is listed as pending")
	}

	// The database refuses the workspace role a row for another workspace,
	// whatever a handler might ask.
	if _, err := app.Exec(testutil.WorkspaceContext(orgA, adminA), `
		INSERT INTO workspace.member_invitations (workspace_id, email, expires_at)
		VALUES ($1, $2, now() + interval '1 day')`, orgB, email); err == nil {
		t.Fatal("workspace A's session wrote an invitation into B")
	}

	// B cannot revoke A's; A's administrator can, once.
	expect(call(asAdminB, http.MethodDelete, "/invitations/"+first[0], ""), http.StatusNotFound, "")
	if len(open(orgA)) != 1 {
		t.Fatal("the invitation was revoked by somebody who may not")
	}
	expect(call(asAdminA, http.MethodDelete, "/invitations/"+first[0], ""), http.StatusOK, "revoked")
	expect(call(asAdminA, http.MethodDelete, "/invitations/"+first[0], ""), http.StatusNotFound, "")
	expect(call(asAdminA, http.MethodDelete, "/invitations/not-a-uuid", ""), http.StatusNotFound, "")
	if len(open(orgA)) != 0 || !audited(orgA, "access.invitation.revoke") {
		t.Fatal("the revocation did not close the invitation, or is not on the trail")
	}

	// The workspace's budget, counted in the database: two written this
	// hour above (the expired fixture and the revoked one), twenty-eight more
	// make thirty, and the next is refused. B's budget is its own.
	if _, err := owner.Exec(ctx, `INSERT INTO workspace.member_invitations (workspace_id, email, expires_at)
		SELECT $1, 'bulk' || g || '@example.mn', now() + interval '1 day' FROM generate_series(1, 28) g`, orgA); err != nil {
		t.Fatal(err)
	}
	limited := call(asAdminA, http.MethodPost, "/invitations", invite("member"))
	expect(limited, http.StatusTooManyRequests, "rate_limited")
	// Until the oldest of the thirty leaves the hour: written moments ago, so
	// close to an hour, and never nothing.
	if wait, err := strconv.Atoi(limited.Header().Get("Retry-After")); err != nil || wait < 3000 || wait > 3600 {
		t.Fatalf("Retry-After %q", limited.Header().Get("Retry-After"))
	}
	expect(call(asAdminB, http.MethodPost, "/invitations", invite("member")), http.StatusCreated, "")
}
