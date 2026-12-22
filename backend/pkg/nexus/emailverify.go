/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import (
	"context"
	"errors"
	"time"
)

// ------------------------------------------------------ email verification

// EmailVerifier proves that somebody controls an email address: it has a
// six-digit code mailed there and checks the code the person types back.
//
// It is the platform's own rail (internal/domain/emailverify, the hosted
// service at verify.gecloud.mn), the one invitations, password resets and the
// portal's /verify routes already use, lent to a module rather than rebuilt by
// it. A module holds no mailbox credential, composes no message and owns no
// sender address — a distribution's merchant onboarding asking "is this support
// address really yours?" was the first that could not reach it.
//
// Every verification belongs to one workspace. Send records it under
// workspaceID; Check refuses one that belongs to any other workspace before an
// attempt is spent, and answers it exactly as a spent code — another
// workspace's id tells the caller nothing. The module that asked is recorded
// as the source (AppID of the request), and Purpose is the module's own label,
// carried back and into the audit trail but never interpreted.
//
// Budgets are the platform's: a per-workspace allowance and a pause between
// codes to one address (*EmailRateLimitedError), plus five attempts per code.
// A module puts its own nexus.RateLimit in front of the route as well.
type EmailVerifier interface {
	// Enabled reports whether this deployment can send at all — false when no
	// key is configured (EMAIL_VERIFY_API_KEY or the stored
	// email.verify_api_key). Send then answers ErrEmailVerificationUnavailable.
	Enabled() bool
	// Send has a code mailed to req.Email, recorded under workspaceID.
	Send(ctx context.Context, workspaceID string, req EmailVerificationRequest) (EmailVerification, error)
	// Check confirms verificationID with code, once. A verification that is
	// confirmed, expired, out of attempts, unknown or another workspace's
	// answers ErrEmailCodeSpent; a code the service did not accept answers
	// ErrEmailCodeWrong and spends an attempt.
	Check(ctx context.Context, workspaceID, verificationID, code string) (EmailVerification, error)
}

// EmailVerificationRequest is what a module asks for. Only Email is required.
type EmailVerificationRequest struct {
	Email string
	// Purpose is the module's label ("support_contact"), at most 64 bytes.
	Purpose string
	// ClientIP is recorded for the audit trail (nexus.ClientIP of the request).
	ClientIP string
}

// EmailVerification is one request, as the platform keeps it.
type EmailVerification struct {
	ID string `json:"id"`
	// Email is the address as the platform normalised it (trimmed, lower-cased)
	// — keep this one, not the text the caller sent.
	Email      string     `json:"email"`
	Purpose    string     `json:"purpose,omitempty"`
	Verified   bool       `json:"verified"`
	ExpiresAt  time.Time  `json:"expires_at"`
	VerifiedAt *time.Time `json:"verified_at,omitempty"`
}

var (
	// ErrEmailVerificationUnavailable is the rail being unable to send: no key,
	// the service refusing the key, or the service down. Answer 503; nothing
	// the caller did.
	ErrEmailVerificationUnavailable = errors.New("nexus: email verification is unavailable")
	// ErrEmailInvalid is an address the platform will not write to. Answer 400.
	ErrEmailInvalid = errors.New("nexus: the email address is not valid")
	// ErrEmailCodeWrong is a code the service did not accept. The attempt is spent.
	ErrEmailCodeWrong = errors.New("nexus: that code is not right")
	// ErrEmailCodeSpent covers a verification that is confirmed, expired, out of
	// attempts, unknown or another workspace's — one answer for all of them.
	ErrEmailCodeSpent = errors.New("nexus: this code is no longer valid; ask for a new one")
)

// EmailRateLimitedError is a send refused by the platform's budget. Answer 429
// with Retry-After.
type EmailRateLimitedError struct {
	RetryAfter time.Duration
}

func (e *EmailRateLimitedError) Error() string {
	return "nexus: too many verification codes; try again in " + e.RetryAfter.Round(time.Second).String()
}

// EmailVerifications returns the platform's email verification rail.
func EmailVerifications() (EmailVerifier, error) { return Capability[EmailVerifier]() }
