/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Asking somebody for a link, from either plane.
 *
 * The rail itself belongs to the workspace plane — internal/domain/emailverify
 * owns the table, the provider call and the page a click lands on. What is here
 * is only what a caller outside that plane has to name to send through it
 * without importing the plane.
 *
 * So this is the shape of the request, the shape of the answer, and the two
 * pieces of configuration that decide whether either is possible. Nothing here
 * sends anything.
 */

package mailrail

import (
	"context"
	"errors"
	"net/mail"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/credentials"
)

// Status mirrors the CHECK constraint on email_verifications.
type Status string

const (
	StatusPending  Status = "PENDING"
	StatusVerified Status = "VERIFIED"
	StatusExpired  Status = "EXPIRED"
)

// Verification is one link this platform asked for.
//
// It holds no code: the code is the provider's, and lives only in the mail.
// The person types it back on this platform, and the service checks it
// (emailverify.Service.Check) against the request id stored with the row.
type Verification struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	// Source names who asked: an app module id, or "portal".
	Source     string     `json:"source"`
	Purpose    string     `json:"purpose,omitempty"`
	Email      string     `json:"email"`
	Status     Status     `json:"status"`
	ExpiresAt  time.Time  `json:"expires_at"`
	VerifiedAt *time.Time `json:"verified_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// Request is what a caller asks for. Every field except Email is optional.
type Request struct {
	Email string

	// Purpose is the caller's own label — "signup", "contact_invite" — carried
	// into the audit trail and back to the caller. It is not interpreted.
	Purpose string

	// Source names who asked. Empty is recorded as "platform".
	Source string

	// ClientIP is recorded for the audit trail. Empty is fine.
	ClientIP string
}

// Sender is the rail as a caller outside the plane names it, satisfied by
// *emailverify.Service.
type Sender interface {
	Send(ctx context.Context, workspaceID string, req Request) (*Verification, error)
}

// Configured reports whether a key was supplied, so that anything can be sent
// at all. Read on every call, from the stored credential or else
// EMAIL_VERIFY_API_KEY: a key set without restarting is a key that was meant.
func Configured() bool { return credentials.Get(credentials.EmailVerifyAPIKey) != "" }

// PlainAddress accepts one plain address and returns it lowercased.
//
// A display name ("Ops <ops@example.com>") is refused rather than unwrapped.
// The address is handed to a sending service or a relay as a recipient, and
// accepting anything with structure in it is how a second recipient gets
// appended. Here rather than in either plane because both send: the workspace
// plane's verifications and a person's own address change.
func PlainAddress(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("an email address is required")
	}
	if len(trimmed) > 320 {
		return "", errors.New("the email address is too long")
	}
	if strings.ContainsAny(trimmed, "\r\n<>,;\"") {
		return "", errors.New("the email address is not a plain address")
	}
	address, err := mail.ParseAddress(trimmed)
	if err != nil || address.Name != "" || address.Address != trimmed {
		return "", errors.New("the email address is not valid")
	}
	if strings.Count(address.Address, "@") != 1 {
		return "", errors.New("the email address is not valid")
	}
	return strings.ToLower(address.Address), nil
}
