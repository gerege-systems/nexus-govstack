/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The deployment's administration over HTTP: what a deployment
 * administrator does from inside the shell — its settings, its provider keys, who
 * administers it, and closing a workspace or an account that is being
 * abused — for the people whose registry.users.is_admin is set.
 *
 * Two rules hold for every route here:
 *
 *   - The flag is read from the database on each request, never from the
 *     session's claims: claims.IsAdmin is a role in the current workspace,
 *     a different question.
 *   - Granting, changing and reopening need a fresh sign-in
 *     (nexus.RequireFreshSignIn); revoking, clearing, suspending and locking
 *     do not, because what protects must not be slowed down.
 *
 * Every change writes its audit row in its own transaction.
 */

package admin

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/credentials"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// FreshWindow is how recently an administrator must have signed in to grant
// or change anything: the window the platform's other step-ups use.
const FreshWindow = 10 * time.Minute

// SessionAge is how long after signing in an administrator may keep using
// the administration before signing in again: a working day, as the console
// had, rather than a person's twelve hours.
const SessionAge = 8 * time.Hour

// The stable codes a refusal carries, for the shell to map to its own words.
const (
	CodeNotAdmin          = "admin_required"
	CodeUnknownSetting    = "unknown_setting"
	CodeInvalidValue      = "invalid_value"
	CodeUnknownCredential = "unknown_credential"
	CodeEmptyValue        = "empty_value"
	CodeNoSuchUser        = "no_such_user"
	CodeLastAdmin         = "last_admin"
	// CodeSecondFactor: the administrator signed in with a password alone.
	CodeSecondFactor = "second_factor_required"
)

// Sessions tells the administration how the caller's session was signed in.
type Sessions interface {
	StandingOfCaller(ctx context.Context) (auth.Standing, error)
}

// Settings is what the administration needs of the settings store.
type Settings interface {
	List(ctx context.Context) ([]settings.Value, error)
	History(ctx context.Context, key string) ([]settings.Change, error)
	Set(ctx context.Context, tx pgx.Tx, key, value, by, reason string) error
	Changed(ctx context.Context)
}

// Credentials is what the administration needs of the credential store. It
// can write and clear a key and never read one back.
type Credentials interface {
	List(ctx context.Context) ([]credentials.Status, error)
	Set(ctx context.Context, tx pgx.Tx, name, value, by string) error
	Clear(ctx context.Context, tx pgx.Tx, name, by string) error
	Changed(ctx context.Context)
}

// Handlers serves /api/v1/admin.
type Handlers struct {
	db          *pgxpool.Pool
	settings    Settings
	credentials Credentials
	// forget drops a workspace's cached suspension on every replica
	// (auth.Handlers.ForgetSuspension), so a change is felt at once.
	forget func(workspaceID string)
	// catalog is the app catalogue the deployment's App Store offers from.
	catalog Catalog
	// sessions answers how the caller signed in; nil refuses everyone.
	sessions Sessions
}

// NewHandlers builds an administrator's handlers over the deployment's
// stores — the same ones the running platform reads — and the suspension
// cache's invalidation.
func NewHandlers(db *pgxpool.Pool, s Settings, c Credentials, forget func(workspaceID string), apps Catalog, sessions Sessions) *Handlers {
	return &Handlers{db: db, settings: s, credentials: c, forget: forget, catalog: apps, sessions: sessions}
}

// Routes mounts the administration behind session, the platform's session
// middleware.
func (h *Handlers) Routes(r chi.Router, session func(http.Handler) http.Handler) {
	// The first administrator (setup.go): open to anybody while the deployment
	// has none, and the claim to a fresh e-ID session showing the setup code.
	r.Get("/api/v1/setup", h.HandleSetupStatus)
	r.With(session).Post("/api/v1/setup/claim", h.HandleSetupClaim)

	r.Route("/api/v1/admin", func(ar chi.Router) {
		ar.Use(session, h.Require)
		fresh := nexus.RequireFreshSignIn(FreshWindow)

		ar.Get("/settings", h.HandleListSettings)
		ar.Get("/settings/history", h.HandleSettingsHistory)
		ar.With(fresh).Put("/settings/{key}", h.HandleSetSetting)

		ar.Get("/credentials", h.HandleListCredentials)
		ar.With(fresh).Put("/credentials/{name}", h.HandleSetCredential)
		ar.Delete("/credentials/{name}", h.HandleClearCredential)

		ar.Get("/admins", h.HandleListAdmins)
		ar.With(fresh).Post("/admins", h.HandleGrant)
		ar.Delete("/admins/{id}", h.HandleRevoke)

		ar.Get("/workspaces", h.HandleListWorkspaces)
		ar.Post("/workspaces/{id}/suspension", h.HandleSuspendWorkspace)
		ar.With(fresh).Delete("/workspaces/{id}/suspension", h.HandleResumeWorkspace)

		ar.Get("/apps", h.HandleListStore)
		ar.With(fresh).Put("/apps/{id}", h.HandleOffer)
		ar.With(fresh).Delete("/apps/{id}", h.HandleWithdraw)

		ar.Post("/users/search", h.HandleSearchUsers)
		ar.Post("/users/{id}/lock", h.HandleLockUser)
		ar.With(fresh).Delete("/users/{id}/lock", h.HandleUnlockUser)
	})
}

