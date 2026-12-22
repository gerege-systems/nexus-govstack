/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Binding a first sign-in from an external provider to a national identity.
 *
 * Google can say which Google account somebody holds. It cannot say who they
 * are, and this platform's accounts are held by people who have proved that
 * with e-ID. So a Google identity nobody here recognises is not refused any
 * more, and it is not admitted either: it is parked, the person is shown what
 * each side hands over, and they are asked to prove themselves once with e-ID.
 * From then on Google alone is enough, because the link exists.
 *
 * The order matters. Consent is taken before e-ID is touched — a push
 * notification at somebody's phone is not the moment to explain what is about
 * to be shared — and the account is created only when both halves are done, so
 * an abandoned binding leaves nothing behind but a row that expires.
 */

package identity

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/identity/eid"
	eidflow "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/flow"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"

	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/federation"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

// bindingTTL is how long a parked identity stays redeemable. It has to cover
// reading a consent screen and reaching for a phone, and no longer: the row
// holds verified claims about somebody, and one that outlives the attempt is
// just a copy of their identity sitting in a table.
const bindingTTL = 20 * time.Minute

// startIdentityBinding parks a verified provider identity and returns the
// token that names it. The token is shown once, in the redirect; only its
// digest is stored, so the row cannot be replayed out of a database copy.
func (h *Handlers) startIdentityBinding(ctx context.Context, issuer string, identity *federation.Identity) (string, error) {
	buf := make([]byte, 32)
	_, _ = rand.Read(buf)
	token := hex.EncodeToString(buf)

	// The expiry is the database's clock plus bindingTTL: every read of the
	// row compares it with the database's NOW().
	if _, err := h.db.Exec(ctx,
		`INSERT INTO registry.identity_binding_sessions
		     (token_hash, issuer, subject, email, name, claims, expires_at)
		 VALUES ($1,$2,$3,NULLIF($4,''),NULLIF($5,''),$6,NOW() + $7::interval)`,
		secrethash.Hex(token), issuer, identity.Subject,
		identity.Email, identity.Name, claimsJSON(identity.Claims),
		bindingTTL.String()); err != nil {
		return "", err
	}
	return token, nil
}

// The binding's second half, held by the browser that parked it.
//
// The token in the redirect used to be the whole authority, and a URL is a
// thing that can be sent: somebody parks their own Google identity, mails the
// /login/bind link to a citizen, and the citizen's e-ID approval attaches the
// sender's Google account to the citizen's — a way into it from then on. So
// the callback that mints the token also sets a cookie carrying its digest,
// and every binding endpoint requires the two to agree. A link on its own
// then names nothing: the same 404 as a token that never existed, because a
// caller who has the wrong browser has no use for knowing the token is real.
//
// The digest rather than the token, so that the cookie is as useless alone as
// the row is: neither turns back into the `b` a request has to present.
const bindingCookieName = "gerege_bind"

// bindingCookiePath keeps the cookie to the four endpoints that read a
// binding; nothing else on the plane has a reason to see it.
const bindingCookiePath = "/api/v1/auth/identity-binding"

// setBindingCookie hands the browser its half. Attributes as eidflow.SetCookie:
// HttpOnly, Secure in production, Lax because the binding screen's requests
// are same-origin fetches.
func setBindingCookie(w http.ResponseWriter, token string) {
	httpx.SetCookie(w, bindingCookieName, secrethash.Hex(token), bindingCookiePath, int(bindingTTL.Seconds()))
}

// clearBindingCookie forgets it once the binding is spent.
func clearBindingCookie(w http.ResponseWriter) {
	httpx.ClearCookie(w, bindingCookieName, bindingCookiePath)
}

// holdsBindingCookie says whether this browser is the one the token was
// handed to. Constant-time: the cookie's value is a digest of the secret.
func holdsBindingCookie(r *http.Request, token string) bool {
	if strings.TrimSpace(token) == "" {
		return false
	}
	cookie, err := r.Cookie(bindingCookieName)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(secrethash.Hex(token))) == 1
}

// heldBinding is loadBinding for a request: the token has to be presented by
// the browser that was handed it, and a token without its cookie is ErrNoBinding
// before the table is asked — the answer for an unknown token, on purpose.
func (h *Handlers) heldBinding(r *http.Request, token string) (*pendingBinding, error) {
	if !holdsBindingCookie(r, token) {
		return nil, ErrNoBinding
	}
	return h.loadBinding(r.Context(), token)
}

// pendingBinding is one parked identity, as the server holds it.
type pendingBinding struct {
	TokenHash string
	Issuer    string
	Subject   string
	Email     string
	Name      string
	Claims    []byte
	Consented bool
}

// ErrNoBinding covers every reason a token does not name a live binding —
// unknown, spent, or expired. They are one answer on purpose: which of the
// three it is tells a caller something they have no use for.
var ErrNoBinding = errors.New("no sign-in is waiting to be completed")

