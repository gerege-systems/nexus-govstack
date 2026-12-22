/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package me

import (
	"net/http"
	"regexp"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// The bell's endpoints. Every one answers for the signed-in person and
// nobody else; there is no permission because there is nobody to withhold a
// person's own messages from.

// notifyCaller is the account behind the request, or a 401 already written.
func notifyCaller(w http.ResponseWriter, r *http.Request) (string, bool) {
	claims, err := nexus.UserFromContext(r.Context())
	if err != nil || claims.UserID == "" {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return "", false
	}
	return claims.UserID, true
}

// HandleNotifications lists them newest first, in the caller's language.
// ?before=<id> is the next page; next_cursor is empty on the last one.
// ?from=workspace keeps what the session's workspace sent, and nothing else.
func (s *Store) HandleNotifications(w http.ResponseWriter, r *http.Request) {
	userID, ok := notifyCaller(w, r)
	if !ok {
		return
	}
	before := r.URL.Query().Get("before")
	if before != "" && uuid.Validate(before) != nil {
		httpx.Error(w, http.StatusBadRequest, "before must be a notification id")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	from := ""
	if r.URL.Query().Get("from") == "workspace" {
		claims, _ := nexus.UserFromContext(r.Context())
		// A session in no workspace has no workspace to have sent anything: nothing, not everything.
		from = claims.WorkspaceID
		if from == "" {
			from = uuid.Nil.String()
		}
	}
	items, err := s.Notifications(r.Context(), userID, nexus.LocaleFromRequest(r), before, from, limit)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to list notifications")
		return
	}
	next := ""
	if len(items) == limit {
		next = items[len(items)-1].ID
	}
	httpx.JSON(w, http.StatusOK, nexus.ListPage[Notification]{Items: items, NextCursor: next})
}

// HandleUnreadCount is the badge.
func (s *Store) HandleUnreadCount(w http.ResponseWriter, r *http.Request) {
	userID, ok := notifyCaller(w, r)
	if !ok {
		return
	}
	count, err := s.UnreadCount(r.Context(), userID)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to count notifications")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]int{"unread": count})
}

// HandleMarkRead marks one ({id}) or all (read-all). Idempotent; an id that is
// not the caller's marks nothing and is not told apart from one already read.
func (s *Store) HandleMarkRead(w http.ResponseWriter, r *http.Request) {
	userID, ok := notifyCaller(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	if id != "" && uuid.Validate(id) != nil {
		httpx.Error(w, http.StatusBadRequest, "not a notification id")
		return
	}
	if err := s.MarkRead(r.Context(), userID, id); err != nil {
		httpx.ServerError(w, r, err, "failed to mark notifications read")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// HandleEmailMutes is the kinds the caller will not be mailed.
func (s *Store) HandleEmailMutes(w http.ResponseWriter, r *http.Request) {
	userID, ok := notifyCaller(w, r)
	if !ok {
		return
	}
	kinds, err := s.EmailMutes(r.Context(), userID)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read e-mail preferences")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"muted": kinds})
}

// HandleEmailKinds is the kinds of message the caller has had, each with
// whether it comes by e-mail: the profile's «И-мэйлээр ирэх мэдэгдэл».
func (s *Store) HandleEmailKinds(w http.ResponseWriter, r *http.Request) {
	userID, ok := notifyCaller(w, r)
	if !ok {
		return
	}
	kinds, err := s.EmailKinds(r.Context(), userID, nexus.LocaleFromRequest(r))
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read e-mail preferences")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"kinds": kinds})
}

var muteKind = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// HandleEmailMute is PUT to stop mail of a kind and DELETE to resume it.
func (s *Store) HandleEmailMute(w http.ResponseWriter, r *http.Request) {
	userID, ok := notifyCaller(w, r)
	if !ok {
		return
	}
	kind := chi.URLParam(r, "kind")
	if !muteKind.MatchString(kind) {
		httpx.Error(w, http.StatusBadRequest, "not a notification kind")
		return
	}
	if err := s.SetEmailMute(r.Context(), userID, kind, r.Method == http.MethodPut); err != nil {
		httpx.ServerError(w, r, err, "failed to save the e-mail preference")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
