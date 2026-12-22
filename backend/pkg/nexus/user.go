/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import (
	"context"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
)

// UserApp is a module with routes a person reaches for themselves: a
// person-surface app that serves a citizen their own meter, their own bills,
// rather than a workspace's records.
//
// The platform mounts RegisterUserRoutes beside RegisterRoutes, with
// userGate in place of the workspace gate. userGate admits a signed-in
// person who has the app installed for themselves, and re-scopes the request
// to that person alone: no workspace, even when the session has one. A member
// of a workspace that runs the app reaches their own data as a citizen,
// never as the workspace. The database is bound the same way — the workspace
// role with no workspace — so only rows keyed on the person are readable.
type UserApp interface {
	RegisterUserRoutes(r chi.Router, userGate func(http.Handler) http.Handler)
}

// UserIdentity is who e-ID proved the signed-in person to be.
type UserIdentity struct {
	UserID string
	// RegNumber is the registration number e-ID sent, trimmed and upper-case.
	RegNumber string
	// GivenName and Surname are the names e-ID sent, trimmed; empty when it
	// sent none. A module that shows a person by their real name takes it from
	// here, where nobody could have typed it.
	GivenName string
	Surname   string
}

// ErrNoEID is an account that was never proved by e-ID — opened with a
// password, or through a provider that does not name a citizen.
var ErrNoEID = errors.New("nexus: this account has no verified e-ID")

// UserIdentities answers UserOf; the platform provides it.
type UserIdentities interface {
	UserOf(ctx context.Context) (UserIdentity, error)
}

// UserOf returns who e-ID proved the caller to be, or ErrNoEID. It reads the
// caller from ctx and only ever answers for them.
func UserOf(ctx context.Context) (UserIdentity, error) {
	p, err := Capability[UserIdentities]()
	if err != nil {
		return UserIdentity{}, err
	}
	return p.UserOf(ctx)
}