func (h *Handlers) loadBinding(ctx context.Context, token string) (*pendingBinding, error) {
	if strings.TrimSpace(token) == "" {
		return nil, ErrNoBinding
	}
	hash := secrethash.Hex(token)

	var b pendingBinding
	var email, name *string
	var consentedAt *time.Time
	err := h.db.QueryRow(ctx,
		`SELECT token_hash, issuer, subject, email, name, claims, consented_at
		   FROM registry.identity_binding_sessions
		  WHERE token_hash = $1 AND expires_at > NOW()`, hash).
		Scan(&b.TokenHash, &b.Issuer, &b.Subject, &email, &name, &b.Claims, &consentedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoBinding
	}
	if err != nil {
		return nil, err
	}
	if email != nil {
		b.Email = *email
	}
	if name != nil {
		b.Name = *name
	}
	b.Consented = consentedAt != nil
	return &b, nil
}

// HandleBindingSession describes the pending binding to the screen that has to
// render it.
//
// Unauthenticated by definition — nobody is signed in yet — and the token in
// the query, with the cookie beside it, is the whole authority. What it answers
// with is what the provider said about the person holding that token, which is
// what they are about to be asked to consent to sharing; it discloses nothing
// they did not just supply.
func (h *Handlers) HandleBindingSession(w http.ResponseWriter, r *http.Request) {
	binding, err := h.heldBinding(r, r.URL.Query().Get("b"))
	if err != nil {
		httpx.Error(w, http.StatusNotFound, "no sign-in is waiting to be completed")
		return
	}

	var claims map[string]any
	_ = json.Unmarshal(binding.Claims, &claims)

	httpx.JSON(w, http.StatusOK, map[string]any{
		"provider":  h.BindingProviderName(binding.Issuer),
		"email":     binding.Email,
		"name":      binding.Name,
		"consented": binding.Consented,
		// What the provider actually said, so the consent screen can show it
		// rather than describe it. A person agreeing to share something is
		// entitled to see the thing.
		"claims": claims,
		// What e-ID will be asked for, named here so the same screen can state
		// both halves before either happens.
		"eid_claims": []string{
			"Регистрийн дугаар", "Овог, нэр", "Иргэний бүртгэлийн дугаар",
		},
	})
}

func (h *Handlers) BindingProviderName(issuer string) string {
	if google := h.enabledGoogle(); google != nil && issuer == google.Config().Issuer {
		return google.Config().DisplayName()
	}
	if h.SsoClientEnabled() && issuer == h.ssoClient.Config().Issuer {
		return h.ssoClient.Config().DisplayName()
	}
	if name, ok := ownName(issuer); ok {
		return name
	}
	if name, ok := socialName(issuer); ok {
		return name
	}
	return issuer
}

// HandleBindingConsent records that the person agreed to what the screen
// showed them.
//
// Server-side, and required before e-ID can be started. A consent that lived in
// the browser would be a claim by the caller that they had consented, which is
// not the same thing and not worth recording.
func (h *Handlers) HandleBindingConsent(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Binding string `json:"binding"`
	}
	if httpx.DecodeLimited(r, &req, 8<<10) != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid request body")
		return
	}
	binding, err := h.heldBinding(r, req.Binding)
	if err != nil {
		httpx.Error(w, http.StatusNotFound, "no sign-in is waiting to be completed")
		return
	}
	if _, err := h.db.Exec(r.Context(),
		`UPDATE registry.identity_binding_sessions SET consented_at = NOW()
		  WHERE token_hash = $1 AND consented_at IS NULL`, binding.TokenHash); err != nil {
		slog.Error("could not record a binding consent", "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not record the consent")
		return
	}
	audit.Record(r.Context(), audit.NoWorkspace, audit.Anonymous, "auth.binding_consented", "identity",
		map[string]any{"issuer": binding.Issuer, "email": binding.Email})
	httpx.JSON(w, http.StatusOK, map[string]any{"consented": true})
}

// HandleBindingEIDStart begins the e-ID half, once consent is recorded.
func (h *Handlers) HandleBindingEIDStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Binding    string `json:"binding"`
		NationalID string `json:"national_id"`
		// CallbackURL is the same-device return a phone asks for; used for the
		// QR session under v3 device links only (sameDeviceReturn).
		CallbackURL string `json:"callbackUrl"`
	}
	if httpx.DecodeLimited(r, &req, 8<<10) != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid request body")
		return
	}
	binding, err := h.heldBinding(r, req.Binding)
	if err != nil {
		httpx.Error(w, http.StatusNotFound, "no sign-in is waiting to be completed")
		return
	}
	if !binding.Consented {
		httpx.Error(w, http.StatusForbidden, "the sharing has not been agreed to yet")
		return
	}

	// Not the sign-in prompt, for the QR code as for the push below: the
	// code is drawn on a screen, and a citizen who scans it reads only the
	// prompt before approving.
	//
	// For the push especially: whoever holds a parked binding can type any
	// registration number here, and a push that read "sign in" would ask
	// that citizen to approve something they think they started — while
	// their approval links a Google account they have never seen to their
	// e-ID for good. The prompt names what is being approved and whose
	// account it is.
	text := bindingDisplayText(h.BindingProviderName(binding.Issuer), binding.Email)
	h.startNamedEID(w, r, req.NationalID, req.CallbackURL, text, " during a binding", bindFlowKey)
}

