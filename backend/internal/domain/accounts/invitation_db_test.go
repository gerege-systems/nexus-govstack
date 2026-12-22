/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package accounts

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// A team's invitation by e-mail (invitations.go): the code under test runs on
// testutil.AppPool's platform path, as the person's answer does; the fixtures
// are written by the owner.

type invitationWorld struct {
	owner   *pgxpool.Pool
	server  *Accounts
	orgID   string
	adminID string
	suffix  string
}

func newInvitationWorld(t *testing.T) *invitationWorld {
	t.Helper()
	owner := testutil.DB(t)
	app := testutil.AppPool(t)
	ctx := context.Background()
	w := &invitationWorld{owner: owner, server: New(app, auth.New(auth.Deps{DB: app})),
		suffix: strings.ReplaceAll(uuid.NewString(), "-", "")[:12]}
	if err := owner.QueryRow(ctx, `INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`,
		"invite-"+w.suffix).Scan(&w.orgID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = owner.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1`, w.orgID)
	})
	w.adminID = w.user(t, "admin", false)
	return w
}

// user opens an account at name-<suffix>@example.mn (written in capitals, so
// that matching it is case-insensitive), with the address verified or not.
func (w *invitationWorld) user(t *testing.T, name string, verified bool) string {
	t.Helper()
	ctx := context.Background()
	email := strings.ToUpper(w.address(name))
	var id string
	if err := w.owner.QueryRow(ctx, `INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', $2) RETURNING id::text`,
		email, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = w.owner.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1`, id) })
	if verified {
		w.exec(t, `INSERT INTO workspace.email_verifications (workspace_id, user_id, email, token_hash, status, expires_at, verified_at)
			VALUES ($1, $2, $3, $4, 'VERIFIED', now() + interval '1 hour', now())`,
			w.orgID, id, strings.ToLower(email), strings.Repeat("0", 32)+strings.ReplaceAll(uuid.NewString(), "-", ""))
	}
	return id
}

func (w *invitationWorld) address(name string) string { return name + "-" + w.suffix + "@example.mn" }

// invite files an invitation for name's address as an administrator would
// have, as admin or not, expiring in the given time (negative: expired).
func (w *invitationWorld) invite(t *testing.T, name string, admin bool, expiresIn time.Duration) string {
	t.Helper()
	var id string
	if err := w.owner.QueryRow(context.Background(), `
		INSERT INTO workspace.member_invitations (workspace_id, email, role_id, invited_by, expires_at)
		VALUES ($1, $2, CASE WHEN $3 THEN (SELECT id FROM workspace.roles WHERE workspace_id = $1 AND code = 'admin') END,
		        $4, now() + make_interval(secs => $5::double precision)) RETURNING id::text`,
		w.orgID, w.address(name), admin, w.adminID, expiresIn.Seconds()).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (w *invitationWorld) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := w.owner.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// member reports whether userID is an active member, and an admin.
func (w *invitationWorld) member(t *testing.T, userID string) (active, admin bool) {
	t.Helper()
	if err := w.owner.QueryRow(context.Background(), `
		SELECT COALESCE(bool_or(m.active), false), COALESCE(bool_or(r.code = 'admin'), false)
		  FROM workspace.members m
		  LEFT JOIN workspace.member_roles mr ON mr.member_id = m.id
		  LEFT JOIN workspace.roles r ON r.id = mr.role_id
		 WHERE m.workspace_id = $1 AND m.user_id = $2::uuid`, w.orgID, userID).Scan(&active, &admin); err != nil {
		t.Fatal(err)
	}
	return active, admin
}

// outcome is "open", "accepted", "declined" or "revoked".
func (w *invitationWorld) outcome(t *testing.T, id string) string {
	t.Helper()
	var state string
	if err := w.owner.QueryRow(context.Background(), `
		SELECT CASE WHEN accepted_at IS NOT NULL THEN 'accepted' WHEN declined_at IS NOT NULL THEN 'declined'
		            WHEN revoked_at IS NOT NULL THEN 'revoked' ELSE 'open' END
		  FROM workspace.member_invitations WHERE id = $1`, id).Scan(&state); err != nil {
		t.Fatal(err)
	}
	return state
}

func (w *invitationWorld) audited(t *testing.T, userID, action string) bool {
	t.Helper()
	var found bool
	if err := w.owner.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM workspace.audit_events
		WHERE workspace_id = $1 AND user_id = $2 AND action = $3)`, w.orgID, userID, action).Scan(&found); err != nil {
		t.Fatal(err)
	}
	return found
}

