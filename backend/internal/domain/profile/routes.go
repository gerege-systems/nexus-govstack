/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package profile

import (
	"net/http"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/go-chi/chi/v5"
)

// Routes are both screens' routes, inside the authenticated group.
//
// login is the sign-in budget, shared with /auth/login because a guessed
// "current" password is the same attack. requireAdmin is passed in rather than
// reached for: these handlers hold no sign-in package of their own, and a
// guard is all they need from it.
func (h *Handlers) Routes(r chi.Router, login, requireAdmin func(http.Handler) http.Handler) {
	// A password, a username and the second step for them are ways in that the core ships off (e-ID is
	// the way in): their routes answer only where a distribution switched auth.username_login on. Taking
	// the second step off stays open, so nobody is left holding one they cannot remove.
	// The caller's own password, and only the caller's own — see
	// password.go for why the current one is asked for. Rate-limited
	// like every other credential route: a guessed "current" password
	// is exactly what /auth/login is guarded against.
	r.With(login).Post("/me/authentication/password", auth.RequireSignInMethod(auth.MethodUsername, h.HandleChangePassword))
	// The caller's own username, which signs in wherever the e-mail
	// address does — see username.go.
	r.With(login).Put("/me/username", auth.RequireSignInMethod(auth.MethodUsername, h.HandleSetUsername))
	// The caller's own e-mail address, proven by a code mailed to the new one
	// — see email.go. On the sign-in budget: confirming takes a code.
	r.Get("/me/email", h.HandleGetEmail)
	r.With(login).Post("/me/email/start", h.HandleStartEmailChange)
	r.With(login).Post("/me/email/confirm", h.HandleConfirmEmailChange)
	// The caller's own phone number, proven by a code sent to it by SMS — see
	// phone.go. On the sign-in budget like the address: confirming takes a code.
	r.Get("/me/phone", h.HandleGetPhone)
	r.With(login).Post("/me/phone/start", h.HandleStartPhone)
	r.With(login).Post("/me/phone/confirm", h.HandleConfirmPhone)
	r.Delete("/me/phone", h.HandleRemovePhone)
	// The caller's own second factor for password sign-in — see
	// twofactor.go. On the sign-in budget: confirm and disable take a code.
	r.Get("/me/authentication/totp", h.HandleTwoFactorStatus)
	r.With(login).Post("/me/authentication/totp/setup", auth.RequireSignInMethod(auth.MethodUsername, h.HandleTwoFactorSetup))
	r.With(login).Post("/me/authentication/totp/confirm", auth.RequireSignInMethod(auth.MethodUsername, h.HandleTwoFactorConfirm))
	r.With(login).Post("/me/authentication/totp/disable", h.HandleTwoFactorDisable)
	// A new set of recovery codes, behind a current code like disable.
	r.With(login).Post("/me/authentication/totp/recovery-codes", h.HandleRecoveryCodesRegenerate)
	// What the signed-in person prefers, wherever they are. No
	// permission: these are the caller's own settings, and a person who
	// cannot read their own language preference has nothing to be
	// protected from. It used to be an endpoint of the workspace
	// app, which made a person's language something their employer
	// could uninstall.
	r.Get("/me/preferences", h.HandleGetPreferences)
	r.Put("/me/preferences", h.HandleUpdatePreferences)

	// The workspace's own legal identity. A platform route rather
	// than an app one: the shell and the SSO consent screen
	// both read it, and neither has an opinion about
	// which apps this workspace installed. Reading is open to any member —
	// the name is on the sidebar already; writing is administrative,
	// because these fields print on documents.
	r.Get("/workspace", h.HandleGetWorkspaceProfile)
	// The workspace's limits and where it stands against them (workspace_plan.go): any member.
	r.Get("/workspace/plan", h.HandleWorkspacePlan)
	r.With(requireAdmin).Put("/workspace", h.HandleUpdateWorkspaceProfile)
}
