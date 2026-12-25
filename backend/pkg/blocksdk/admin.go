/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package blocksdk

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/appsdk"
)

// ForAdmin lets through an administrator of the workspace that runs the block,
// signed in at the platform. Add such routes only when HasAdmins.
func (b *Block) ForAdmin(next func(http.ResponseWriter, *http.Request, appsdk.Caller)) http.HandlerFunc {
	return b.forCaller(appsdk.Caller.IsAdmin, "only an administrator of the workspace that runs this block", next)
}

// ForMember is ForAdmin for every member of the workspace.
func (b *Block) ForMember(next func(http.ResponseWriter, *http.Request, appsdk.Caller)) http.HandlerFunc {
	return b.forCaller(func(appsdk.Caller) bool { return true }, "only a member of the workspace that runs this block", next)
}

func (b *Block) forCaller(may func(appsdk.Caller) bool, who string, next func(http.ResponseWriter, *http.Request, appsdk.Caller)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		caller, err := b.people.Verify(r.Context(), token)
		switch {
		case token == "" || err != nil:
			w.Header().Set("WWW-Authenticate", "Bearer")
			Fail(w, http.StatusUnauthorized, "UNAUTHORIZED", "sign in again")
		case caller.WorkspaceID != b.workspace || !may(caller):
			Fail(w, http.StatusForbidden, "FORBIDDEN", who)
		default:
			next(w, r, caller)
		}
	}
}

// HasAdmins reports whether the block knows the platform, and so its people.
func (b *Block) HasAdmins() bool { return b.people != nil }

func (b *Block) adminRoutes(r chi.Router) {
	r.Get("/config.json", func(w http.ResponseWriter, _ *http.Request) {
		Answer(w, http.StatusOK, map[string]any{"sdk": b.host + "/app-sdk.js", "host": b.host, "permissions": b.permissions()})
	})
	r.Get("/admin/keys", b.ForAdmin(func(w http.ResponseWriter, r *http.Request, _ appsdk.Caller) {
		all, err := b.clients(r.Context())
		if err != nil {
			Broken(w, r, err)
			return
		}
		Answer(w, http.StatusOK, map[string]any{"keys": all})
	}))
	r.Post("/admin/keys", b.ForAdmin(func(w http.ResponseWriter, r *http.Request, who appsdk.Caller) {
		var body struct {
			Name        string   `json:"name"`
			Permissions []string `json:"permissions"`
		}
		if !Read(w, r, &body) {
			return
		}
		c, key, err := b.AddKey(r.Context(), "user:"+who.UserID, body.Name, body.Permissions...)
		var invalid errInvalid
		switch {
		case errors.As(err, &invalid):
			Fail(w, http.StatusBadRequest, "INVALID_KEY", invalid.Error())
		case err != nil:
			Broken(w, r, err)
		default:
			Answer(w, http.StatusCreated, struct {
				Client
				Key string `json:"key"`
			}{c, key})
		}
	}))
	r.Delete("/admin/keys/{id}", b.ForAdmin(func(w http.ResponseWriter, r *http.Request, who appsdk.Caller) {
		found, err := b.revokeClient(r.Context(), "user:"+who.UserID, chi.URLParam(r, "id"))
		switch {
		case err != nil:
			Broken(w, r, err)
		case !found:
			Fail(w, http.StatusNotFound, "NOT_FOUND", "no such key in use")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	r.Get("/admin/audit", b.ForAdmin(func(w http.ResponseWriter, r *http.Request, _ appsdk.Caller) {
		before, err := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
		if err != nil {
			before = 0
		}
		entries, err := b.auditPage(r.Context(), before, 100)
		if err != nil {
			Broken(w, r, err)
			return
		}
		Answer(w, http.StatusOK, map[string]any{"entries": entries})
	}))
	if b.opts.Web != nil {
		files := http.FileServerFS(b.opts.Web)
		r.Get("/", files.ServeHTTP)
		r.Get("/web/*", http.StripPrefix("/web/", files).ServeHTTP)
		r.Get("/look/{file}", lookFile)
	}
}
