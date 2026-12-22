/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package apps

import (
	"context"
	"errors"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// UserIdentities is nexus.UserOf for a person app: the registration number
// and the names e-ID sent when it linked the caller's account.
//
// The read goes through registry.own_eid_identity (00134), which answers only
// for the person the connection is bound to; reg_number is not readable on the
// workspace role otherwise.
func UserIdentities(db *pgxpool.Pool) nexus.UserIdentities { return userIdentities{db} }

type userIdentities struct{ db *pgxpool.Pool }

func (p userIdentities) UserOf(ctx context.Context) (nexus.UserIdentity, error) {
	claims, err := nexus.UserFromContext(ctx)
	if err != nil {
		return nexus.UserIdentity{}, err
	}
	var reg, given, surname string
	err = p.db.QueryRow(ctx,
		`SELECT COALESCE(reg_number, ''), COALESCE(given_name, ''), COALESCE(surname, '')
		   FROM registry.own_eid_identity($1::uuid)`, claims.UserID).Scan(&reg, &given, &surname)
	if errors.Is(err, pgx.ErrNoRows) {
		return nexus.UserIdentity{}, nexus.ErrNoEID
	}
	if err != nil {
		return nexus.UserIdentity{}, err
	}
	reg = strings.ToUpper(strings.TrimSpace(reg))
	if reg == "" {
		return nexus.UserIdentity{}, nexus.ErrNoEID
	}
	return nexus.UserIdentity{UserID: claims.UserID, RegNumber: reg,
		GivenName: strings.TrimSpace(given), Surname: strings.TrimSpace(surname)}, nil
}
