/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package accounts

import (
	"context"
	"log/slog"
	"strconv"
	"strings"

	kerneleid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// The citizen's Gerege number, and the address it gives them.
//
// An account opened by e-ID has no address of its own: the citizen proved who
// they are with a certificate, not with a mailbox. This platform therefore
// invented one — `eid+<32 hex>@identity.invalid` — which was unique, stable and
// unreadable, and which every relying party that federates here received as the
// `email` claim of a real person.
//
// e-ID now returns `person.geID`, the citizen's number in the Gerege register.
// It is the identifier the rest of the ecosystem already uses, so it is both a
// better address and a claim worth handing on in its own right — which is why
// both go downstream (see internal/domain/oauthserver) rather than one standing
// in for the other.

// GeIDDomain is the domain an e-ID account's address is formed under.
//
// Not a mailbox and not routable, exactly as `identity.invalid` was not. What
// changed is that a person reading it can tell whose account it is.
const GeIDDomain = "gemail.com"

// GeIDEmail is the address of the citizen with this Gerege number.
func GeIDEmail(geID int64) string {
	return strconv.FormatInt(geID, 10) + "@" + GeIDDomain
}

// isInventedAddress reports whether an address is one this platform made up for
// an account that never had one, and may therefore be rewritten.
//
// Only the identity.invalid shape. `@gemail.com` used to count too, but it is a
// real public domain, so an address there may be somebody's own mailbox; and an
// account already carrying the Gerege form was opened with its ge_id, so
// rememberGeID has nothing to rewrite on it anyway.
func isInventedAddress(email string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	return strings.HasSuffix(email, "@identity.invalid")
}

// rememberGeID writes the number onto an account that did not have it, and
// upgrades the address that was invented before the number was known.
//
// Only an invented address is rewritten. A citizen who signed up with a real
// mailbox and later linked their e-ID keeps the address they chose: this is
// their account, and a sign-in method is not a reason to rename them.
//
// A failure is logged and swallowed. The sign-in has already succeeded by the
// time this runs, and refusing it now would mean a citizen e-ID approved being
// turned away because a bookkeeping column would not take a value.
func (a *Accounts) rememberGeID(ctx context.Context, userID string, identity *kerneleid.EIDIdentity) {
	if identity == nil || identity.GeID == 0 || userID == "" {
		return
	}
	// On the platform path: the sign-in callers are there already, and the
	// profile's "link my e-ID" (LinkEIDIdentityStrict) arrives bound to the
	// workspace role, which since 00209 updates only the columns a person edits
	// as text — not ge_id. The number comes from the verified identity and
	// the row from the caller's own resolved account, never from a body.
	ctx = nexus.WithoutWorkspace(ctx)
	if _, err := a.db.Exec(ctx,
		`UPDATE registry.users
		    SET ge_id = $2,
		        email = CASE WHEN $3 THEN $4 ELSE email END
		  WHERE id = $1::uuid
		    AND (ge_id IS DISTINCT FROM $2 OR ($3 AND email <> $4))`,
		userID, identity.GeID, isInventedAddressOf(ctx, a, userID), GeIDEmail(identity.GeID)); err != nil {
		slog.Warn("could not record the citizen's Gerege number",
			"user_id", userID, "error", err)
	}
}

// isInventedAddressOf answers the CASE above: may this account's address be
// rewritten? Read rather than inferred, because the answer depends on what is
// in the row and not on how this sign-in arrived.
func isInventedAddressOf(ctx context.Context, a *Accounts, userID string) bool {
	var email string
	if err := a.db.QueryRow(ctx,
		`SELECT email FROM registry.users WHERE id = $1::uuid`, userID).Scan(&email); err != nil {
		return false
	}
	return isInventedAddress(email)
}
