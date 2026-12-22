/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package pgerr names the few PostgreSQL failures a handler answers
// differently from "something went wrong".
//
// A unique violation is somebody asking for a name that is taken — a 409 with
// words they can act on. A foreign-key violation is a reference to something
// that is not there. Everything else is ours: logged with context and answered
// with a generic 500, because the text of a database error describes the
// schema and never belongs in a response.
//
// errors.As rather than a type assertion, so a pgconn error wrapped with %w on
// its way up is still recognised.
package pgerr

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

// SQLSTATE codes this package matches on.
const (
	uniqueViolation      = "23505"
	stringDataRightTrunc = "22001"
)

func asPg(err error) *pgconn.PgError {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr
	}
	return nil
}

// IsUniqueViolation reports whether err is (or wraps) a 23505.
func IsUniqueViolation(err error) bool {
	pgErr := asPg(err)
	return pgErr != nil && pgErr.Code == uniqueViolation
}

// IsValueTooLong is a string wider than its varchar column (22001). It is the
// caller's input at fault, so it maps to 400 — as a backstop behind validating
// the length at the boundary, not instead of it.
func IsValueTooLong(err error) bool {
	pgErr := asPg(err)
	return pgErr != nil && pgErr.Code == stringDataRightTrunc
}
