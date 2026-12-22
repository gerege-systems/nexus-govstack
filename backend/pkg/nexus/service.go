/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * What the platform lends a module, and how a module answers.
 *
 * module.go says what a module *is*; this file says what it may *use*. The two
 * halves are the whole contract: a module that can be registered but has no way
 * to read a row, name its caller or refuse a request is a module that can only
 * be declared, not written.
 *
 * The surface here is small on purpose, and it is small because it was measured
 * rather than designed. Across the fourteen modules the platform then carried
 * (they have since moved to their own repositories), the entire demand on the
 * platform was: write a JSON response (420 call sites), find out which
 * workspace and which person the request belongs to (94), refuse it if
 * a permission is missing (24), record that something happened (41), and query
 * the database. Everything else those modules import — the report engine, the
 * catalogue, the state-registry clients, the SSO provider — is either a
 * subsystem in its own right or a specialised rail, and neither belongs in the
 * first version of a contract that cannot be narrowed later.
 *
 * The implementations stay in internal/. What is here is the interface, the two
 * functions with no state to hide, and the sinks the platform installs at
 * startup.
 */

package nexus

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

// ---------------------------------------------------------------- responses

// JSON writes value as the whole response body.
//
// An encoding failure is logged rather than returned: the status line and
// headers are already on the wire by the time Encode runs, so there is no
// second answer left to give and a caller could do nothing with the error.
func JSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		slog.Error("failed to encode JSON response", "status", status, "error", err)
	}
}

// Error answers with {"error": message}.
//
// message is encoded rather than interpolated. Handlers used to build the body
// by concatenating a permission code or a failure reason into a JSON literal,
// which produced invalid JSON the moment the value contained a quote, a
// backslash or a newline — and the client saw a parse error instead of the
// reason it was refused.
func Error(w http.ResponseWriter, status int, message string) {
	JSON(w, status, map[string]string{"error": message})
}

// -------------------------------------------------------------------- wiring

// Platform is what a module is handed when it is built.
//
// One argument rather than four, because the list will grow and a constructor
// signature that changes every time the platform lends a module something new
// is a signature every distribution has to chase. A module takes what it needs
// in its constructor and keeps that:
//
//	func New(p nexus.Platform) *Module {
//	    m := &Module{db: p.DB(), perms: p.Permissions()}
//	    nexus.Register(m)
//	    return m
//	}
type Platform interface {
	// DB is the workspace-scoped database handle.
	DB() DB
	// Permissions answers what a person may do, for RequirePermission.
	Permissions() PermissionStore
}

// NewPlatform assembles a Platform from its parts.
//
// Two callers have it: a test that builds one module without starting a server,
// and a distribution's main.go that assembles its own runtime. Both would
// otherwise have to declare a four-line type of their own, which is four lines
// that stop compiling the day this interface grows a method — the exact churn
// the single-argument constructor was meant to avoid.
func NewPlatform(db DB, permissions PermissionStore) Platform {
	return staticPlatform{db: db, permissions: permissions}
}

type staticPlatform struct {
	db          DB
	permissions PermissionStore
}

func (p staticPlatform) DB() DB                       { return p.db }
func (p staticPlatform) Permissions() PermissionStore { return p.permissions }
