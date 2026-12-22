/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package identity

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/identity/eid"
	eidflow "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/flow"
	coreeid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

// The e-ID session a client started, tied to that client — see
// platform/eid/flow for the attack this closes.
//
// Every client, not only browsers. The session id is drawn into the QR code,
// so it is not a secret, and a check that exempted requests without
// Sec-Fetch-Site exempted exactly the client an attacker uses. A browser keeps
// the token in the cookie and sends nothing new; a native shell (which keeps no
// cookies) reads `flow_token` from the start response and echoes it on the
// poll.

// eidFlowPath covers every finish on this plane: /auth/eid/poll,
// /auth/identity-binding/eid/poll and /me/identities/eid.
const eidFlowPath = "/api/v1"

// startedEID is the start response: what e-ID returned, plus the flow token a
// client without cookies must echo.
type startedEID struct {
	*eid.StartResult
	FlowToken string `json:"flow_token"`
}

// linkFlowKey is the flow record's key for a session started to link an e-ID
// to the signed-in account (HandleLinkEIDStart), and the only key under which
// HandleLinkEID looks.
//
// The flow store is keyed by session id, and a public start hands its token
// to whoever asked, in the response body. So a token alone cannot say what
// its session was started FOR — and a session started by /auth/eid/start,
// drawn with the sign-in prompt, could be finished as a link by whoever
// started it. A link's flow is recorded under its own key instead: a
// sign-in's flow is never found there, whichever token is shown, and there is
// no column to add for it. The CA's session ids are short; the prefix stays
// inside the store's 64 characters.
func linkFlowKey(sessionID string) string { return "link:" + sessionID }

// bindFlowKey is linkFlowKey for a binding's e-ID step (HandleBindingEIDStart):
// a public sign-in is not finished as a binding, and a binding's session signs
// nobody in at /auth/eid/poll.
func bindFlowKey(sessionID string) string { return "bind:" + sessionID }

// flowHeld is holdsEIDFlow without the answer: whether the token holds key.
func (h *Handlers) flowHeld(r *http.Request, key, echoed string) bool {
	outcome, err := h.flows.Check(r.Context(), key, eidflow.Token(r, echoed))
	return err == nil && outcome == eidflow.Held
}

// bindEIDFlow ties a freshly started session to the caller and answers the
// start. It writes the response itself, error or not.
func (h *Handlers) bindEIDFlow(w http.ResponseWriter, r *http.Request, started *eid.StartResult) {
	h.bindEIDFlowAs(w, r, started, started.SessionID)
}

// bindEIDFlowAs is bindEIDFlow with the flow recorded under key rather than
// the session id — see linkFlowKey.
func (h *Handlers) bindEIDFlowAs(w http.ResponseWriter, r *http.Request, started *eid.StartResult, key string) {
	if h.flows == nil {
		slog.Error("e-ID flows have no store; refusing to start a session nobody could finish")
		httpx.Error(w, http.StatusInternalServerError, "the e-ID session could not be started")
		return
	}
	token, err := h.flows.Open(r.Context(), key)
	if err != nil {
		slog.Error("could not bind an e-ID session to the client that started it", "error", err)
		httpx.Error(w, http.StatusInternalServerError, "the e-ID session could not be started")
		return
	}
	eidflow.SetCookie(w, eidFlowPath, token)
	httpx.JSON(w, http.StatusOK, startedEID{StartResult: started, FlowToken: token})
}

// holdsEIDFlow is asked before the CA is: a poll that cannot show the flow's
// token learns nothing about the session, not even that it is still RUNNING.
// The session id is in the QR code, and finishEIDFlow alone only guarded what
// happens after COMPLETE. Nothing is spent here — the citizen polls for as
// long as it takes them to reach their phone — and the refusal is the one the
// finish would give, so a second tab of a finished sign-in still reads "already
// used" and asks /me. It answers the refusal itself.
func (h *Handlers) holdsEIDFlow(w http.ResponseWriter, r *http.Request, sessionID, echoed string) bool {
	if h.flows == nil {
		slog.ErrorContext(r.Context(), "no e-ID flow store is configured")
		httpx.Error(w, http.StatusInternalServerError, "the e-ID session could not be completed")
		return false
	}
	outcome, err := h.flows.Check(r.Context(), sessionID, eidflow.Token(r, echoed))
	if err != nil {
		slog.Error("could not check an e-ID flow", "error", err)
		httpx.Error(w, http.StatusInternalServerError, "the e-ID session could not be checked")
		return false
	}
	if outcome != eidflow.Held {
		status, message := eidflow.Refusal(outcome)
		httpx.Error(w, status, message)
		return false
	}
	return true
}

