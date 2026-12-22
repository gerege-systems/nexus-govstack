/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A team's administrator inviting a person by e-mail, as Claude and ChatGPT
 * teams do: an address and a role (admin or member). The invitation waits for
 * the account whose verified address it names; that person accepts or
 * declines it after signing in (accounts/invitations.go). When the deployment
 * has a mail relay the address is also sent a letter with a link to the app.
 *
 * Writing an invitation and revoking one are this workspace's session's
 * acts, under its workspace_isolation; nothing here crosses a workspace.
 */

package access

import (
	"bytes"
	"context"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/mailrail"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// invitationLifetimeDays is how long an invitation waits for its answer.
// Inviting the same address again renews it.
const invitationLifetimeDays = 14

// maxInvitationsPerHour is a workspace's budget of invitations, counted in
// the database so that it holds across replicas and restarts. Per workspace,
// not per address: an administrator (or a stolen administrator session)
// mailing hundreds of strangers is the thing to slow down.
const maxInvitationsPerHour = 30

// inviteLockSQL serialises one workspace's invitations until the
// transaction ends, so that two requests cannot both count 29.
const inviteLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended('access.invitations:' || $1::uuid::text, 0))`

// openInvitation is an invitation neither answered nor revoked.
const openInvitation = `i.revoked_at IS NULL AND i.accepted_at IS NULL AND i.declined_at IS NULL`

// maxInvitationRows bounds the list of pending invitations.
const maxInvitationRows = 200

// The two roles a person can be invited with or moved between; the third,
// owner, is the creator's (registry.create_team) and is never handed out.
const (
	roleAdmin  = "admin"
	roleMember = "member"
)

// Mailer sends one HTML letter. The host builds it from the deployment's
// relay; nil means there is none, and the invitation then only waits in the
// app for the person's next sign-in.
type Mailer func(ctx context.Context, to, subject, body string) error

// UseMailer gives the handlers the relay, asked again on every send: it is a
// credential an administrator can set without a restart.
func (h *Handlers) UseMailer(relay func() Mailer) { h.mail = relay }

type pendingInvitation struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// pendingInvitations are the workspace's open, unexpired invitations, newest
// first.
func (h *Handlers) pendingInvitations(ctx context.Context, workspaceID string) ([]pendingInvitation, error) {
	rows, err := h.db.Query(ctx, `
		SELECT i.id::text, i.email, CASE WHEN ro.code = 'admin' THEN 'admin' ELSE 'member' END,
		       i.created_at, i.expires_at
		  FROM workspace.member_invitations i
		  LEFT JOIN workspace.roles ro ON ro.id = i.role_id AND ro.workspace_id = i.workspace_id
		 WHERE i.workspace_id = $1 AND `+openInvitation+` AND i.expires_at > now()
		 ORDER BY i.created_at DESC
		 LIMIT $2`, workspaceID, maxInvitationRows)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[pendingInvitation])
}

// refusal is a request this workspace may not make, with the stable code the
// screen words and the reason the log reads.
type refusal struct {
	status    int
	code, msg string
}

func (e refusal) Error() string { return e.msg }

// refused writes a refusal and reports whether err was one.
func refused(w http.ResponseWriter, err error) bool {
	var no refusal
	if !errors.As(err, &no) {
		return false
	}
	httpx.ErrorCode(w, no.status, no.code, no.msg)
	return true
}

// HandleInvite: POST /invitations {"email","role":"admin"|"member"}
// → 201 {"id","expires_at"}. Inviting an address with an open invitation here
// renews it (new role and expiry).
func (h *Handlers) HandleInvite(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := nexus.RequireWorkspace(w, r)
	if !ok {
		return
	}
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if httpx.DecodeLimited(r, &req, 1<<12) != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid payload")
		return
	}
	email, err := mailrail.PlainAddress(req.Email)
	if err != nil {
		httpx.ErrorCode(w, http.StatusBadRequest, "bad_email", "a plain e-mail address is required")
		return
	}
	if req.Role == "" {
		req.Role = roleMember
	}
	if req.Role != roleAdmin && req.Role != roleMember {
		httpx.Error(w, http.StatusBadRequest, `role is "admin" or "member"`)
		return
	}
	var id, team, inviter string
	var expiresAt time.Time
	var retryAfter int
	err = h.inAccessChange(r, func(tx pgx.Tx) error {
		ctx := r.Context()
		// A personal workspace is one person by construction; only a team
		// has members to invite.
		var kind string
		if err := tx.QueryRow(ctx, `SELECT type, name FROM registry.workspaces WHERE id = $1`, workspaceID).Scan(&kind, &team); err != nil {
			return err
		}
		if kind != "team" {
			return refusal{http.StatusForbidden, "not_a_team", "only a team invites members"}
		}
		if _, err := tx.Exec(ctx, inviteLockSQL, workspaceID); err != nil {
			return err
		}
		// How many this hour, and in how many seconds the oldest of them
		// leaves the hour: what a refused administrator is told to wait.
		var lastHour int
		if err := tx.QueryRow(ctx, `
			SELECT count(*), COALESCE(ceil(EXTRACT(EPOCH FROM min(created_at) + interval '1 hour' - now()))::int, 0)
			  FROM workspace.member_invitations WHERE workspace_id = $1 AND created_at > now() - interval '1 hour'`,
			workspaceID).Scan(&lastHour, &retryAfter); err != nil {
			return err
		}
		if lastHour >= maxInvitationsPerHour {
			w.Header().Set("Retry-After", strconv.Itoa(max(retryAfter, 1)))
			return refusal{http.StatusTooManyRequests, "rate_limited", "too many invitations from this workspace; try again later"}
		}
		var member bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM workspace.members m JOIN registry.users u ON u.id = m.user_id
			                WHERE m.workspace_id = $1 AND m.active AND lower(u.email) = $2),
			       COALESCE((SELECT name FROM registry.users WHERE id = $3::uuid), '')`,
			workspaceID, email, claims.UserID).Scan(&member, &inviter); err != nil {
			return err
		}
		if member {
			return refusal{http.StatusConflict, "already_member", "that person is already a member"}
		}
		var role *string
		if req.Role == roleAdmin {
			var adminID string
			if err := tx.QueryRow(ctx,
				`SELECT id::text FROM workspace.roles WHERE workspace_id = $1 AND code = 'admin' AND active`,
				workspaceID).Scan(&adminID); err != nil {
				return err
			}
			role = &adminID
		}
		if err := tx.QueryRow(ctx, `
			INSERT INTO workspace.member_invitations (workspace_id, email, role_id, invited_by, expires_at)
			VALUES ($1, $2, $3::uuid, $4::uuid, now() + make_interval(days => $5::int))
			ON CONFLICT (workspace_id, email) WHERE revoked_at IS NULL AND accepted_at IS NULL AND declined_at IS NULL
			DO UPDATE SET role_id = EXCLUDED.role_id, invited_by = EXCLUDED.invited_by,
			              created_at = now(), expires_at = EXCLUDED.expires_at
			RETURNING id::text, expires_at`,
			workspaceID, email, role, claims.UserID, invitationLifetimeDays).Scan(&id, &expiresAt); err != nil {
			return err
		}
		// The address stays out of the trail: the audit details reach the log.
		after := map[string]any{"role": req.Role, "expires_at": expiresAt}
		return writeAccessChange(ctx, tx, workspaceID, claims.UserID, "invitation.create", "invitation", id, nil, after)
	})
	if refused(w, err) {
		return
	}
	if err != nil {
		httpx.ServerError(w, r, err, "failed to record the invitation")
		return
	}
	// The letter leaves after the answer: a slow relay must not hold the
	// administrator's request for its whole timeout.
	ctx := context.WithoutCancel(r.Context())
	async.Go("access-invitation-mail", func() { h.mailInvitation(ctx, email, team, inviter) })
	httpx.JSON(w, http.StatusCreated, map[string]any{"id": id, "expires_at": expiresAt})
}

