/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package accounts

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/pgerr"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// A team's invitation (access/invitations.go) names an e-mail address and the
// role it gives. It is an offer to the account whose address is that one and
// verified — a provider that verifies addresses vouched for it, or a code
// sent to it came back — and only that person sees it and accepts or declines
// it (PendingInvitations, AnswerInvitation). On a private platform it is also
// what lets a stranger with that verified address open an account at all
// (Invited).

// maxPending bounds the invitations one person is shown.
const maxPending = 20

// invitationsFrom and admitting are the invitations an address may accept:
// neither answered nor revoked, not expired, from a team that is neither
// suspended nor being deleted.
const (
	invitationsFrom = `
	  FROM workspace.member_invitations i
	  JOIN registry.workspaces t ON t.id = i.workspace_id`
	admitting = `
	 WHERE i.revoked_at IS NULL AND i.accepted_at IS NULL AND i.declined_at IS NULL AND i.expires_at > now()
	   AND t.type = 'team' AND t.suspended_at IS NULL AND t.deletion_scheduled_at IS NULL`
)

// ErrNoSuchInvitation is an invitation the caller may not answer: not theirs,
// already answered, revoked, expired or from a team that cannot take people
// in. One answer for all of them, so it says nothing about the others.
var ErrNoSuchInvitation = errors.New("no such invitation")

// ErrInvitationNotAccepted is an invitation that cannot be honoured now: the
// team is full, or it removed this person after inviting them.
var ErrInvitationNotAccepted = errors.New("the workspace cannot take this person in now")

// PendingInvitation is an offer as the invited person reads it.
type PendingInvitation struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	Workspace   string    `json:"workspace"`
	Role        string    `json:"role"`
	InvitedBy   string    `json:"invited_by"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// UseGrantInvalidation hands over how a workspace's cached grants are
// dropped (the access package's cache, on the invalidation bus): this package
// does not import access. A membership or role an invitation adds then applies
// at once rather than when the cache next expires.
func (a *Accounts) UseGrantInvalidation(forget func(workspaceID string)) { a.forgetGrants = forget }

// Invited reports whether a team holds an open invitation for this address,
// which a provider has verified: on a private platform that is the
// administrator's say-so that lets the person's account be opened.
func (a *Accounts) Invited(ctx context.Context, email string) (bool, error) {
	var open bool
	if err := a.db.QueryRow(nexus.WithoutWorkspace(ctx),
		`SELECT EXISTS (SELECT 1`+invitationsFrom+admitting+` AND i.email = lower(btrim($1)))`, email).Scan(&open); err != nil {
		return false, fmt.Errorf("look for an invitation: %w", err)
	}
	return open, nil
}

// verifiedEmail is the caller's own address, folded, when it is verified: ""
// for one nothing vouched for (typed by somebody, or made up for an e-ID
// account).
func (a *Accounts) verifiedEmail(ctx context.Context, userID string) (string, error) {
	var email string
	err := a.db.QueryRow(ctx, `
		SELECT lower(btrim(u.email)) FROM registry.users u
		 WHERE u.id = $1::uuid
		   AND (EXISTS (SELECT 1 FROM registry.user_sso_identities s
		                 WHERE s.user_id = u.id AND lower(s.email) = lower(u.email) AND s.claims->>'email_verified' = 'true')
		        OR EXISTS (SELECT 1 FROM workspace.email_verifications v
		                    WHERE v.user_id = u.id AND lower(v.email) = lower(u.email) AND v.status = 'VERIFIED'))`,
		userID).Scan(&email)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the caller's address: %w", err)
	}
	return email, nil
}

type invitation struct {
	id, workspaceID string
	roleID          *string
	createdAt       time.Time
}

// userMayJoin is false for an account that is switched off or leaving: an
// invitation does not attach a membership to it, and nothing says why.
func userMayJoin(ctx context.Context, tx pgx.Tx, userID string) (bool, error) {
	var may bool
	err := tx.QueryRow(ctx, `SELECT active AND deletion_scheduled_at IS NULL FROM registry.users WHERE id = $1::uuid`, userID).Scan(&may)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the account: %w", err)
	}
	return may, nil
}

// admit makes userID a member through inv, inside tx, and spends the
// invitation. False, with nothing written, when it cannot now: the team's
// hard seat quota is full, or the team removed this person after writing the
// invitation (inviting again, which renews it, is how an administrator takes
// somebody back).
func (a *Accounts) admit(ctx context.Context, tx pgx.Tx, userID string, inv invitation) (bool, error) {
	var memberID string
	var active bool
	var deactivatedAt *time.Time
	err := tx.QueryRow(ctx,
		`SELECT id::text, active, deactivated_at FROM workspace.members WHERE workspace_id = $1::uuid AND user_id = $2::uuid`,
		inv.workspaceID, userID).Scan(&memberID, &active, &deactivatedAt)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if err := a.authn.CheckUserQuota(ctx, tx, inv.workspaceID); err != nil {
			if errors.Is(err, auth.ErrQuotaExceeded) {
				return false, nil
			}
			return false, err
		}
		if err := tx.QueryRow(ctx,
			`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid, $2::uuid) RETURNING id::text`,
			inv.workspaceID, userID).Scan(&memberID); err != nil {
			return false, fmt.Errorf("add the member: %w", err)
		}
	case err != nil:
		return false, fmt.Errorf("read the membership: %w", err)
	case !active:
		if deactivatedAt != nil && deactivatedAt.After(inv.createdAt) {
			return false, nil
		}
		if err := a.authn.CheckUserQuota(ctx, tx, inv.workspaceID); err != nil {
			if errors.Is(err, auth.ErrQuotaExceeded) {
				return false, nil
			}
			return false, err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE workspace.members SET active = TRUE, deactivated_at = NULL WHERE id = $1::uuid`, memberID); err != nil {
			return false, fmt.Errorf("reactivate the member: %w", err)
		}
	}
	if inv.roleID != nil {
		if _, err := tx.Exec(ctx, `
			INSERT INTO workspace.member_roles (member_id, role_id)
			SELECT $1::uuid, ro.id FROM workspace.roles ro
			 WHERE ro.id = $2::uuid AND ro.workspace_id = $3::uuid AND ro.active AND ro.code <> $4::varchar
			ON CONFLICT DO NOTHING`, memberID, *inv.roleID, inv.workspaceID, nexus.RoleRoot); err != nil {
			return false, fmt.Errorf("grant the invited role: %w", err)
		}
	}
	if _, err := tx.Exec(ctx,
		`UPDATE workspace.member_invitations SET accepted_at = now(), user_id = $2::uuid WHERE id = $1::uuid`,
		inv.id, userID); err != nil {
		return false, fmt.Errorf("mark the invitation accepted: %w", err)
	}
	return true, nil
}

