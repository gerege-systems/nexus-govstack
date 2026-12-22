/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package rp

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	eid "github.com/gerege-systems/eid-mongolia-sdk-go"
)

// RevocationMode is what sign-in does about a certificate the CA has revoked.
// A chain and a signature say the key was the citizen's when the certificate
// was issued; only the CA's OCSP responder says it still is — a lost phone
// verifies perfectly.
type RevocationMode string

const (
	// RevocationHardFail refuses a revoked certificate, and a sign-in whose
	// certificate the responder could not be asked about. The default.
	RevocationHardFail RevocationMode = "hard-fail"
	// RevocationSoftFail refuses a revoked certificate and admits, with a
	// warning, when the responder does not answer.
	RevocationSoftFail RevocationMode = "soft-fail"
	// RevocationOff does not ask.
	RevocationOff RevocationMode = "off"
)

// ErrRevocationUnknown is a sign-in refused because the responder did not
// answer. It is not ErrNotVerified: nothing about the approval was wrong, and
// the next poll may succeed.
var ErrRevocationUnknown = errors.New("eid: could not check whether the certificate is revoked")

// ParseRevocationMode reads EID_REVOCATION. Unset is hard-fail, and so is a
// value it does not know, with false.
func ParseRevocationMode(raw string) (RevocationMode, bool) {
	switch mode := RevocationMode(strings.ToLower(strings.TrimSpace(raw))); mode {
	case "":
		return RevocationHardFail, true
	case RevocationHardFail, RevocationSoftFail, RevocationOff:
		return mode, true
	}
	return RevocationHardFail, false
}

// WithRevocation asks the OCSP responder named in the citizen's certificate
// whether it is revoked, once the approval has verified. Applied after
// WithVerification; without verification there is no certificate to ask about.
func WithRevocation(mode RevocationMode) Option {
	return withRevocationChecker(mode, eid.NewOCSPChecker(eid.OCSPOptions{}))
}

func withRevocationChecker(mode RevocationMode, check eid.RevocationChecker) Option {
	return func(c *client) {
		if c.v != nil && mode != RevocationOff {
			c.v.revocation, c.v.revocationMode = check, mode
		}
	}
}

// checkRevocation asks about a certificate that has already verified. No
// message names the citizen, so the error can be logged as it is.
func (v *verifier) checkRevocation(ctx context.Context, leaf, issuer *x509.Certificate) error {
	if v.revocation == nil {
		return nil
	}
	status, err := v.revocation(ctx, leaf, issuer)
	switch {
	case status == eid.RevocationRevoked:
		return fmt.Errorf("%w: the CA has revoked the certificate, or never issued it", ErrNotVerified)
	case status == eid.RevocationGood && err == nil:
		return nil
	case v.revocationMode == RevocationSoftFail:
		slog.WarnContext(ctx, "eid: the certificate's revocation could not be checked; admitted because EID_REVOCATION=soft-fail", "error", err)
		return nil
	case err != nil:
		return fmt.Errorf("%w: %w", ErrRevocationUnknown, err)
	}
	return ErrRevocationUnknown
}
