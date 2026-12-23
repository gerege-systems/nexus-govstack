/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

import (
	"net"
	"net/http"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
)

// HandleDevLogin signs in as the demo account without a password, on a
// developer's own machine. Its route is only mounted where
// config.DevLoginEnabled, and it asks again: the platform listens on every
// address, so a caller from elsewhere on the network is refused too.
func (h *Handlers) HandleDevLogin(w http.ResponseWriter, r *http.Request) {
	caller := net.ParseIP(security.ClientIP(r))
	if !config.DevLoginEnabled() || caller == nil || !caller.IsLoopback() {
		httpx.Error(w, http.StatusNotFound, "not found")
		return
	}
	var userID, name string
	if err := h.db.QueryRow(r.Context(),
		`SELECT id::text, name FROM registry.users WHERE email = $1 AND active`, config.DemoEmail).Scan(&userID, &name); err != nil {
		httpx.ServerError(w, r, err, "the demo account is not there")
		return
	}
	// A password sign-in with the typing left out: the account's password is
	// published (server/seed.go), so the session is worth what that one is.
	h.finishSignIn(w, r, userID, name, config.DemoEmail, "password", telemetry.LoginPassword)
}
