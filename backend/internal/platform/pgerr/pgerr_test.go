/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package pgerr

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestClassifiesWrappedPostgresErrors(t *testing.T) {
	unique := fmt.Errorf("create role: %w", &pgconn.PgError{Code: "23505", ConstraintName: "roles_workspace_id_code_key"})
	foreign := fmt.Errorf("assign: %w", &pgconn.PgError{Code: "23503", ConstraintName: "member_roles_role_id_fkey"})
	other := &pgconn.PgError{Code: "42501"}

	if !IsUniqueViolation(unique) || IsUniqueViolation(foreign) || IsUniqueViolation(other) {
		t.Error("IsUniqueViolation must match 23505 and only 23505")
	}
}

func TestNonPostgresErrorsAreNothing(t *testing.T) {
	for _, err := range []error{nil, errors.New("23505"), fmt.Errorf("wrapped: %w", errors.New("x"))} {
		if IsUniqueViolation(err) {
			t.Errorf("%v was classified as a PostgreSQL error", err)
		}
	}
}