// The invitation is an offer to the account whose verified address it names:
// that person sees the team and the role and accepts or declines it; an
// unverified address, or anybody else, sees nothing and answers nothing.
func TestAnInvitationIsAnOfferToTheVerifiedAddress(t *testing.T) {
	w := newInvitationWorld(t)
	ctx := context.Background()
	userID := w.user(t, "dorj", true)
	unverified := w.user(t, "bold", false)
	intruder := w.user(t, "intruder", true)
	id := w.invite(t, "dorj", true, 14*24*time.Hour)
	w.invite(t, "bold", false, time.Hour)

	offers, err := w.server.PendingInvitations(ctx, userID)
	if err != nil || len(offers) != 1 || offers[0].ID != id || offers[0].Role != "admin" ||
		offers[0].InvitedBy != "admin" || !strings.HasPrefix(offers[0].Workspace, "invite-") {
		t.Fatalf("offers %+v, %v", offers, err)
	}
	for _, other := range []string{unverified, intruder} {
		if mine, err := w.server.PendingInvitations(ctx, other); err != nil || len(mine) != 0 {
			t.Fatalf("another person sees an offer: %+v, %v", mine, err)
		}
		if err := w.server.AnswerInvitation(ctx, other, id, true); !errors.Is(err, ErrNoSuchInvitation) {
			t.Fatalf("another person accepted it: %v", err)
		}
	}
	if err := w.server.AnswerInvitation(ctx, userID, "not-a-uuid", true); !errors.Is(err, ErrNoSuchInvitation) {
		t.Fatalf("a malformed id answered %v", err)
	}

	var forgotten []string
	w.server.UseGrantInvalidation(func(workspaceID string) { forgotten = append(forgotten, workspaceID) })
	if err := w.server.AnswerInvitation(ctx, userID, id, true); err != nil {
		t.Fatalf("accept: %v", err)
	}
	if len(forgotten) != 1 || forgotten[0] != w.orgID {
		t.Fatalf("the team's cached grants were not dropped on accepting: %v", forgotten)
	}
	if active, admin := w.member(t, userID); !active || !admin {
		t.Fatalf("after accepting: membership active %v, admin %v", active, admin)
	}
	if w.outcome(t, id) != "accepted" || !w.audited(t, userID, "access.invitation.accept") {
		t.Fatal("the invitation is not spent, or the acceptance is not on the trail")
	}
	if err := w.server.AnswerInvitation(ctx, userID, id, false); !errors.Is(err, ErrNoSuchInvitation) {
		t.Fatalf("an answered invitation answered again: %v", err)
	}

	// Declining: no membership, and the team told.
	other := newInvitationWorld(t)
	other.suffix = w.suffix
	declined := other.invite(t, "dorj", false, time.Hour)
	if err := other.server.AnswerInvitation(ctx, userID, declined, false); err != nil {
		t.Fatalf("decline: %v", err)
	}
	if active, _ := other.member(t, userID); active {
		t.Fatal("declining made the person a member")
	}
	if other.outcome(t, declined) != "declined" || !other.audited(t, userID, "access.invitation.decline") {
		t.Fatal("the decline is not recorded")
	}
}

// Invited answers whether an address holds an open invitation: what lets a
// private platform open the account of somebody a team invited.
func TestInvitedIsAnOpenInvitationToTheAddress(t *testing.T) {
	w := newInvitationWorld(t)
	ctx := context.Background()
	id := w.invite(t, "new", false, time.Hour)
	if open, err := w.server.Invited(ctx, " "+strings.ToUpper(w.address("new"))); err != nil || !open {
		t.Fatalf("Invited = %v, %v; want true", open, err)
	}
	w.exec(t, `UPDATE workspace.member_invitations SET revoked_at = now() WHERE id = $1`, id)
	if open, err := w.server.Invited(ctx, w.address("new")); err != nil || open {
		t.Fatalf("a revoked invitation still invites: %v, %v", open, err)
	}
	w.invite(t, "late", false, -time.Minute)
	if open, err := w.server.Invited(ctx, w.address("late")); err != nil || open {
		t.Fatalf("an expired invitation still invites: %v, %v", open, err)
	}
}

// A team that removed somebody after inviting them does not get them back
// through that invitation; inviting them again (which renews it) does. A full
// team, or an account that is switched off, is refused, and the invitation
// stays as the administrator wrote it.
func TestAnInvitationDoesNotUndoARemovalOrOverfillTheTeam(t *testing.T) {
	w := newInvitationWorld(t)
	ctx := context.Background()
	userID := w.user(t, "back", true)

	id := w.invite(t, "back", false, time.Hour)
	w.exec(t, `UPDATE workspace.member_invitations SET created_at = now() - interval '1 hour' WHERE id = $1`, id)
	w.exec(t, `INSERT INTO workspace.members (workspace_id, user_id, active, deactivated_at)
		VALUES ($1, $2, FALSE, now() - interval '30 minutes')`, w.orgID, userID)
	if err := w.server.AnswerInvitation(ctx, userID, id, true); !errors.Is(err, ErrInvitationNotAccepted) {
		t.Fatalf("an invitation older than the removal answered %v", err)
	}
	w.exec(t, `UPDATE workspace.member_invitations SET created_at = now() WHERE id = $1`, id)
	if err := w.server.AnswerInvitation(ctx, userID, id, true); err != nil {
		t.Fatalf("a renewed invitation: %v", err)
	}
	if active, _ := w.member(t, userID); !active {
		t.Fatal("a renewed invitation did not bring the person back")
	}

	disabledID := w.user(t, "off", true)
	offer := w.invite(t, "off", false, time.Hour)
	w.exec(t, `UPDATE registry.users SET active = FALSE WHERE id = $1`, disabledID)
	if err := w.server.AnswerInvitation(ctx, disabledID, offer, true); !errors.Is(err, ErrInvitationNotAccepted) {
		t.Fatalf("a switched-off account accepted: %v", err)
	}

	fullID := w.user(t, "full", true)
	seat := w.invite(t, "full", false, time.Hour)
	w.exec(t, `INSERT INTO registry.workspace_quotas (workspace_id, max_users, enforcement) VALUES ($1, 0, 'hard')
		ON CONFLICT (workspace_id) DO UPDATE SET max_users = 0, enforcement = 'hard'`, w.orgID)
	t.Cleanup(func() {
		_, _ = w.owner.Exec(context.Background(), `DELETE FROM registry.workspace_quotas WHERE workspace_id = $1`, w.orgID)
	})
	if err := w.server.AnswerInvitation(ctx, fullID, seat, true); !errors.Is(err, ErrInvitationNotAccepted) {
		t.Fatalf("a full team took somebody in: %v", err)
	}
	for _, open := range []string{offer, seat} {
		if state := w.outcome(t, open); state != "open" {
			t.Fatalf("a refused invitation is %s; refusing quietly leaves it open", state)
		}
	}
}
