/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package emailverify

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// AsEmailVerifier lends the rail to a module as nexus.EmailVerifier.
//
// The same Send and Check the portal's /verify routes call, with the same
// guard in front of Check: another workspace's verification is refused before
// an attempt is spent on it, and says no more than a spent code
// (HandleVerifyCheck). What the adapter adds is the translation — a module
// reads nexus's errors, not this package's, so that the provider behind the
// rail can change without a distribution noticing.
func AsEmailVerifier(s *Service) nexus.EmailVerifier { return verifier{s} }

type verifier struct{ s *Service }

func (verifier) Enabled() bool { return Configured() }

func (v verifier) Send(ctx context.Context, workspaceID string, req nexus.EmailVerificationRequest) (nexus.EmailVerification, error) {
	// Checked here rather than left to Send, whose "a workspace is required" is an
	// InvalidError and would reach the module as the person's bad address.
	if strings.TrimSpace(workspaceID) == "" {
		return nexus.EmailVerification{}, errors.New("email verification: a workspace is required")
	}
	source := nexus.AppID(ctx)
	if source == "" {
		source = "module"
	}
	sent, err := v.s.Send(ctx, workspaceID, Request{
		Email: req.Email, Purpose: req.Purpose, Source: source, ClientIP: req.ClientIP,
	})
	if err != nil {
		return nexus.EmailVerification{}, moduleError(err)
	}
	return asModuleVerification(sent), nil
}

func (v verifier) Check(ctx context.Context, workspaceID, verificationID, code string) (nexus.EmailVerification, error) {
	owner, err := v.s.WorkspaceOf(ctx, verificationID)
	if err != nil {
		return nexus.EmailVerification{}, moduleError(err)
	}
	if strings.TrimSpace(workspaceID) == "" || owner != workspaceID {
		return nexus.EmailVerification{}, nexus.ErrEmailCodeSpent
	}
	checked, err := v.s.Check(ctx, verificationID, code)
	if err != nil {
		return nexus.EmailVerification{}, moduleError(err)
	}
	return asModuleVerification(checked), nil
}

func asModuleVerification(v *Verification) nexus.EmailVerification {
	return nexus.EmailVerification{
		ID: v.ID, Email: v.Email, Purpose: v.Purpose,
		Verified: v.Status == StatusVerified, ExpiresAt: v.ExpiresAt, VerifiedAt: v.VerifiedAt,
	}
}

// moduleError maps this package's errors onto nexus's. Anything it does not
// name — a database failure — is passed through wrapped, so a module answers
// it as the 500 it is rather than as one of the caller's mistakes.
func moduleError(err error) error {
	var invalid *InvalidError
	var limited *RateLimitedError
	switch {
	case errors.As(err, &limited):
		return &nexus.EmailRateLimitedError{RetryAfter: limited.RetryAfter}
	case errors.As(err, &invalid):
		return fmt.Errorf("%w: %s", nexus.ErrEmailInvalid, invalid.Error())
	case errors.Is(err, ErrWrongCode):
		return nexus.ErrEmailCodeWrong
	case errors.Is(err, ErrCodeSpent):
		return nexus.ErrEmailCodeSpent
	case errors.Is(err, ErrNotConfigured), errors.Is(err, ErrUnauthorizedKey), errors.Is(err, ErrUpstream):
		return fmt.Errorf("%w: %w", nexus.ErrEmailVerificationUnavailable, err)
	}
	return fmt.Errorf("email verification: %w", err)
}
