/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The first administrator, from a page rather than a shell: /setup.
 *
 * Reaching a fresh deployment first must still not be enough to own it, so the
 * page asks for the setup code, which only somebody who can read the server's
 * own log or its secrets has: the startup log prints the page's link with the
 * code while nobody administers the deployment. The person then proves who
 * they are with e-ID on that page, and that session, fresh and stronger than a
 * password, is what becomes the administrator. Once anybody administers the
 * deployment the page is closed for good: the code opens nothing.
 *
 * The code itself is auth.SetupCode: the e-ID sign-in before the claim asks
 * for it too, and lives where admin cannot be imported.
 */
package admin

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

// ErrAlreadyAdministered: somebody administers the deployment, so the setup
// page grants nothing any more.
var ErrAlreadyAdministered = errors.New("this deployment already has an administrator")

// Refusal codes of the setup page, for the shell to word.
const (
	CodeSetupClosed   = "setup_closed"
	CodeSetupBadCode  = "setup_code"
	CodeSetupSignInID = "setup_sign_in"
)

// Claim makes the account the deployment's first administrator, only while it
// has none: under the same lock as every other change to who administers it,
// so two pages finishing at once cannot both win.
func Claim(ctx context.Context, db *pgxpool.Pool, userID string) error {
	ctx = dbguard.OnPlatformPath(ctx)
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(lockKey)); err != nil {
			return err
		}
		var taken bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM registry.users WHERE is_admin AND active)`).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return ErrAlreadyAdministered
		}
		var id string
		err := tx.QueryRow(ctx,
			`UPDATE registry.users SET is_admin = TRUE WHERE `+byID+` AND active RETURNING id::text`,
			userID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoSuchUser
		}
		if err != nil {
			return err
		}
		return recorded(id, "admin.claimed")(ctx, tx, id)
	})
}

// HandleSetupStatus: GET /api/v1/setup → {"open": bool}. Open while nobody
// administers the deployment; it says nothing else.
func (h *Handlers) HandleSetupStatus(w http.ResponseWriter, r *http.Request) {
	found, err := Exists(r.Context(), h.db)
	if err != nil {
		httpx.ServerError(w, r, err, "could not tell whether this deployment is set up")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, map[string]bool{"open": !found})
}

// HandleSetupClaim: POST /api/v1/setup/claim {"code"} → 204. The caller is
// signed in, a few minutes ago and with more than a password (the page signs
// them in with e-ID), and shows the setup code; then they administer the
// deployment.
func (h *Handlers) HandleSetupClaim(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if httpx.DecodeLimited(r, &req, 1<<10) != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid request body")
		return
	}
	found, err := Exists(r.Context(), h.db)
	if err != nil {
		httpx.ServerError(w, r, err, "could not tell whether this deployment is set up")
		return
	}
	if found {
		httpx.ErrorCode(w, http.StatusConflict, CodeSetupClosed, "this deployment already has an administrator")
		return
	}
	if !auth.SetupCodeMatches(req.Code) {
		httpx.ErrorCode(w, http.StatusForbidden, CodeSetupBadCode, "the setup code is not this deployment's")
		return
	}
	if h.sessions == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "the administration cannot tell how you signed in")
		return
	}
	standing, err := h.sessions.StandingOfCaller(r.Context())
	if err != nil {
		httpx.ServerError(w, r, err, "could not read how you signed in")
		return
	}
	if !standing.Found || standing.Age > FreshWindow || !standing.SecondFactor {
		httpx.ErrorCode(w, http.StatusForbidden, CodeSetupSignInID, "sign in with e-ID on this page first")
		return
	}
	switch err := Claim(r.Context(), h.db, claims.UserID); {
	case errors.Is(err, ErrAlreadyAdministered):
		httpx.ErrorCode(w, http.StatusConflict, CodeSetupClosed, "this deployment already has an administrator")
	case errors.Is(err, ErrNoSuchUser):
		httpx.ErrorCode(w, http.StatusNotFound, CodeNoSuchUser, "no active account by that name")
	case err != nil:
		httpx.ServerError(w, r, err, "could not make you the administrator")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
