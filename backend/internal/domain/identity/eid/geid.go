/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package eid

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/gateway"
)

// resolveGeID fills in the citizen's Gerege number when the session did not
// carry it.
//
// e-ID returns `person.geID` on a completed session and internal/platform/eid/rp
// reads it, so this normally does nothing. It is what answers for the two cases
// that remain: an e-ID that has not been upgraded to send the field, and a
// citizen the Gerege register has not been matched to. In both, the number is
// fetched from the register it comes from: geID *is*
// core.gerege.mn's `users.id`, by the e-ID platform's own definition, and a
// lookup by registration number returns the same value e-ID would have handed
// over.
//
// Best effort on purpose. A deployment with no Core token, an unreachable
// register, or a citizen the register does not know all end the same way — no
// geID — and none of them is a reason to fail a sign-in that e-ID has already
// approved.
func resolveGeID(ctx context.Context, identity *EIDIdentity) {
	if identity == nil || identity.GeID != 0 {
		return
	}
	regNumber := strings.TrimSpace(identity.RegNumber)
	if regNumber == "" {
		return
	}
	client := gateway.FromEnv()
	if !client.Configured() {
		return
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	user, err := client.FindUser(lookupCtx, regNumber, "")
	if err != nil {
		if !errors.Is(err, gateway.ErrNotFound) {
			slog.Warn("could not resolve the citizen's Gerege number", "error", err)
		}
		return
	}
	identity.GeID = user.ID
}
