/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package identity

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/identity/eid"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	coreeid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
)

func (h *Handlers) HandleEIDStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CallbackURL string `json:"callbackUrl"`
	}
	if r.Body != nil {
		// An absent body is supported by QR clients; a supplied body must be valid.
		if err := httpx.DecodeLimited(r, &req, 8<<10); err != nil && !errors.Is(err, io.EOF) {
			httpx.Error(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	callback, err := validEIDCallback(req.CallbackURL)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid e-ID callback URL")
		return
	}
	started, err := h.eidSvc.StartDeviceLink(r.Context(), callback)
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, config.EID().Name+" session could not be started")
		return
	}
	h.bindEIDFlow(w, r, started)
}

func (h *Handlers) HandleEIDStartByNationalID(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NationalID  string `json:"national_id"`
		CallbackURL string `json:"callbackUrl"`
	}
	if httpx.DecodeLimited(r, &req, 8<<10) != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid request body")
		return
	}
	callback, err := validEIDCallback(req.CallbackURL)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid e-ID callback URL")
		return
	}
	started, ok := h.startPush(w, r, req.NationalID, "", func() (*eid.StartResult, error) {
		return h.eidSvc.StartByNationalID(r.Context(), req.NationalID, callback)
	})
	if ok {
		h.bindEIDFlow(w, r, started)
	}
}

// startPush sends a push to nationalID with start, budgeted and disguised the
// same way for every flow that offers one. during names the flow in the log
// (empty for the sign-in). It answers a refusal itself.
func (h *Handlers) startPush(w http.ResponseWriter, r *http.Request, nationalID, during string,
	start func() (*eid.StartResult, error)) (*eid.StartResult, bool) {
	// A push lands on the citizen's phone whoever typed their number, so it is
	// budgeted per number as well as per address (push_limit.go).
	if !h.allowPush(r.Context(), nationalID, security.ClientIP(r)) {
		httpx.Error(w, http.StatusTooManyRequests, "too many e-ID requests for this registration number; try again later")
		return nil, false
	}
	started, err := start()
	switch {
	case errors.Is(err, coreeid.ErrInitiateRejected):
		// Answered exactly like a push that went out. This used to be a 400
		// EID_NATIONAL_ID_NOT_REGISTERED, and a distinct answer for "e-ID does
		// not know this number" is a free, unauthenticated way to find out
		// which national IDs are enrolled. The decoy has the same fields, the
		// same flow binding and a poll that never completes, so the person who
		// mistyped their number sees what somebody who ignored the push sees.
		// The reason stays here, in the log and in the external-call metric
		// for start_by_national_id.
		slog.Warn("e-ID start by national ID failed"+during+"; answering with a decoy session", "error", err)
		started = h.eidSvc.StartDecoy(r.Context())
	case err != nil:
		// Only a refusal is disguised. Anything else — e-ID unreachable, a 5xx,
		// a timeout — is this platform's outage, and a decoy for it would give
		// every citizen a spinner that never ends for the length of the
		// incident, with nothing in the answer to tell them to try later. The
		// 502 says nothing about the number: an enrolled and an unknown one
		// fail identically while e-ID is down.
		slog.Error("e-ID start by national ID failed"+during, "error", err)
		httpx.Error(w, http.StatusBadGateway, config.EID().Name+" session could not be started")
		return nil, false
	}
	return started, true
}

// startNamedEID starts the session a profile link or a binding is finished
// with: a push to nationalID when one is given, a QR code otherwise, both
// carrying text as their prompt and both recorded under key — see linkFlowKey.
// during names the flow in the log. It writes the response itself.
func (h *Handlers) startNamedEID(w http.ResponseWriter, r *http.Request, nationalID, callbackURL, text, during string, key func(string) string) {
	if id := strings.TrimSpace(nationalID); id != "" {
		// StartSignature because it is the push that carries its own text; the
		// ceremony after it is the sign-in's.
		started, ok := h.startPush(w, r, id, during, func() (*eid.StartResult, error) {
			return h.eidSvc.StartSignature(r.Context(), id, text, "")
		})
		if ok {
			h.bindEIDFlowAs(w, r, started, key(started.SessionID))
		}
		return
	}
	callback, err := h.sameDeviceReturn(callbackURL)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid e-ID callback URL")
		return
	}
	started, err := h.eidSvc.StartDeviceLinkNamed(r.Context(), text, callback)
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, config.EID().Name+" session could not be started")
		return
	}
	h.bindEIDFlowAs(w, r, started, key(started.SessionID))
}

