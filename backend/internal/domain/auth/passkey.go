/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

// Passkeys (WebAuthn): signing in with the device's own lock — fingerprint,
// face, PIN — instead of a password, and without typing who you are.
//
// A passkey is a whole sign-in, not a second factor: the authenticator proves
// possession of the key and, with user verification required, that the
// person unlocked it. So it is offered beside e-ID and the password, and an
// account with a TOTP is not asked for a code after it.
//
// The relying party is this deployment's web origin's host
// (config.WebOrigin), never the request's Host header: a passkey is bound to
// the RP ID it was made for, and one taken from whatever host a request
// claimed would be a passkey for that host. The same RP ID covers every
// subdomain, so the device lines (desktop., kiosk., …) can use it; the origins
// accepted are the web origin and ALLOWED_ORIGINS.
//
// Between begin and finish is a ceremony (migration 00138): five minutes,
// spent once, keyed by the digest of a token the client holds, carrying the
// library's SessionData (the challenge). Registration needs a sign-in from the
// last ten minutes, as enrolling a TOTP does: a stolen session that could add
// its own passkey would have a way in that outlives the session.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

const (
	passkeyCeremonyTTL = 5 * time.Minute
	// PasskeySignInWindow is how recent the sign-in behind a session must be
	// to register a passkey.
	PasskeySignInWindow = 10 * time.Minute
	maxPasskeyName      = 64
	maxPasskeyBody      = 64 << 10
	// PasskeyFailed is the one code every refused passkey sign-in answers:
	// which check failed is for the log, not for whoever is trying.
	PasskeyFailed = "passkey_failed"
)

// StrongSignInMethods are the sign-ins that count as recent proof of the
// person for adding a way in: everything but a device PIN. Session
// auth_method values, as IssueSession records them.
var StrongSignInMethods = []string{"password", "passkey", "eid", "eid-app", "bind-eid", "sso", "google", "apple", "facebook", "x", "github"}

// relyingParty is the WebAuthn configuration for this deployment.
func relyingParty() (*webauthn.WebAuthn, error) {
	web := config.WebOrigin()
	u, err := url.Parse(web)
	if err != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("the web origin %q has no host to be a passkey relying party", web)
	}
	origins := []string{web}
	for _, candidate := range strings.Split(os.Getenv("ALLOWED_ORIGINS"), ",") {
		candidate = strings.TrimRight(strings.TrimSpace(candidate), "/")
		if c, err := url.Parse(candidate); err == nil && candidate != web &&
			(c.Hostname() == u.Hostname() || strings.HasSuffix(c.Hostname(), "."+u.Hostname())) {
			origins = append(origins, candidate)
		}
	}
	return webauthn.New(&webauthn.Config{
		RPID:          u.Hostname(),
		RPDisplayName: config.BrandName(),
		RPOrigins:     origins,
	})
}

// passkeyUser is an account as the WebAuthn library sees it. The user handle
// is the account's id: opaque, stable, and what a discoverable sign-in hands
// back to say whose passkey answered.
type passkeyUser struct {
	id, name, display string
	credentials       []webauthn.Credential
}

func (u *passkeyUser) WebAuthnID() []byte                         { return []byte(u.id) }
func (u *passkeyUser) WebAuthnName() string                       { return u.name }
func (u *passkeyUser) WebAuthnDisplayName() string                { return u.display }
func (u *passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.credentials }

