/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import (
	"context"
)

// The identity rails a module signs with.
//
// e-ID is the state's way of proving who somebody is, and it is the platform's
// to hold: credentials, a mock mode, a session store, a token it refreshes. A
// module that asks a citizen to sign needs none of that. It needs to start a
// ceremony, poll it, and read the five fields that say who signed and with
// which certificate.
//
// Five fields, where the platform's own record has fourteen — the same trade
// MeetingConnector makes, and for the same reason: a contract that hands over a
// storage record makes every field of that record part of the contract.
type SignatureCeremony struct {
	SessionID string `json:"session_id"`
	// DeviceLinkURL is the deep link a phone opens. Empty when the ceremony is
	// confirmed some other way.
	DeviceLinkURL    string `json:"device_link_url,omitempty"`
	VerificationCode string `json:"verification_code"`
	ExpiresAt        string `json:"expires_at"`
}

// SignerIdentity is who signed, and with what.
//
// CertificateSerial and CertificateIssuer are the two that make a signature
// checkable afterwards by somebody who was not there: they say which
// certificate the citizen approved with, which is the difference between a
// record of an act and evidence of one.
type SignerIdentity struct {
	RegNumber         string `json:"reg_number"`
	FirstName         string `json:"first_name"`
	LastName          string `json:"last_name"`
	CertificateSerial string `json:"certificate_serial,omitempty"`
	CertificateIssuer string `json:"certificate_issuer,omitempty"`
	// What else e-ID says of the person, for a module that names them in a document (a contract's party):
	// the civil registration number, the clan name (ургийн овог, not in the certificate), the passport's
	// Latin spelling, the birth date (YYYY-MM-DD) and the gender ("M", "F", "X"). Absent when e-ID did not send them.
	CivilID     string `json:"civil_id,omitempty"`
	FamilyName  string `json:"family_name,omitempty"`
	FirstNameEn string `json:"first_name_en,omitempty"`
	LastNameEn  string `json:"last_name_en,omitempty"`
	BirthDate   string `json:"birth_date,omitempty"`
	Gender      string `json:"gender,omitempty"`
}

// CeremonyState is how a signing ceremony is going.
type CeremonyState struct {
	// State is the rail's own word — "pending", "completed", "expired". A
	// module shows it and does not branch on it beyond "is Identity set".
	State    string          `json:"state"`
	Identity *SignerIdentity `json:"identity,omitempty"`
}

// EIDSigner is the e-ID rail: start a signature, poll it.
type EIDSigner interface {
	// Mode is "live" or "mock". A deployment with no e-ID registration answers
	// mock, which a module should say out loud rather than hide.
	Mode() string
	StartSignature(ctx context.Context, nationalID, displayText, callbackURL string) (*SignatureCeremony, error)
	Poll(ctx context.Context, sessionID string) (*CeremonyState, error)
}

// EID returns the e-ID rail this deployment provides — e-ID Mongolia, the only
// identity rail there is.
func EID() (EIDSigner, error) { return Capability[EIDSigner]() }