// bindingDisplayText is what the citizen's phone shows for a binding push:
// the action and the account, the address masked — enough for somebody who
// does not recognise it to refuse, and no more of it than that. eidrp cuts it
// at sixty characters.
func bindingDisplayText(provider, email string) string {
	text := strings.TrimSpace(provider) + " бүртгэл холбох"
	if masked := maskedAddress(email); masked != "" {
		text += ": " + masked
	}
	return text
}

// maskedAddress keeps the first two letters of the local part and the domain.
func maskedAddress(email string) string {
	local, domain, ok := strings.Cut(strings.TrimSpace(email), "@")
	if !ok || local == "" || domain == "" {
		return ""
	}
	if runes := []rune(local); len(runes) > 2 {
		local = string(runes[:2])
	}
	return local + "***@" + domain
}

// HandleBindingEIDPoll finishes the binding when e-ID answers.
//
// This is the only place an account is created for a first Google sign-in, and
// it happens after both halves are done: the person agreed to the sharing, and
// e-ID says they are who the registration number belongs to.
func (h *Handlers) HandleBindingEIDPoll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Binding   string `json:"binding"`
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
	binding, err := h.heldBinding(r, req.Binding)
	if err != nil {
		httpx.Error(w, http.StatusNotFound, "no sign-in is waiting to be completed")
		return
	}
	if !binding.Consented {
		httpx.Error(w, http.StatusForbidden, "the sharing has not been agreed to yet")
		return
	}
	// The binding token proves who parked the Google identity, not who
	// started this e-ID session; the flow proves that, once.
	result, flow, ok := h.pollEID(w, r, bindFlowKey(req.SessionID), req.SessionID, req.FlowToken, verifier)
	if !ok {
		return
	}

	// e-ID decides which account this is. A citizen who already has one here is
	// linked to it rather than given a second — which is the case that makes
	// this flow worth having: somebody who signed in with e-ID last month and
	// with Google today is one person, and now the platform knows it.
	userID, workspaceID, err := h.accounts.ResolveOrProvisionEIDUser(r.Context(), result.Identity)
	if err != nil {
		flow.giveBack()
		auth.ReportSignInFailure(w, err)
		return
	}
	h.accounts.LinkEIDIdentity(r.Context(), userID, result.Identity)

	// And the provider identity that started all this, with everything it said.
	var claims map[string]any
	_ = json.Unmarshal(binding.Claims, &claims)
	h.linkSSOIdentity(r.Context(), userID, binding.Issuer, &federation.Identity{
		Subject: binding.Subject,
		Email:   binding.Email,
		Name:    binding.Name,
		Claims:  claims,
		// A binding keeps an address only when the provider vouched for it (social.go).
		EmailVerified: binding.Email != "",
	})

	// Spent. The row held verified claims about somebody and has no further
	// use; leaving it would be leaving a copy of their identity behind.
	if _, err := h.db.Exec(r.Context(),
		`DELETE FROM registry.identity_binding_sessions WHERE token_hash = $1`, binding.TokenHash); err != nil {
		slog.Warn("could not clear a spent binding", "error", err)
	}
	// And the browser's half with it: the row it answered for is gone,
	// whether or not the session below is issued.
	clearBindingCookie(w)

	token, expiresAt, err := h.authn.IssueSession(r, userID, workspaceID, "bind-eid")
	if err != nil {
		// The binding row is already gone, so a retry lands on "no sign-in is
		// waiting"; giving the flow back still keeps the approval usable for a
		// plain e-ID sign-in instead of burning it.
		flow.giveBack()
		auth.ReportSessionFailure(w, err)
		return
	}
	flow.finished()
	auth.SetSessionCookie(w, token, expiresAt)
	audit.Record(r.Context(), workspaceID, userID, "auth.identity_bound", "identity", map[string]any{
		"issuer": binding.Issuer, "email": binding.Email, "verified_by": "eid",
	})
	httpx.JSON(w, http.StatusOK, map[string]any{
		"state": result.State, "expires_at": expiresAt, "bound": true,
	})
}

// SweepExpiredBindings clears abandoned attempts. Nothing depends on a dead
// row being gone promptly — it cannot be redeemed once it has expired — but it
// carries verified claims about a person, so it does not get to sit there.
func (h *Handlers) SweepExpiredBindings(ctx context.Context) {
	if _, err := h.db.Exec(ctx,
		`DELETE FROM registry.identity_binding_sessions WHERE expires_at < NOW()`); err != nil {
		slog.Warn("could not sweep expired identity bindings", "error", err)
	}
	// The e-ID relying party's per-session records age out on the same clock,
	// and so do the flows that tie a session to its client.
	eid.SweepPending(ctx, h.db)
	if h.db != nil {
		eidflow.Sweep(ctx, h.db)
		auth.SweepLoginChallenges(ctx, h.db)
		auth.SweepPasskeyCeremonies(ctx, h.db)
	}
}
