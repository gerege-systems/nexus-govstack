/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package accounts

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	kerneleid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
)

// Pre-registration: a person an administrator files by register number
// before they have ever signed in.
//
// An administrator reaches every workspace, and naming a workspace's first
// admin is their job; they should not have to wait for that person to find the
// public site, which on a fresh install is not open yet (issue #166). The row
// it leaves is the one e-ID sign-in would have written, minus what only the e-ID
// answer knows: the register number, and the ETSI identifier built from it.
// When the person signs in with e-ID, ResolveOrProvisionEIDUser finds them by
// that register number (a row with no civil ID yet) and the e-ID link fills in
// the rest — registry.link_eid_identity already treats a matching register
// number as the same citizen.

var (
	ErrInvalidRegNumber   = errors.New("a register number is two Cyrillic letters and eight digits")
	ErrPreRegisterName    = errors.New("a name is required")
	ErrPreRegisterEmail   = errors.New("that is not an e-mail address")
	ErrPreRegisterEmailIn = errors.New("that e-mail address belongs to another account")
)

var regNumberPattern = regexp.MustCompile(`^[А-ЯЁӨҮ]{2}[0-9]{8}$`)

// NormaliseRegNumber is a register number as it is filed: trimmed, upper case.
func NormaliseRegNumber(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

// PreRegisterEIDUser files a person under their register number. existed
// reports somebody already filed under it — signed in or pre-registered — whose
// id is returned instead. An empty e-mail gets the synthetic address e-ID
// sign-in would have used; the account has no usable password either way.
func (a *Accounts) PreRegisterEIDUser(ctx context.Context, regNumber, name, email string) (userID string, existed bool, err error) {
	reg := NormaliseRegNumber(regNumber)
	if !regNumberPattern.MatchString(reg) {
		return "", false, ErrInvalidRegNumber
	}
	if name = strings.TrimSpace(name); name == "" {
		return "", false, ErrPreRegisterName
	}

	err = a.db.QueryRow(ctx,
		`SELECT user_id::text FROM registry.user_eid_identities WHERE reg_number = $1 OR user_etsi = $2 LIMIT 1`,
		reg, kerneleid.UserEtsi(reg)).Scan(&userID)
	if err == nil {
		return userID, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", false, err
	}

	email = strings.ToLower(strings.TrimSpace(email))
	switch {
	case email == "":
		key := eidAccountKey()
		if key == "" {
			return "", false, errors.New("EID_ACCOUNT_KEY and EID_RP_SECRET are unset, so no account address can be made")
		}
		email = "eid+" + eidLinkingDigest(key, reg)[:32] + "@identity.invalid"
	case !strings.Contains(email, "@"):
		return "", false, ErrPreRegisterEmail
	}

	passwordHash, err := security.UnusablePasswordHash()
	if err != nil {
		return "", false, err
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// DO NOTHING on any conflict: the address is unique twice over (email and
	// lower(email)), and either way it is somebody else's account.
	if err = tx.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, $2, $3)
		 ON CONFLICT DO NOTHING RETURNING id::text`,
		email, passwordHash, name).Scan(&userID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, ErrPreRegisterEmailIn
		}
		return "", false, err
	}
	if err = writeEIDLink(ctx, tx, userID, &kerneleid.EIDIdentity{RegNumber: reg}); err != nil {
		return "", false, err
	}
	return userID, false, tx.Commit(ctx)
}

// preRegistered finds a person an operator filed by register number who has
// not signed in yet: a row with that register number and no civil ID. Only
// the register number the e-ID answer carries is asked about, and only rows
// e-ID has never filled in are found, so a signed-in citizen is never matched
// by register number alone.
func (a *Accounts) preRegistered(ctx context.Context, identity *kerneleid.EIDIdentity) (string, error) {
	reg := NormaliseRegNumber(identity.RegNumber)
	if reg == "" {
		return "", pgx.ErrNoRows
	}
	var userID string
	err := a.db.QueryRow(ctx,
		`SELECT user_id::text FROM registry.user_eid_identities WHERE reg_number = $1 AND civil_id IS NULL`,
		reg).Scan(&userID)
	return userID, err
}

// preRegistrationKey marks an account created by somebody other than the
// person: the access mode closes just-in-time provisioning, not
// pre-registration (auth/accessmode.go).
type preRegistrationKey struct{}

// ProvisionForOperator finds or creates the platform person behind an
// administrator's own e-ID and links the identity to them. It is how a person
// becomes somebody a workspace can name as its first admin before
// the public site has opened (issue #166): the site cannot open without an
// workspace, and a workspace's first admin used to have to sign in to
// the site first. An administrator who approved their own e-ID is pre-registering
// themselves, so the access mode does not apply. The same holds for a person
// who approves their own e-ID on a workspace's admin screen to be named its
// admin (people.handleEID). It answers the person's user id.
func (a *Accounts) ProvisionForOperator(ctx context.Context, identity *kerneleid.EIDIdentity) (string, error) {
	ctx = context.WithValue(ctx, preRegistrationKey{}, true)
	userID, _, err := a.ResolveOrProvisionEIDUser(ctx, identity)
	if err != nil {
		return "", err
	}
	return userID, a.LinkEIDIdentityStrict(ctx, userID, identity)
}
