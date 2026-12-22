/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Who may do what inside one workspace.
 *
 * The store beside this answers the question on every request; these are the
 * screens that change the answer — roles, the permissions on them, who holds
 * them.
 */

package access

import (
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Handlers serve the access-control screens and the recovery links.
type Handlers struct {
	db *pgxpool.Pool
	// bus drops one workspace's cached grants everywhere at once. A role
	// edited on one replica is a role every replica must stop believing in.
	bus *cache.Bus
	// authn issues the session a redeemed link ends in, and answers whether the
	// workspace behind it is still open. It also answers whether the
	// workspace has room for one more member, which is what accepting a
	// request to join spends.
	authn *auth.Handlers
	// mail is the relay an invitation's letter goes out on (UseMailer); nil
	// until the host hands one over.
	mail func() Mailer
}

// New builds them. It performs no I/O.
func New(db *pgxpool.Pool, bus *cache.Bus, authn *auth.Handlers) *Handlers {
	return &Handlers{db: db, bus: bus, authn: authn}
}

// forgetGrants drops one workspace's cached permissions everywhere.
func (h *Handlers) forgetGrants(workspaceID string) {
	h.bus.Invalidate(GrantCacheName, WorkspacePrefix(workspaceID))
}
