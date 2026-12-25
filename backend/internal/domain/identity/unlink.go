/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Taking a way in away again.
 *
 * It sat beside the profile screen that lists them, because that is where
 * somebody presses the button. What it edits is this package's two tables, and
 * the rule it enforces — never remove the last one — is about identities rather
 * than about profiles.
 */

package identity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/audit"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/httpx"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/waysin"
)

// unlinkRequest names one identity to detach. Deliberately not an id: the
// caller says which provider and which account at that provider, and the query
// is scoped to their own user row, so there is no way to phrase this request
// that reaches somebody else's identity.
type unlinkRequest struct {
	Kind    string `json:"kind"`
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
}

// handleUnlinkIdentity detaches one linked identity from the caller's account.
//
// Deleting the row is the whole of it. There is no "disabled" state to fall
// back to, because a way in that is remembered but refused is still a record
// of somebody's national identity or their account elsewhere, kept after they
// asked for it to be forgotten.
//
// Signing in with that provider afterwards behaves exactly as it did the first
// time: unrecognised, so Google is parked and e-ID is asked for again. That is
// not a special case — it falls out of the row being gone.
func (h *Handlers) HandleUnlinkIdentity(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok || !h.mayChangeWaysIn(w, r, claims.UserID) {
		return
	}

	var req unlinkRequest
	if err := httpx.DecodeLimited(r, &req, 1<<12); err != nil {
		httpx.Error(w, http.StatusBadRequest, "could not read the request")
		return
	}

	ctx := r.Context()

	switch err := h.unlinkIdentity(ctx, claims.UserID, req); {
	case errors.Is(err, errUnknownIdentityKind):
		httpx.Error(w, http.StatusBadRequest, "unknown identity kind")
		return
	case errors.Is(err, errLastIdentity):
		httpx.Error(w, http.StatusConflict, "the last way of signing in cannot be removed")
		return
	case errors.Is(err, errNoSuchIdentity):
		// Either it was never linked or somebody unlinked it already. Both are
		// the state the caller asked for, but saying so distinguishes a stale
		// screen from a successful removal.
		httpx.Error(w, http.StatusNotFound, "no such linked identity")
		return
	case err != nil:
		slog.Error("could not unlink an identity", "error", err, "user_id", claims.UserID, "kind", req.Kind)
		httpx.Error(w, http.StatusInternalServerError, "could not unlink the identity")
		return
	}

	audit.Record(ctx, claims.WorkspaceID, claims.UserID, "identity.unlinked", "user",
		map[string]any{"kind": req.Kind, "issuer": req.Issuer})
	slog.Info("a person unlinked one of their identities",
		"user_id", claims.UserID, "kind", req.Kind, "issuer", req.Issuer)
	httpx.JSON(w, http.StatusOK, map[string]any{"identities": h.LinkedIdentities(ctx, claims.UserID)})
}

// The guard's answers, from the shared rule (waysin).
var (
	errUnknownIdentityKind = waysin.ErrUnknownKind
	errLastIdentity        = waysin.ErrLast
	errNoSuchIdentity      = waysin.ErrNoSuch
)

// unlinkIdentity counts and deletes in one transaction, one person at a time.
//
// Counting outside it was a race: two unlinks sent together — two tabs, or a
// double click — each counted two identities and each removed one, and the
// account was left with no way in. The count is also made here rather than
// trusted from the screen, because the list the browser holds may be minutes
// old. The lock is an advisory one keyed on the person rather than FOR UPDATE on
// their user row: it serialises exactly these two statements and needs no write
// privilege on registry.users from the role the request runs as.
func (h *Handlers) unlinkIdentity(ctx context.Context, userID string, req unlinkRequest) error {
	if req.Kind != "eid" && req.Kind != "sso" {
		return errUnknownIdentityKind
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("unlink identity: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := waysin.Unlink(ctx, tx, userID, req.Kind, req.Issuer, req.Subject); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("unlink identity: commit: %w", err)
	}
	return nil
}