// HandleRevokeInvitation: DELETE /invitations/{id} → {"status":"revoked"}.
// 404 for an invitation this workspace does not hold open — another
// workspace's included, which this session cannot see.
func (h *Handlers) HandleRevokeInvitation(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := nexus.RequireWorkspace(w, r)
	if !ok {
		return
	}
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	if _, err := uuid.Parse(id); err != nil {
		httpx.Error(w, http.StatusNotFound, "no such invitation")
		return
	}
	var revoked bool
	err := h.inAccessChange(r, func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `
			UPDATE workspace.member_invitations i SET revoked_at = now(), revoked_by = $3::uuid
			 WHERE i.id = $1::uuid AND i.workspace_id = $2 AND `+openInvitation,
			id, workspaceID, claims.UserID)
		if err != nil {
			return err
		}
		if revoked = tag.RowsAffected() == 1; !revoked {
			return nil
		}
		return writeAccessChange(r.Context(), tx, workspaceID, claims.UserID, "invitation.revoke", "invitation", id, nil, nil)
	})
	if err != nil {
		httpx.ServerError(w, r, err, "failed to revoke the invitation")
		return
	}
	if !revoked {
		httpx.Error(w, http.StatusNotFound, "no such invitation")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}

var inviteLetter = template.Must(template.New("invite").Parse(`<!doctype html>
<html><body style="margin:0;padding:24px 12px;font-family:Arial,Helvetica,sans-serif;color:#1e293b">
<p style="font-size:20px;font-weight:bold">{{.Brand}}</p>
<p>{{.Inviter}} таныг <b>{{.Team}}</b> багт урьлаа.</p>
<p>{{.Inviter}} invited you to join <b>{{.Team}}</b>.</p>
<p><a href="{{.Link}}" style="display:inline-block;padding:10px 18px;border-radius:999px;background:#0f172a;color:#ffffff;text-decoration:none">Нэгдэх / Join</a></p>
<p style="color:#64748b;font-size:13px">{{.Address}} хаягаар нэвтэрч урилгыг хүлээн авна уу. Sign in with {{.Address}} to accept.</p>
</body></html>`))

// mailInvitation sends the invited address a letter with a link to the app,
// when the deployment has a relay. Best effort: the invitation stands, and
// shows in the app, whether or not the letter leaves. HandleInvite runs it in
// the background, tracked by async so a shutdown waits for it.
func (h *Handlers) mailInvitation(ctx context.Context, email, team, inviter string) {
	if h.mail == nil {
		return
	}
	send := h.mail()
	if send == nil {
		return
	}
	brand := config.BrandName()
	var body bytes.Buffer
	// A fixed template over strings: it cannot fail.
	_ = inviteLetter.Execute(&body, map[string]string{
		"Brand": brand, "Team": team, "Inviter": inviter, "Address": email, "Link": config.WebOrigin() + "/",
	})
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := send(ctx, email, brand+": "+team+" багт урилга / invitation to "+team, body.String()); err != nil {
		slog.Warn("access: could not mail an invitation; it waits in the app", "error", err)
	}
}