// Require lets through a deployment administrator whose session is under
// SessionAge old and, unless admin.require_second_factor is off, proved more
// than a password. A phished password alone does not open the deployment.
func (h *Handlers) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, ok := auth.RequireUser(w, r)
		if !ok {
			return
		}
		var admin bool
		if err := h.db.QueryRow(dbguard.OnPlatformPath(r.Context()),
			`SELECT EXISTS (SELECT 1 FROM registry.users WHERE id::text = $1 AND is_admin AND active)`,
			claims.UserID).Scan(&admin); err != nil {
			httpx.ServerError(w, r, err, "could not check who administers this deployment")
			return
		}
		if !admin {
			httpx.ErrorCode(w, http.StatusForbidden, CodeNotAdmin, "forbidden: deployment administrator required")
			return
		}
		if h.sessions == nil {
			httpx.Error(w, http.StatusServiceUnavailable, "the administration cannot tell how you signed in")
			return
		}
		standing, err := h.sessions.StandingOfCaller(r.Context())
		if err != nil {
			httpx.ServerError(w, r, err, "could not read how the administrator signed in")
			return
		}
		if !standing.Found || standing.Age > SessionAge {
			httpx.ErrorCode(w, http.StatusForbidden, nexus.FreshSignInRequiredCode, "sign in again to use the administration")
			return
		}
		if !standing.SecondFactor && settings.Bool(settings.AdminSecondFactor) {
			httpx.ErrorCode(w, http.StatusForbidden, CodeSecondFactor,
				"the administration needs a passkey, e-ID or an authenticator app, not a password alone")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// HandleListSettings: GET /api/v1/admin/settings → {"settings":[…]}.
func (h *Handlers) HandleListSettings(w http.ResponseWriter, r *http.Request) {
	values, err := h.settings.List(dbguard.OnPlatformPath(r.Context()))
	if err != nil {
		httpx.ServerError(w, r, err, "could not read the settings")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"settings": values})
}

// HandleSettingsHistory: GET /api/v1/admin/settings/history[?key=] → {"changes":[…]}.
func (h *Handlers) HandleSettingsHistory(w http.ResponseWriter, r *http.Request) {
	changes, err := h.settings.History(dbguard.OnPlatformPath(r.Context()), r.URL.Query().Get("key"))
	if err != nil {
		httpx.ServerError(w, r, err, "could not read the settings' history")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"changes": changes})
}

// maxReason is platform_settings_history.reason's width.
const maxReason = 4000

// HandleSetSetting: PUT /api/v1/admin/settings/{key} {"value","reason"}.
func (h *Handlers) HandleSetSetting(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	key := chi.URLParam(r, "key")
	spec, known := settings.Lookup(key)
	if !known {
		httpx.ErrorCode(w, http.StatusNotFound, CodeUnknownSetting, "no such setting")
		return
	}
	var req struct {
		Value  string `json:"value"`
		Reason string `json:"reason"`
	}
	if httpx.DecodeLimited(r, &req, 1<<14) != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Reason = strings.TrimSpace(req.Reason)
	// Checked here as well as in Set, so a refusal is a 400 with a code rather
	// than a failure the transaction cannot tell from an outage.
	if spec.Validate(req.Value) != nil || len(req.Reason) > maxReason {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeInvalidValue, "that value is not one this setting accepts")
		return
	}
	ctx := dbguard.OnPlatformPath(r.Context())
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		if err := h.settings.Set(ctx, tx, key, req.Value, claims.UserID, req.Reason); err != nil {
			return err
		}
		return audit.RecordTx(ctx, tx, audit.NoWorkspace, claims.UserID, "admin.setting.changed", key,
			map[string]any{"value": req.Value, "reason": req.Reason})
	})
	if err != nil {
		httpx.ServerError(w, r, err, "could not save the setting")
		return
	}
	h.settings.Changed(ctx)
	httpx.JSON(w, http.StatusOK, map[string]string{"key": key, "value": req.Value})
}

// HandleListCredentials: GET /api/v1/admin/credentials → {"credentials":[…]},
// where each key is, never what it is.
func (h *Handlers) HandleListCredentials(w http.ResponseWriter, r *http.Request) {
	statuses, err := h.credentials.List(dbguard.OnPlatformPath(r.Context()))
	if err != nil {
		httpx.ServerError(w, r, err, "could not read the credentials")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"credentials": statuses})
}

