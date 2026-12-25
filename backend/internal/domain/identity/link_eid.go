/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Linking an e-ID to an account somebody is already signed in to.
 *
 * The three e-ID flows this platform had all ended in a session: sign in with
 * e-ID, or prove who you are so a parked provider identity can be attached.
 * Neither is what a person needs from their profile screen, where they are
 * already signed in and want the platform to know their national identity.
 *
 * For a citizen that is not a convenience. The Gerege number arrives with the
 * e-ID and nowhere else, and it is what a supplier's module names them by when
 * it publishes the state of a request into their home — see pkg/nexus.PersonFeed
 * and migration 00086. An account opened with a password has no Gerege number
 * at all, so until this existed a citizen could sign in, ask a workspace
 * for something, and still be unreachable by the thing that answers.
 */

package identity

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/accounts"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/audit"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/httpx"
)

// HandleLinkEIDStart starts the e-ID session a profile link is finished with.
//
// The start used to be the public /auth/eid/start, on the grounds that
// starting a session proves nothing. It does not — but it does draw the
// prompt. A QR code started there reads "sign in", and the account holder
// could show it to a citizen who has no account here: the citizen approved a
// sign-in, and what they had approved was becoming the holder's account. The
// prompt now names the action and the account it is for, the way a binding
// push does, and the flow is recorded under the link's own key so that
// HandleLinkEID finishes nothing started anywhere else.
//
// A registration number pushes to that citizen's phone instead of drawing a
// code, budgeted like every push (push_limit.go).
func (h *Handlers) HandleLinkEIDStart(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok || !h.mayChangeWaysIn(w, r, claims.UserID) {
		return
	}
	var req struct {
		NationalID string `json:"national_id"`
		// CallbackURL is the same-device return a phone asks for; used for the
		// QR session under v3 device links only (sameDeviceReturn).
		CallbackURL string `json:"callbackUrl"`
	}
	if r.Body != nil {
		// An absent body is the QR code; a supplied body must be valid.
		if err := httpx.DecodeLimited(r, &req, 8<<10); err != nil && !errors.Is(err, io.EOF) {
			httpx.Error(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	text := linkDisplayText(h.accountDisplay(r, claims.UserID))
	h.startNamedEID(w, r, req.NationalID, req.CallbackURL, text, " during a profile link", linkFlowKey)
}

// accountDisplay is how the citizen's phone names the account a link is for:
// the name it was given, else its address masked as a binding push masks one.
// Empty when nothing is known, and the prompt then names the action alone.
func (h *Handlers) accountDisplay(r *http.Request, userID string) string {
	if h.db == nil {
		return ""
	}
	var name, email string
	if err := h.db.QueryRow(r.Context(),
		`SELECT name, email FROM registry.users WHERE id = $1::uuid`, userID).Scan(&name, &email); err != nil {
		slog.Warn("could not name the account an e-ID link is for", "error", err)
		return ""
	}
	if name = strings.TrimSpace(name); name != "" {
		return name
	}
	return maskedAddress(email)
}

// linkDisplayText is what the citizen's phone shows for a profile link: the
// action and the account it would attach them to — enough for somebody who
// does not hold that account to refuse. eidrp cuts it at sixty characters.
func linkDisplayText(account string) string {
	text := "e-ID холбох"
	if account = strings.TrimSpace(account); account != "" {
		text += ": " + account
	}
	return text
}

// HandleLinkEID finishes an e-ID session against the signed-in account.
//
// Only a session HandleLinkEIDStart began: the flow is looked up under the
// link's key, so a sign-in session's token — which the public start hands to
// whoever asked — finds nothing here. What needed an authenticated endpoint
// is the finish, because the answer is written to whoever is asking — and
// "whoever is asking" is the session, never the body.
func (h *Handlers) HandleLinkEID(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok || !h.mayChangeWaysIn(w, r, claims.UserID) {
		return
	}
	var req struct {
		SessionID string `json:"session_id"`
		FlowToken string `json:"flow_token"`
		// From /auth/eid/callback after a same-device approval (returnMatches).
		UserChallengeVerifier string `json:"user_challenge_verifier"`
	}
	if httpx.DecodeLimited(r, &req, 8<<10) != nil || strings.TrimSpace(req.SessionID) == "" {
		httpx.Error(w, http.StatusBadRequest, "session_id is required")
		return
	}
	verifier, ok := returnVerifier(w, req.UserChallengeVerifier)
	if !ok {
		return
	}
	// Linking somebody else's approval to this account needs the flow this
	// client started, spent once. A pending session is handed back as it came,
	// so the screen keeps polling with the same code it uses for signing in.
	result, flow, ok := h.pollEID(w, r, linkFlowKey(req.SessionID), req.SessionID, req.FlowToken, verifier)
	if !ok {
		return
	}

	// Strict, unlike the sign-in path's best-effort call: this write is the
	// whole of what was asked for, so a failure has to reach the person who
	// asked rather than a log line they will never read.
	if err := h.accounts.LinkEIDIdentityStrict(r.Context(), claims.UserID, result.Identity); err != nil {
		// 409 rather than 403 for both: nothing is forbidden, the identity
		// (or the account) is simply spoken for. The distinction matters on
		// screen, where the useful next step is "sign in as that account" or
		// "unlink first", not "ask an administrator".
		if errors.Is(err, accounts.ErrEIDBelongsToSomebodyElse) {
			flow.finished()
			httpx.Error(w, http.StatusConflict, "that e-ID identity is already linked to another account")
			return
		}
		if errors.Is(err, accounts.ErrEIDAlreadyLinkedToAnotherCitizen) {
			flow.finished()
			httpx.Error(w, http.StatusConflict, "this account is already linked to a different e-ID; unlink it first")
			return
		}
		flow.giveBack()
		httpx.ServerError(w, r, err, "could not link the e-ID identity")
		return
	}
	flow.finished()
	// No identifier in the row: the national id is what is being protected.
	audit.Record(r.Context(), claims.WorkspaceID, claims.UserID, "identity.eid_linked", "user", nil)

	httpx.JSON(w, http.StatusOK, map[string]any{
		"state":      "COMPLETE",
		"identities": h.LinkedIdentities(r.Context(), claims.UserID),
	})
}