// HandleEIDQR draws the v3 QR code of a device-link session for this second
// (ca-eidmongolia-mn docs/DEVICE_LINK_V3.md): the screen asks once a second
// while it waits, and the code it shows is stale within the CA's window, so a
// photo of it relayed to somebody else is useless by the time they scan it.
//
// Only the client that started the session may ask — the flow's token, as a
// poll shows it — and nothing but the link comes back: the authCode is an
// HMAC under the session's secret, which never leaves this backend. A link
// session (/me/identities/eid/start) is held under its own key, so the
// caller says which it is. A session with no v3 link (legacy mode, a push, a
// decoy) is 404, which the screen reads as "keep the code you have".
func (h *Handlers) HandleEIDQR(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionID string `json:"session_id"`
		FlowToken string `json:"flow_token"`
		Link      bool   `json:"link"`
	}
	if httpx.DecodeLimited(r, &req, 4<<10) != nil || strings.TrimSpace(req.SessionID) == "" {
		httpx.Error(w, http.StatusBadRequest, "session_id is required")
		return
	}
	key := req.SessionID
	switch {
	case req.Link:
		key = linkFlowKey(req.SessionID)
	case h.flows != nil && h.flowHeld(r, bindFlowKey(req.SessionID), req.FlowToken):
		// A binding's QR screen asks here without saying so; redrawing
		// finishes nothing, and the binding's own token still has to hold it.
		key = bindFlowKey(req.SessionID)
	}
	if !h.holdsEIDFlow(w, r, key, req.FlowToken) {
		return
	}
	link, err := h.eidSvc.QRLink(r.Context(), req.SessionID)
	if errors.Is(err, coreeid.ErrNoDeviceLink) {
		httpx.Error(w, http.StatusNotFound, "this e-ID session has no QR code to refresh")
		return
	}
	if err != nil {
		slog.Error("could not draw an e-ID QR code", "error", err)
		httpx.Error(w, http.StatusInternalServerError, "the e-ID QR code could not be drawn")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, map[string]string{"device_link_url": link})
}

// HandleEIDMockApprove approves a mock e-ID session, as the citizen's phone
// would: the screens' «Dev нэвтрэх» on the mock rail, which waits for it
// rather than approving on its own. 404 off the mock rail and in production —
// the same rule that offers the button (StartResult.Mock).
func (h *Handlers) HandleEIDMockApprove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionID string `json:"session_id"`
	}
	if httpx.DecodeLimited(r, &req, 4<<10) != nil || strings.TrimSpace(req.SessionID) == "" {
		httpx.Error(w, http.StatusBadRequest, "session_id is required")
		return
	}
	if h.eidSvc == nil || !h.eidSvc.ApproveMock(req.SessionID) {
		httpx.Error(w, http.StatusNotFound, "no mock e-ID session to approve")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func validEIDCallback(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	// A native client comes back through its own URL scheme, not over https, so
	// it can never satisfy the origin check below. Those are allowed by exact
	// match from EID_APP_CALLBACKS (comma-separated) and nothing else: no
	// parsing, no normalisation, no prefix rules — the whole string or nothing.
	//
	// Listing one here is half the job. Its scheme (for this callback,
	// `gerege-nexus://`) has to be registered on the e-ID side against
	// this deployment's RP callback_hosts, or e-ID drops it silently and the
	// citizen simply stays in that app.
	for _, allowed := range strings.Split(os.Getenv("EID_APP_CALLBACKS"), ",") {
		if allowed = strings.TrimSpace(allowed); allowed != "" && allowed == raw {
			return raw, nil
		}
	}
	callback, err := url.Parse(raw)
	if err != nil || callback.User != nil || (callback.Scheme != "https" && (config.IsProduction() || callback.Scheme != "http")) {
		return "", errors.New("invalid callback")
	}
	origin, err := url.Parse(config.WebOrigin())
	if err != nil || callback.Path != "/auth/eid/callback" {
		return "", errors.New("callback not allowed")
	}
	if !strings.EqualFold(callback.Host, origin.Host) {
		// The developer site (developer.*) signs people in on its own host,
		// which the CA does not list for this relying party. It returns
		// through the registered page, marked
		// `to=dev`; that page sends the return on to DEVELOPER_HOST, where the
		// flow cookie and the note live. Only an origin this API already lets
		// call it with credentials (ALLOWED_ORIGINS) is taken this way.
		from := callback.Scheme + "://" + callback.Host
		if !slices.ContainsFunc(security.SafeCORSOrigins(), func(o string) bool { return strings.EqualFold(strings.TrimRight(o, "/"), from) }) {
			return "", errors.New("callback not allowed")
		}
		query := callback.Query()
		query.Set("to", "dev")
		return eid.CallbackURL(query)
	}
	return callback.String(), nil
}

// sameDeviceReturn is the callback a binding or a profile link starts its QR
// session with: the one the screen sent, held to the sign-in's rules
// (validEIDCallback), and only under v3 device links (SameDeviceReturns).
// Otherwise nothing, whatever was sent — those flows start without one, as
// they always have.
func (h *Handlers) sameDeviceReturn(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" || !h.eidSvc.SameDeviceReturns() {
		return "", nil
	}
	return validEIDCallback(raw)
}