// finishEIDFlow spends the flow before anything is done with a COMPLETE
// session, and answers the refusal itself when it may not be spent. Consumed
// once: the same approval never opens a second session, however many tabs or
// callers poll it.
//
// The returned handle is how the caller ends it: finished() once the sign-in
// (or link) is done, before the response body is written; giveBack() when a
// failure of ours follows the spend, so the citizen can poll again instead of
// scanning a new code for an approval they already gave.
func (h *Handlers) finishEIDFlow(w http.ResponseWriter, r *http.Request, sessionID, echoed string) (spentFlow, bool) {
	if h.flows == nil {
		slog.ErrorContext(r.Context(), "no e-ID flow store is configured")
		httpx.Error(w, http.StatusInternalServerError, "the e-ID session could not be completed")
		return spentFlow{}, false
	}
	token := eidflow.Token(r, echoed)
	outcome, err := h.flows.Consume(r.Context(), sessionID, token)
	if err != nil {
		slog.Error("could not finish an e-ID flow", "error", err)
		httpx.Error(w, http.StatusInternalServerError, "the e-ID session could not be completed")
		return spentFlow{}, false
	}
	if outcome != eidflow.Consumed {
		status, message := eidflow.Refusal(outcome)
		httpx.Error(w, status, message)
		return spentFlow{}, false
	}
	return spentFlow{flows: h.flows, w: w, r: r, sessionID: sessionID, token: token}, true
}

// reopenTimeout bounds giving a flow back; it runs after a failure and must not
// hang the error response.
const reopenTimeout = 3 * time.Second

// spentFlow is a flow this request consumed.
type spentFlow struct {
	flows     eidflow.Store
	w         http.ResponseWriter
	r         *http.Request
	sessionID string
	token     string
}

// finished drops the browser's copy: the flow did what it was for.
func (f spentFlow) finished() { eidflow.ClearCookie(f.w, eidFlowPath) }

// giveBack re-opens the flow after a failure of ours. The cookie is left in
// place so the browser's next poll can finish it. Detached from the request
// context: the request may be failing because it was cancelled.
func (f spentFlow) giveBack() {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(f.r.Context()), reopenTimeout)
	defer cancel()
	if err := f.flows.Reopen(ctx, f.sessionID, f.token); err != nil {
		slog.Error("could not give back an e-ID flow after a failed finish", "error", err)
	}
}

// recordEIDFinish notes whom this flow's first finish signed in, so the same browser may finish it again for a while
// (eidflow.RefinishWindow). A failure is logged and nothing more: the sign-in it follows has already worked.
func (h *Handlers) recordEIDFinish(r *http.Request, sessionID, echoed, userID, workspaceID, challenge string) {
	ref, ok := h.flows.(eidflow.Refinisher)
	if !ok {
		return
	}
	who := eidflow.Finished{UserID: userID, WorkspaceID: workspaceID, Challenge: challenge}
	if err := ref.Record(r.Context(), sessionID, eidflow.Token(r, echoed), who); err != nil {
		slog.Warn("could not record an e-ID sign-in for its second finish", "error", err)
	}
}

// refinishEIDSignIn signs the person a spent flow signed in in again, when the request holds the very flow token that
// spent it less than eidflow.RefinishWindow ago — the browser that started the sign-in, nobody else (the token is an
// HttpOnly cookie, or a native client's own echo). The first finish's answer carries the session cookie; when it never
// landed — a poll called off as its tab hid, a browser iOS suspended, the tab e-ID's app opened asking a moment after
// the one that hid (mutar.mn prod, iPhone Chrome and Safari, 2026-12-15) — the approval was burnt with nobody signed
// in, and the CA forgets a session once it has been read. A return that carries a verifier must carry this approval's.
// It answers when it returns true; false leaves the request to the ordinary poll (whose refusal is the old 403).
func (h *Handlers) refinishEIDSignIn(w http.ResponseWriter, r *http.Request, sessionID, echoed, verifier string) bool {
	ref, ok := h.flows.(eidflow.Refinisher)
	if !ok {
		return false
	}
	token := eidflow.Token(r, echoed)
	if token == "" {
		return false
	}
	if outcome, err := h.flows.Check(r.Context(), sessionID, token); err != nil || outcome != eidflow.Spent {
		return false
	}
	who, err := ref.Refinish(r.Context(), sessionID, token)
	if err != nil {
		slog.Warn("could not read an e-ID sign-in for its second finish", "error", err)
		return false
	}
	if who == nil {
		return false
	}
	if verifier != "" && !coreeid.UserChallengeMatches(verifier, who.Challenge) {
		return false
	}
	session, expiresAt, err := h.authn.IssueSession(r, who.UserID, who.WorkspaceID, "eid-app")
	if err != nil {
		auth.ReportSessionFailure(w, err)
		return true
	}
	eidflow.ClearCookie(w, eidFlowPath)
	auth.SetSessionCookie(w, session, expiresAt)
	audit.Record(r.Context(), who.WorkspaceID, who.UserID, "auth.eid_app_login_refinished", "eid", map[string]any{"method": "eid-app"})
	httpx.JSON(w, http.StatusOK, map[string]any{"state": "COMPLETE", "expires_at": expiresAt})
	return true
}
