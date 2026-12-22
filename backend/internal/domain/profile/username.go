/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A person's own username, on the workspace plane.
 *
 * Chosen by the person, from their profile, and only ever their own — the
 * session decides whose, as everywhere in this package. It signs in wherever
 * the e-mail address does (auth.HandleLogin takes either), so its shape keeps
 * the two apart: lower case, no "@", the same pattern migration 00122's CHECK
 * holds the column to.
 */

package profile

import (
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/pgerr"
)

// usernamePattern is migration 00122's users_username_shape: 3–32 characters
// of a-z, 0-9, ".", "_", "-", starting with a letter or digit.
var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,31}$`)

// NormalizeUsername lower-cases and trims a typed username, and reports
// whether the result is one the column accepts.
func NormalizeUsername(typed string) (string, bool) {
	username := strings.ToLower(strings.TrimSpace(typed))
	return username, usernamePattern.MatchString(username)
}

// HandleSetUsername sets or changes the caller's own username.
func (h *Handlers) HandleSetUsername(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Username string `json:"username"`
	}
	if err := httpx.DecodeLimited(r, &body, 1<<10); err != nil {
		httpx.Error(w, http.StatusBadRequest, "could not read the request")
		return
	}
	username, ok := NormalizeUsername(body.Username)
	if !ok {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{
			"error": "a username is 3–32 characters of a-z, 0-9, dot, underscore or hyphen",
			"code":  "username_invalid",
		})
		return
	}

	ctx := r.Context()
	if _, err := h.db.Exec(ctx,
		`UPDATE registry.users SET username = $2 WHERE id = $1`, claims.UserID, username); err != nil {
		if pgerr.IsUniqueViolation(err) {
			httpx.JSON(w, http.StatusConflict, map[string]any{"error": "that username is taken", "code": "username_taken"})
			return
		}
		slog.Error("could not save a username", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not save the username")
		return
	}

	audit.Record(ctx, claims.WorkspaceID, claims.UserID, "profile.username_changed", "user",
		map[string]any{"username": username})
	httpx.JSON(w, http.StatusOK, map[string]string{"status": "saved", "username": username})
}