// maxCredential bounds a key as typed: generous for a PEM block, far short of
// anything that is not a key.
const maxCredential = 16 << 10

// HandleSetCredential: PUT /api/v1/admin/credentials/{name} {"value"} → 204.
func (h *Handlers) HandleSetCredential(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	name := chi.URLParam(r, "name")
	if _, known := credentials.Lookup(name); !known {
		httpx.ErrorCode(w, http.StatusNotFound, CodeUnknownCredential, "no such credential")
		return
	}
	var req struct {
		Value string `json:"value"`
	}
	if httpx.DecodeLimited(r, &req, maxCredential+1<<10) != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if strings.TrimSpace(req.Value) == "" || len(req.Value) > maxCredential {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeEmptyValue, "a credential needs a value; clear it instead")
		return
	}
	ctx := dbguard.OnPlatformPath(r.Context())
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		if err := h.credentials.Set(ctx, tx, name, req.Value, claims.UserID); err != nil {
			return err
		}
		return audit.RecordTx(ctx, tx, audit.NoWorkspace, claims.UserID, "admin.credential.set", name, nil)
	})
	if err != nil {
		// The log line carries the error, which names the credential and
		// never its value (credentials.Store.Set); the answer carries neither.
		httpx.ServerError(w, r, err, "could not save the credential")
		return
	}
	h.credentials.Changed(ctx)
	w.WriteHeader(http.StatusNoContent)
}

// HandleClearCredential: DELETE /api/v1/admin/credentials/{name} → 204. The
// deployment falls back to the environment variable, or to having none.
func (h *Handlers) HandleClearCredential(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	name := chi.URLParam(r, "name")
	if _, known := credentials.Lookup(name); !known {
		httpx.ErrorCode(w, http.StatusNotFound, CodeUnknownCredential, "no such credential")
		return
	}
	ctx := dbguard.OnPlatformPath(r.Context())
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		if err := h.credentials.Clear(ctx, tx, name, claims.UserID); err != nil {
			return err
		}
		return audit.RecordTx(ctx, tx, audit.NoWorkspace, claims.UserID, "admin.credential.cleared", name, nil)
	})
	if err != nil {
		httpx.ServerError(w, r, err, "could not clear the credential")
		return
	}
	h.credentials.Changed(ctx)
	w.WriteHeader(http.StatusNoContent)
}

// Admin is one administrator as the list shows them.
type Admin struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`
}

// HandleListAdmins: GET /api/v1/admin/admins → {"admins":[…]}.
func (h *Handlers) HandleListAdmins(w http.ResponseWriter, r *http.Request) {
	rows, err := h.db.Query(dbguard.OnPlatformPath(r.Context()),
		`SELECT id::text, email, name FROM registry.users WHERE is_admin AND active ORDER BY lower(email), id`)
	if err != nil {
		httpx.ServerError(w, r, err, "could not read the administrators")
		return
	}
	admins, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Admin])
	if err != nil {
		httpx.ServerError(w, r, err, "could not read the administrators")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"admins": admins})
}

// HandleGrant: POST /api/v1/admin/admins {"email"} → {"id"}. The person must
// already have an active account.
func (h *Handlers) HandleGrant(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Email string `json:"email"`
	}
	if httpx.DecodeLimited(r, &req, 1<<12) != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid request body")
		return
	}
	id, err := set(r.Context(), h.db, byEmail, req.Email, true, recorded(claims.UserID, "admin.granted"))
	if !h.answered(w, r, err) {
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"id": id})
}

// HandleRevoke: DELETE /api/v1/admin/admins/{id} → 204, unless it would leave
// the deployment with nobody to administer it.
func (h *Handlers) HandleRevoke(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	_, err := set(r.Context(), h.db, byID, chi.URLParam(r, "id"), false, recorded(claims.UserID, "admin.revoked"))
	if !h.answered(w, r, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// answered writes the refusal for a failed grant or revoke and reports whether
// the caller may go on.
func (h *Handlers) answered(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, ErrNoSuchUser):
		httpx.ErrorCode(w, http.StatusNotFound, CodeNoSuchUser, "no active account by that name")
	case errors.Is(err, ErrLastAdmin):
		httpx.ErrorCode(w, http.StatusConflict, CodeLastAdmin, "the last administrator cannot be removed")
	default:
		httpx.ServerError(w, r, err, "could not change who administers this deployment")
	}
	return false
}

// recorded is the audit row of a grant or a revoke, by actor, about the
// account changed.
func recorded(actor, action string) record {
	return func(ctx context.Context, tx pgx.Tx, id string) error {
		return audit.RecordTx(ctx, tx, audit.NoWorkspace, actor, action, id, nil)
	}
}
