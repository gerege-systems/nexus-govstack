/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The ways into one account, as one list.
 *
 * Read by the profile screen and asserted by the binding tests, which is why it
 * is here rather than beside either: both are asking this package what it knows
 * about a person, and neither owns the answer.
 */

package identity

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	coreeid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

// LinkedIdentity is one way the person can prove who they are.
// LinkedIdentity is one way into an account.
type LinkedIdentity struct {
	// Kind is "sso" or "eid" — which of the two tables it came from, and so
	// which kind of thing it proves.
	Kind string `json:"kind"`
	// Issuer is the provider's own identifier. Provider is what to call it on
	// screen; they differ because a URL is not a name.
	Issuer   string    `json:"issuer"`
	Provider string    `json:"provider"`
	Subject  string    `json:"subject"`
	Email    string    `json:"email,omitempty"`
	Name     string    `json:"name,omitempty"`
	Surname  string    `json:"surname,omitempty"`
	LinkedAt time.Time `json:"linked_at"`
	LastSeen time.Time `json:"last_seen_at"`
	// Claims is what that provider actually said. It is the person's own, and
	// this is the screen it exists for.
	Claims map[string]any `json:"claims,omitempty"`
	// Removable says whether this one may be unlinked right now. The screen
	// could work this out itself — it has the whole list — but then the rule
	// would live in two places and only one of them would be enforced. The
	// server decides; the button merely reflects the decision.
	Removable bool `json:"removable"`
}

// LinkedIdentities gathers both kinds into one list, newest link first.
//
// They live in two tables because they are two different things — one is a
// national identity, the other an account at a provider — but to the person
// they are one list of ways in, so that is how they arrive.
func (h *Handlers) LinkedIdentities(ctx context.Context, userID string) []LinkedIdentity {
	identities := make([]LinkedIdentity, 0, 2)

	rows, err := h.db.Query(ctx,
		`SELECT issuer, subject, COALESCE(email,''), COALESCE(name,''), claims, linked_at, last_seen_at
		   FROM registry.user_sso_identities WHERE user_id = $1`, userID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var it LinkedIdentity
			var raw []byte
			if err := rows.Scan(&it.Issuer, &it.Subject, &it.Email, &it.Name,
				&raw, &it.LinkedAt, &it.LastSeen); err != nil {
				continue
			}
			it.Kind = "sso"
			it.Provider = h.BindingProviderName(it.Issuer)
			_ = json.Unmarshal(raw, &it.Claims)
			identities = append(identities, it)
		}
		// A read cut short leaves a list that is partial and looks complete:
		// the person would think a way in was gone and link it again.
		if err := rows.Err(); err != nil {
			slog.Warn("could not read every linked provider identity", "error", err)
		}
	} else {
		slog.Warn("could not read linked provider identities", "error", err)
	}

	// Through registry.own_eid_identity (00134): claims is the person's own
	// and no longer a column the workspace role reads across colleagues.
	var eid LinkedIdentity
	var raw []byte
	if err := h.db.QueryRow(ctx,
		`SELECT user_etsi, COALESCE(given_name,''), COALESCE(surname,''), claims, linked_at, last_seen_at
		   FROM registry.own_eid_identity($1::uuid)`, userID).
		Scan(&eid.Subject, &eid.Name, &eid.Surname, &raw, &eid.LinkedAt, &eid.LastSeen); err == nil {
		eid.Kind = "eid"
		eid.Provider = config.EID().Name
		_ = json.Unmarshal(raw, &eid.Claims)
		identities = append(identities, eid)
	}

	// Nobody may remove their last way in. A person whose only identity is the
	// one they are about to detach would be locked out of their own account by
	// a single click — and the account they lose access to may be the one
	// holding their memberships. Two or more, and any single one is expendable.
	removable := len(identities) > 1
	for i := range identities {
		identities[i].Removable = removable
	}

	return identities
}

// EIDUserEtsi is the CA's identifier for the e-ID linked to this account —
// the PNOMN-… key every person endpoint on the CA is addressed by. Empty when
// no e-ID is linked, which the caller must treat as an answer and not an error.
func (h *Handlers) EIDUserEtsi(ctx context.Context, userID string) string {
	var etsi string
	_ = h.db.QueryRow(ctx,
		`SELECT user_etsi FROM registry.user_eid_identities WHERE user_id = $1`, userID).Scan(&etsi)
	return etsi
}

// EIDClient is the relying-party client, so a profile screen can ask the CA
// about the person who is signed in. Nil when e-ID is not wired at all.
func (h *Handlers) EIDClient() coreeid.Client {
	if h.eidSvc == nil {
		return nil
	}
	return h.eidSvc.RP()
}

// HandleListIdentities is GET /me/identities: the account's ways in, newest
// link first.
func (h *Handlers) HandleListIdentities(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"identities": h.LinkedIdentities(r.Context(), claims.UserID)})
}