// loadPasskeyUser reads an account and its passkeys.
func (h *Handlers) loadPasskeyUser(ctx context.Context, userID string) (*passkeyUser, error) {
	ctx = nexus.WithoutWorkspace(ctx)
	u := &passkeyUser{id: userID}
	if err := h.db.QueryRow(ctx,
		`SELECT email, name FROM registry.users WHERE id = $1::uuid`, userID).Scan(&u.name, &u.display); err != nil {
		return nil, err
	}
	rows, err := h.db.Query(ctx,
		`SELECT credential FROM registry.user_passkeys WHERE user_id = $1::uuid ORDER BY created_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		var credential webauthn.Credential
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &credential); err != nil {
			return nil, err
		}
		u.credentials = append(u.credentials, credential)
	}
	return u, rows.Err()
}

// openCeremony stores the library's session between begin and finish.
func (h *Handlers) openCeremony(ctx context.Context, userID, purpose string, session *webauthn.SessionData) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	data, err := json.Marshal(session)
	if err != nil {
		return "", err
	}
	var owner any
	if userID != "" {
		owner = userID
	}
	// The expiry is the database's clock plus the ceremony's lifetime:
	// spendCeremony compares it with the database's NOW().
	_, err = h.db.Exec(nexus.WithoutWorkspace(ctx),
		`INSERT INTO registry.passkey_ceremonies (token_hash, user_id, purpose, session, expires_at)
		 VALUES ($1, $2::uuid, $3, $4, NOW() + $5::interval)`,
		secrethash.Hex(token), owner, purpose, data, passkeyCeremonyTTL.String())
	return token, err
}

// spendCeremony consumes a ceremony once and returns its session. userID is
// the account it must belong to, or "" for a sign-in, which belongs to nobody
// yet.
func (h *Handlers) spendCeremony(ctx context.Context, token, userID, purpose string) (*webauthn.SessionData, error) {
	var raw []byte
	err := h.db.QueryRow(nexus.WithoutWorkspace(ctx),
		`UPDATE registry.passkey_ceremonies SET consumed_at = NOW()
		  WHERE token_hash = $1 AND purpose = $2 AND consumed_at IS NULL AND expires_at > NOW()
		    AND user_id IS NOT DISTINCT FROM NULLIF($3, '')::uuid
		 RETURNING session`, secrethash.Hex(token), purpose, userID).Scan(&raw)
	if err != nil {
		return nil, err
	}
	var session webauthn.SessionData
	if err := json.Unmarshal(raw, &session); err != nil {
		return nil, err
	}
	return &session, nil
}

// SweepPasskeyCeremonies drops ceremonies nobody finished.
func SweepPasskeyCeremonies(ctx context.Context, db *pgxpool.Pool) {
	if _, err := db.Exec(nexus.WithoutWorkspace(ctx),
		`DELETE FROM registry.passkey_ceremonies WHERE expires_at < NOW()`); err != nil {
		slog.Warn("could not sweep expired passkey ceremonies", "error", err)
	}
}

// ---------------------------------------------------------------- sign-in

// HandlePasskeyLoginBegin starts a discoverable sign-in: no account named, the
// device offers whichever passkeys it holds for this relying party.
func (h *Handlers) HandlePasskeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	rp, err := relyingParty()
	if err != nil {
		slog.Error("passkeys are not configured", "error", err)
		httpx.Error(w, http.StatusServiceUnavailable, "passkeys are not available on this deployment")
		return
	}
	options, session, err := rp.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		httpx.ServerError(w, r, err, "could not start the passkey sign-in")
		return
	}
	token, err := h.openCeremony(r.Context(), "", "login", session)
	if err != nil {
		slog.Error("could not store a passkey ceremony", "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not start the passkey sign-in")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"ceremony": token, "options": options})
}

// HandlePasskeyLoginFinish checks the device's answer and opens a session for
// the account whose passkey gave it.
func (h *Handlers) HandlePasskeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ceremony   string          `json:"ceremony"`
		Credential json.RawMessage `json:"credential"`
	}
	if err := httpx.DecodeLimited(r, &req, maxPasskeyBody); err != nil || req.Ceremony == "" || len(req.Credential) == 0 {
		httpx.Error(w, http.StatusBadRequest, "invalid passkey sign-in")
		return
	}
	refuse := func(reason string, err error) {
		slog.Info("refused a passkey sign-in", "reason", reason, "error", err)
		telemetry.RecordLogin(telemetry.LoginPasskey, false)
		httpx.JSON(w, http.StatusUnauthorized, map[string]string{
			"error": "the passkey sign-in did not succeed", "code": PasskeyFailed,
		})
	}
	ctx := r.Context()
	session, err := h.spendCeremony(ctx, req.Ceremony, "", "login")
	if err != nil {
		refuse("ceremony", err)
		return
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(req.Credential)
	if err != nil {
		refuse("parse", err)
		return
	}
	rp, err := relyingParty()
	if err != nil {
		refuse("configuration", err)
		return
	}
	var user *passkeyUser
	credential, err := rp.ValidateDiscoverableLogin(func(_, userHandle []byte) (webauthn.User, error) {
		u, err := h.loadPasskeyUser(ctx, string(userHandle))
		user = u
		return u, err
	}, *session, parsed)
	if err != nil || user == nil {
		refuse("validate", err)
		return
	}
	// A counter that went backwards is a copied authenticator answering.
	if credential.Authenticator.CloneWarning {
		audit.Record(ctx, audit.NoWorkspace, audit.Anonymous, "auth.passkey_clone_warning", "user",
			map[string]any{"user_id": user.id})
		refuse("clone warning", nil)
		return
	}
	data, err := json.Marshal(credential)
	if err == nil {
		_, err = h.db.Exec(nexus.WithoutWorkspace(ctx),
			`UPDATE registry.user_passkeys SET credential = $3, last_used_at = NOW()
			  WHERE user_id = $1::uuid AND credential_id = $2`, user.id, credential.ID, data)
	}
	if err != nil {
		// The sign-in is valid; a sign count not written down only weakens the
		// clone check for the next one.
		slog.Error("could not record a passkey's use", "user_id", user.id, "error", err)
	}
	h.finishSignIn(w, r, user.id, user.display, user.name, "passkey", telemetry.LoginPasskey)
}

// ---------------------------------------------------------------- profile

// HandlePasskeyList answers the caller's own passkeys.
func (h *Handlers) HandlePasskeyList(w http.ResponseWriter, r *http.Request) {
	claims, err := UserFromContext(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	rows, err := h.db.Query(nexus.WithoutWorkspace(r.Context()),
		`SELECT id::text, name, created_at, last_used_at FROM registry.user_passkeys
		  WHERE user_id = $1::uuid ORDER BY created_at`, claims.UserID)
	if err != nil {
		httpx.ServerError(w, r, err, "could not read the passkeys")
		return
	}
	type passkey struct {
		ID       string     `json:"id"`
		Name     string     `json:"name"`
		Created  time.Time  `json:"created_at"`
		LastUsed *time.Time `json:"last_used_at"`
	}
	list := []passkey{}
	for rows.Next() {
		var p passkey
		if err := rows.Scan(&p.ID, &p.Name, &p.Created, &p.LastUsed); err != nil {
			rows.Close()
			httpx.ServerError(w, r, err, "could not read the passkeys")
			return
		}
		list = append(list, p)
	}
	rows.Close()
	httpx.JSON(w, http.StatusOK, map[string]any{"passkeys": list})
}

// HandlePasskeyRegisterBegin starts adding a passkey to the caller's account.
func (h *Handlers) HandlePasskeyRegisterBegin(w http.ResponseWriter, r *http.Request) {
	claims, err := UserFromContext(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	fresh, err := h.sessions.SignedInRecently(r.Context(), TokenFromRequest(r), PasskeySignInWindow, StrongSignInMethods)
	if err != nil {
		httpx.ServerError(w, r, err, "could not check the session")
		return
	}
	if !fresh {
		httpx.JSON(w, http.StatusForbidden, map[string]string{
			"error": "adding a passkey needs a fresh sign-in", "code": "fresh_sign_in_required",
		})
		return
	}
	// A sign-in by password (or a social account) adds the first way in, not
	// another one: see SessionStore.MayAddFactor.
	may, err := h.sessions.MayAddFactor(r.Context(), TokenFromRequest(r), claims.UserID)
	if err != nil {
		httpx.ServerError(w, r, err, "could not check the session")
		return
	}
	if !may {
		httpx.JSON(w, http.StatusForbidden, map[string]string{
			"error": "adding a passkey needs a sign-in with a way in you already have", "code": "second_factor_required",
		})
		return
	}
	rp, err := relyingParty()
	if err != nil {
		slog.Error("passkeys are not configured", "error", err)
		httpx.Error(w, http.StatusServiceUnavailable, "passkeys are not available on this deployment")
		return
	}
	user, err := h.loadPasskeyUser(r.Context(), claims.UserID)
	if err != nil {
		httpx.ServerError(w, r, err, "could not read the account")
		return
	}
	exclude := make([]protocol.CredentialDescriptor, 0, len(user.credentials))
	for _, c := range user.credentials {
		exclude = append(exclude, c.Descriptor())
	}
	options, session, err := rp.BeginRegistration(user,
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementRequired,
			UserVerification: protocol.VerificationRequired,
		}),
		webauthn.WithExclusions(exclude))
	if err != nil {
		httpx.ServerError(w, r, err, "could not start adding a passkey")
		return
	}
	token, err := h.openCeremony(r.Context(), claims.UserID, "register", session)
	if err != nil {
		slog.Error("could not store a passkey ceremony", "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not start adding a passkey")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"ceremony": token, "options": options})
}

// HandlePasskeyRegisterFinish stores the passkey the device made.
func (h *Handlers) HandlePasskeyRegisterFinish(w http.ResponseWriter, r *http.Request) {
	claims, err := UserFromContext(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req struct {
		Ceremony   string          `json:"ceremony"`
		Name       string          `json:"name"`
		Credential json.RawMessage `json:"credential"`
	}
	if err := httpx.DecodeLimited(r, &req, maxPasskeyBody); err != nil || req.Ceremony == "" || len(req.Credential) == 0 {
		httpx.Error(w, http.StatusBadRequest, "invalid passkey registration")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "Passkey"
	}
	if utf8.RuneCountInString(name) > maxPasskeyName {
		httpx.Error(w, http.StatusBadRequest, "the name is too long")
		return
	}
	ctx := r.Context()
	session, err := h.spendCeremony(ctx, req.Ceremony, claims.UserID, "register")
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.JSON(w, http.StatusConflict, map[string]string{
			"error": "that took too long; start again", "code": PasskeyFailed,
		})
		return
	}
	if err != nil {
		httpx.ServerError(w, r, err, "could not add the passkey")
		return
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(req.Credential)
	if err != nil {
		httpx.JSON(w, http.StatusBadRequest, map[string]string{"error": "the device's answer could not be read", "code": PasskeyFailed})
		return
	}
	rp, err := relyingParty()
	if err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "passkeys are not available on this deployment")
		return
	}
	user, err := h.loadPasskeyUser(ctx, claims.UserID)
	if err != nil {
		httpx.ServerError(w, r, err, "could not read the account")
		return
	}
	credential, err := rp.CreateCredential(user, *session, parsed)
	if err != nil {
		slog.Info("refused a passkey registration", "user_id", claims.UserID, "error", err)
		httpx.JSON(w, http.StatusBadRequest, map[string]string{"error": "the passkey could not be verified", "code": PasskeyFailed})
		return
	}
	data, err := json.Marshal(credential)
	if err != nil {
		httpx.ServerError(w, r, err, "could not add the passkey")
		return
	}
	// The passkey and its audit row in one transaction, the row last: a way in
	// nobody can trace is not added.
	tx, err := h.db.Begin(nexus.WithoutWorkspace(ctx))
	if err != nil {
		httpx.ServerError(w, r, err, "could not add the passkey")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id string
	if err := tx.QueryRow(ctx,
		`INSERT INTO registry.user_passkeys (user_id, credential_id, credential, name)
		 VALUES ($1::uuid, $2, $3, $4) RETURNING id::text`,
		claims.UserID, credential.ID, data, name).Scan(&id); err != nil {
		httpx.JSON(w, http.StatusConflict, map[string]string{"error": "that passkey is already registered", "code": PasskeyFailed})
		return
	}
	if err := audit.RecordTx(ctx, tx, claims.WorkspaceID, claims.UserID, "profile.passkey_added", "user", map[string]any{"passkey_id": id}); err != nil {
		httpx.ServerError(w, r, err, "could not add the passkey")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		httpx.ServerError(w, r, err, "could not add the passkey")
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]string{"id": id, "name": name})
}

// HandlePasskeyDelete removes one of the caller's own passkeys.
func (h *Handlers) HandlePasskeyDelete(w http.ResponseWriter, r *http.Request) {
	claims, err := UserFromContext(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	// Removing a way in asks what adding one asks: a recent sign-in, made
	// with a way in the account has. A stolen session cookie alone cannot
	// lock the owner out.
	fresh, err := h.sessions.SignedInRecently(r.Context(), TokenFromRequest(r), PasskeySignInWindow, StrongSignInMethods)
	if err != nil {
		httpx.ServerError(w, r, err, "could not check the session")
		return
	}
	may := false
	if fresh {
		if may, err = h.sessions.MayAddFactor(r.Context(), TokenFromRequest(r), claims.UserID); err != nil {
			httpx.ServerError(w, r, err, "could not check the session")
			return
		}
	}
	if !fresh || !may {
		httpx.JSON(w, http.StatusForbidden, map[string]string{
			"error": "removing a passkey needs a fresh sign-in with a way in you have", "code": "fresh_sign_in_required",
		})
		return
	}
	id := chi.URLParam(r, "id")
	ctx := nexus.WithoutWorkspace(r.Context())
	// The removal and its audit row in one transaction, the row last.
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.ServerError(w, r, err, "could not remove the passkey")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx,
		`DELETE FROM registry.user_passkeys WHERE id::text = $1 AND user_id = $2::uuid`, id, claims.UserID)
	if err != nil {
		httpx.ServerError(w, r, err, "could not remove the passkey")
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.Error(w, http.StatusNotFound, "no such passkey")
		return
	}
	if err := audit.RecordTx(ctx, tx, claims.WorkspaceID, claims.UserID, "profile.passkey_removed", "user", map[string]any{"passkey_id": id}); err != nil {
		httpx.ServerError(w, r, err, "could not remove the passkey")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		httpx.ServerError(w, r, err, "could not remove the passkey")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
