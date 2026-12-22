/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package apps

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// ownsClient reports whether the OAuth client an app's manifest names is the
// one the catalogue provisioned for that very app (workspace.oauth2_clients.app_id).
//
// A token minted for a client is accepted by whoever that client is: handing
// it to another app — framed in its tab, or sent to its tools — would let
// that app act at the client's own server in the person's name. The
// catalogue refuses two apps declaring one client (catalog.ValidateCatalog);
// this holds the rule for a client somebody registered by hand, and for a
// catalogue that predates the check.
func (h *Handlers) ownsClient(ctx context.Context, app catalog.CatalogApp) (bool, error) {
	ext := app.Manifest.External
	if ext == nil || ext.SSOClientID == "" {
		return false, nil
	}
	var owner *string
	err := h.db.QueryRow(dbguard.OnPlatformPath(ctx),
		`SELECT app_id FROM workspace.oauth2_clients WHERE client_id = $1`, ext.SSOClientID).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return owner != nil && *owner == app.ID, nil
}
