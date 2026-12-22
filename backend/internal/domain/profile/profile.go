/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package profile is what a person and a workspace say about themselves.
//
// Two screens and two tables: the person's own preferences on their account,
// and the workspace's legal profile — the registration number, the address,
// the contact somebody at a registry would use. Both are edited by whoever they
// belong to, which is what makes them this plane's rather than /admin's.
package profile

import (
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/identity"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Handlers serve both screens.
type Handlers struct {
	db       *pgxpool.Pool
	sessions *auth.SessionStore
	// identity answers the "ways in" half of a person's profile: which
	// providers this account signs in through. The list is identity's to keep
	// and this screen's to show.
	identity *identity.Handlers
	// mail is the deployment's relay, for the codes an address change sends
	// (email.go); nil, or nil from it, when there is none.
	mail func() Mailer
}

// New builds them. It performs no I/O.
func New(db *pgxpool.Pool, sessions *auth.SessionStore, ids *identity.Handlers) *Handlers {
	return &Handlers{db: db, sessions: sessions, identity: ids}
}