// PendingInvitations are the offers waiting for userID: invitations to their
// own verified address that they have not answered. Read on the platform path
// — the session cannot read another workspace's invitations — and only by
// that address.
func (a *Accounts) PendingInvitations(ctx context.Context, userID string) ([]PendingInvitation, error) {
	ctx = nexus.WithoutWorkspace(ctx)
	email, err := a.verifiedEmail(ctx, userID)
	if err != nil || email == "" {
		return []PendingInvitation{}, err
	}
	rows, err := a.db.Query(ctx, `SELECT i.id::text, i.workspace_id::text, t.name,
		       CASE WHEN ro.code = 'admin' THEN 'admin' ELSE 'member' END,
		       COALESCE(u.name, ''), i.expires_at`+invitationsFrom+`
		  LEFT JOIN workspace.roles ro ON ro.id = i.role_id AND ro.workspace_id = i.workspace_id AND ro.active
		  LEFT JOIN registry.users u ON u.id = i.invited_by`+admitting+`
		   AND i.email = $1
		   AND NOT EXISTS (SELECT 1 FROM workspace.members m WHERE m.workspace_id = i.workspace_id AND m.user_id = $2::uuid AND m.active)
		 ORDER BY i.created_at DESC
		 LIMIT `+strconv.Itoa(maxPending), email, userID)
	if err != nil {
		return nil, fmt.Errorf("read the invitations: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[PendingInvitation])
}

// AnswerInvitation is the invited person joining (accept) or declining. Only
// an invitation to the caller's own verified address is theirs to answer; any
// other is ErrNoSuchInvitation. The answer is written on the inviting team's
// trail.
func (a *Accounts) AnswerInvitation(ctx context.Context, userID, invitationID string, accept bool) error {
	if _, err := uuid.Parse(invitationID); err != nil {
		return ErrNoSuchInvitation
	}
	ctx = nexus.WithoutWorkspace(ctx)
	email, err := a.verifiedEmail(ctx, userID)
	if err != nil {
		return err
	}
	if email == "" {
		return ErrNoSuchInvitation
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var inv invitation
	err = tx.QueryRow(ctx, `SELECT i.id::text, i.workspace_id::text, i.role_id::text, i.created_at`+
		invitationsFrom+admitting+` AND i.email = $1 AND i.id = $2::uuid FOR UPDATE OF i`, email, invitationID).
		Scan(&inv.id, &inv.workspaceID, &inv.roleID, &inv.createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNoSuchInvitation
	}
	if err != nil {
		return fmt.Errorf("read the invitation: %w", err)
	}
	action := "access.invitation.decline"
	if accept {
		may, err := userMayJoin(ctx, tx, userID)
		if err != nil {
			return err
		}
		ok := false
		if may {
			if ok, err = a.admit(ctx, tx, userID, inv); err != nil {
				// The membership written by another request at the same
				// moment (a second tab): this answer is the one that lost.
				if pgerr.IsUniqueViolation(err) {
					return ErrInvitationNotAccepted
				}
				return err
			}
		}
		if !ok {
			return ErrInvitationNotAccepted
		}
		action = "access.invitation.accept"
	} else if _, err := tx.Exec(ctx,
		`UPDATE workspace.member_invitations SET declined_at = now(), user_id = $2::uuid WHERE id = $1::uuid`,
		inv.id, userID); err != nil {
		return fmt.Errorf("decline the invitation: %w", err)
	}
	if err := audit.RecordTx(ctx, tx, inv.workspaceID, userID, action, "invitation", map[string]any{"invitation_id": inv.id}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if accept && a.forgetGrants != nil {
		a.forgetGrants(inv.workspaceID)
	}
	return nil
}