// returnVerifier reads the userChallengeVerifier a same-device return carries
// (/auth/eid/callback passes it on). Empty is allowed — the tab that started
// the session has none — and anything outside the CA's bounds is refused. It
// answers the refusal itself.
func returnVerifier(w http.ResponseWriter, raw string) (string, bool) {
	verifier := strings.TrimSpace(raw)
	if verifier != "" && !coreeid.ValidUserChallengeVerifier(verifier) {
		httpx.Error(w, http.StatusBadRequest, "invalid user_challenge_verifier")
		return "", false
	}
	return verifier, true
}

// returnMatches holds a return that carries a verifier to the approval it
// came back from: its hash is the userChallenge the approving device signed.
// A finish without one (the tab that started the session, a desktop) is
// judged by the flow alone. Asked before the flow is spent, so the starting
// tab can still finish a genuine approval. It answers the refusal itself.
func returnMatches(w http.ResponseWriter, verifier string, id *eid.EIDIdentity) bool {
	if verifier == "" {
		return true
	}
	if id == nil || !coreeid.UserChallengeMatches(verifier, id.UserChallenge) {
		slog.Warn("e-ID return carried a userChallengeVerifier that does not match the approval")
		httpx.Error(w, http.StatusForbidden, "this e-ID approval does not match the request it returned with")
		return false
	}
	return true
}

// pollEID asks e-ID about sessionID on behalf of the client holding the flow
// recorded under key, and spends that flow once the session is COMPLETE and
// admissible. ok is true only then; every other outcome — a refusal, or a
// session still waiting on the phone, handed back as it came so the screen
// keeps polling — has been answered already.
func (h *Handlers) pollEID(w http.ResponseWriter, r *http.Request, key, sessionID, flowToken, verifier string) (*eid.PollResult, spentFlow, bool) {
	if !h.holdsEIDFlow(w, r, key, flowToken) {
		return nil, spentFlow{}, false
	}
	result, err := h.eidSvc.Poll(r.Context(), sessionID)
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, config.EID().Name+" session check failed")
		return nil, spentFlow{}, false
	}
	if result.State != "COMPLETE" {
		httpx.JSON(w, http.StatusOK, result)
		return nil, spentFlow{}, false
	}
	if !h.eidSvc.Admissible(result.Identity) {
		httpx.Error(w, http.StatusUnauthorized, "e-ID identity verification failed")
		return nil, spentFlow{}, false
	}
	// A return that carries a verifier must carry the one for this approval:
	// its hash is the userChallenge the approving device signed. A poll
	// without one (the tab that started the session, a desktop) is judged by
	// the flow alone, as before. Refused before the flow is spent, so the
	// starting tab can still finish a genuine approval.
	if !returnMatches(w, verifier, result.Identity) {
		return nil, spentFlow{}, false
	}
	// Only the client that started this session may finish it, and only once —
	// see eid_flow.go for the attack this closes. The session id alone is on
	// the screen that showed the QR code.
	flow, ok := h.finishEIDFlow(w, r, key, flowToken)
	if !ok {
		return nil, spentFlow{}, false
	}
	return result, flow, true
}

func (h *Handlers) HandleEIDPoll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionID string `json:"session_id"`
		FlowToken string `json:"flow_token"`
		// UserChallengeVerifier is what the e-ID app appended to the return
		// address after a same-device approval; only the callback page has it.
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
	// Spent by this very browser a moment ago, and its answer never landed: signed in again (eid_flow.go).
	if h.refinishEIDSignIn(w, r, req.SessionID, req.FlowToken, verifier) {
		return
	}
	result, flow, ok := h.pollEID(w, r, req.SessionID, req.SessionID, req.FlowToken, verifier)
	if !ok {
		return
	}
	// The setup page's sign-in (admin/setup.go) may open the first account
	// even in private mode; nothing else changes for it.
	ctx := r.Context()
	if code := r.Header.Get(auth.SetupHeader); code != "" && auth.SetupAdmits(ctx, h.db, code) {
		ctx = auth.WithFirstAdministrator(ctx)
	}
	userID, workspaceID, err := h.accounts.ResolveOrProvisionEIDUser(ctx, result.Identity)
	if err != nil {
		flow.giveBack()
		auth.ReportSignInFailure(w, err)
		return
	}
	h.accounts.LinkEIDIdentity(r.Context(), userID, result.Identity)
	token, expiresAt, err := h.authn.IssueSession(r, userID, workspaceID, "eid-app")
	if err != nil {
		flow.giveBack()
		auth.ReportSessionFailure(w, err)
		return
	}
	flow.finished()
	h.recordEIDFinish(r, req.SessionID, req.FlowToken, userID, workspaceID, result.Identity.UserChallenge)
	auth.SetSessionCookie(w, token, expiresAt)
	audit.Record(r.Context(), workspaceID, userID, "auth.eid_app_login_success", "eid", map[string]any{"verified": result.Identity.VerifiedStatus, "method": "eid-app"})
	httpx.JSON(w, http.StatusOK, map[string]any{"state": result.State, "expires_at": expiresAt, "identity": result.Identity})
}
