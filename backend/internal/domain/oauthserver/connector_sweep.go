/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Registration is open (connector.go), so the clients table gains a row for
// anybody who posts a well-formed body. The budget bounds how fast; this is
// what takes the rows away again.
//
// "Never used" is read from what is already stored, and all of it has to
// agree before a row goes:
//
//   - last_used_at is NULL. Every token exchange sets it (TouchClient), but as
//     a best effort — a failed write there is logged and the token still
//     issued — so on its own it is a strong hint, not proof.
//   - No token, live or dead, names the client. An assistant's first exchange
//     mints a refresh token that lives thirty days and is kept a day past
//     that (DeleteExpired).
//   - Nobody has consented to it. Consent comes before the first code, and
//     the row stays until the person withdraws it.
//   - No authorization code is outstanding for it.
//
// A registration that somebody approved and never finished connecting is
// therefore kept: a person said yes to it. What goes is a registration nothing
// in the database refers to, after ConnectorUnusedRetention.
//
// Which clients are assistants' is the id's prefix, as everywhere else
// (dynamicallyRegistered). created_by and app_id are both NULL for a client
// that registered itself; they are asked for as well so that a client some
// other path created under a similar name is never this sweep's to remove.

// execer is the one call the sweep makes. A pool in production; a transaction
// in the test that runs it as the API's own database role.
type execer interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

// DeleteUnusedConnectors removes assistants' registrations older than
// unusedFor that were never used, and reports how many went.
func (s *Store) DeleteUnusedConnectors(ctx context.Context, unusedFor time.Duration) (int64, error) {
	return deleteUnusedConnectors(ctx, s.db, unusedFor)
}

func deleteUnusedConnectors(ctx context.Context, db execer, unusedFor time.Duration) (int64, error) {
	// The age is measured on the database's clock, the one created_at was
	// written with.
	tag, err := db.Exec(ctx, `
		DELETE FROM workspace.oauth2_clients c
		 WHERE starts_with(c.client_id, $1::text)
		   AND c.created_by IS NULL
		   AND c.app_id IS NULL
		   AND c.last_used_at IS NULL
		   AND c.created_at < NOW() - $2::interval
		   AND NOT EXISTS (SELECT 1 FROM workspace.oauth2_tokens t WHERE t.client_id = c.client_id)
		   AND NOT EXISTS (SELECT 1 FROM workspace.oauth2_consents g WHERE g.client_id = c.client_id)
		   AND NOT EXISTS (SELECT 1 FROM workspace.oauth2_authorization_codes a WHERE a.client_id = c.client_id)`,
		connectorPrefix, unusedFor.String())
	if err != nil {
		return 0, fmt.Errorf("delete unused assistant registrations: %w", err)
	}
	return tag.RowsAffected(), nil
}
