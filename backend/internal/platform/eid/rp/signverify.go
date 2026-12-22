/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package rp

import (
	stdcrypto "crypto"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Why a finished signature is not believed on its word either.
//
// Sign-in stopped taking `endResult == "OK"` on trust in verify.go; a signature
// had not. The signing ceremony (internal/platform/eid/sign) marked a document
// signed because a JSON field said so, and never looked at the signature the
// CA returned. A signature is the stronger claim of the two — it is the legal
// act — so it gets the same treatment: the certificate must chain to the
// national root through a citizen issuer, be a signing certificate (not the
// citizen's sign-in one) of at least the level asked for, and its key must
// have signed the very digest this platform computed and sent.
//
// For a signature there is no ACSP_V2 payload to rebuild. Under
// RAW_DIGEST_SIGNATURE the phone signs the digest itself — the CA passes the
// session's digest straight to the key (ca-eidmongolia-mn
// service/memory/crypto_wired.go) — so rsassa-pss and ECDSA both verify over
// those 32 bytes as the already-hashed message. The digest checked is the one
// this platform kept, never one read back from the response.

// SignedDigest is one finished signing session as the CA reported it, beside
// what this platform itself sent.
type SignedDigest struct {
	// Digest is this platform's own copy of what it asked to have signed: the
	// SHA-256 it computed, not anything echoed by the CA.
	Digest []byte
	// Signature is the session response's "signature" object, as received.
	Signature json.RawMessage
	// CertValue and CertLevel are the response's cert.value (base64 DER) and
	// cert.certificateLevel.
	CertValue string
	CertLevel string
	// RequestedLevel is the certificate level the session asked for.
	RequestedLevel string
	// UserCivilID and UserRegNo are the response's person block.
	UserCivilID string
	UserRegNo   string
	// SignerID is who this platform started the session for: a civil id or a
	// registration number, with or without the PNOMN- prefix.
	SignerID string
	// Now is the time to check validity at; zero means now.
	Now time.Time
}

// VerifySignedDigest checks a finished signature and returns the signer's
// certificate. Every failure wraps ErrNotVerified; none of the messages quote
// an identifier, so the error can be logged as it is.
func VerifySignedDigest(ts *TrustStore, in SignedDigest) (*x509.Certificate, error) {
	if ts == nil {
		return nil, fmt.Errorf("%w: no trust store", ErrNotVerified)
	}
	if len(in.Digest) != 32 {
		return nil, fmt.Errorf("%w: the platform's digest is not SHA-256", ErrNotVerified)
	}
	if len(in.Signature) == 0 || string(in.Signature) == "null" {
		return nil, fmt.Errorf("%w: the response carries no signature", ErrNotVerified)
	}
	var sig signatureBlock
	if err := json.Unmarshal(in.Signature, &sig); err != nil || strings.TrimSpace(sig.Value) == "" {
		return nil, fmt.Errorf("%w: the response carries no signature", ErrNotVerified)
	}

	// The certificate: parse, chain, purpose, issuer, level.
	der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.CertValue))
	if err != nil || len(der) == 0 {
		return nil, fmt.Errorf("%w: the certificate is missing or not base64", ErrNotVerified)
	}
	crt, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("%w: the certificate does not parse: %w", ErrNotVerified, err)
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	// emailProtection is the only purpose the CA's SIGN profile carries
	// (crypto/ca_profile.go, ProfileCitizenSign). A clientAuth-only
	// certificate — an organisation's, an RP's mTLS — fails here.
	chains, err := crt.Verify(x509.VerifyOptions{
		Roots:         ts.Roots,
		Intermediates: ts.Intermediates,
		CurrentTime:   now,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection},
	})
	if err != nil {
		return nil, fmt.Errorf("%w: the certificate does not chain to a trusted CA for signing: %w", ErrNotVerified, err)
	}
	// The sign-in certificate carries emailProtection too; what only the
	// signing one has is non-repudiation. Without it a key the citizen uses to
	// sign in could be passed off as their signature.
	if crt.KeyUsage&x509.KeyUsageContentCommitment == 0 {
		return nil, fmt.Errorf("%w: the certificate is not a signing certificate (no non-repudiation)", ErrNotVerified)
	}
	if _, err := (&verifier{trust: ts}).citizenIssuer(crt, chains); err != nil {
		return nil, err
	}
	if in.CertLevel != "" && levelRank[in.CertLevel] == 0 {
		return nil, fmt.Errorf("%w: unknown certificate level %q", ErrNotVerified, in.CertLevel)
	}
	if err := levelInCertificate(crt, in.CertLevel, "RAW_DIGEST_SIGNATURE"); err != nil {
		return nil, err
	}
	if want := levelRank[strings.ToUpper(strings.TrimSpace(in.RequestedLevel))]; want > 0 && levelRank[in.CertLevel] < want {
		return nil, fmt.Errorf("%w: certificate level %q is below the requested %s", ErrNotVerified, in.CertLevel, in.RequestedLevel)
	}

	// The signature over the platform's own digest. Only SHA-256 is signed,
	// so a response naming another hash describes some other signature.
	hash, err := negotiatedHash(&sig)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotVerified, err)
	}
	if hash != stdcrypto.SHA256 {
		return nil, fmt.Errorf("%w: the signature uses %v, not SHA-256", ErrNotVerified, hash)
	}
	signature, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sig.Value))
	if err != nil {
		return nil, fmt.Errorf("%w: the signature is not base64", ErrNotVerified)
	}
	if err := verifySignature(crt, sig.SignatureAlgorithm, hash, in.Digest, signature); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotVerified, err)
	}

	// Whose key it was. The certificate's subject serial is PNOMN-<civil id>
	// and the person block must name the same citizen; the citizen must then
	// be the one this platform asked to sign — by civil id or by
	// registration number, whichever it started the session with. Every side
	// is required: a missing one is a signature bound to nobody in particular.
	civilID := strings.TrimSpace(in.UserCivilID)
	serial := strings.TrimSpace(crt.Subject.SerialNumber)
	if civilID == "" || !strings.HasPrefix(serial, "PNOMN-") {
		return nil, fmt.Errorf("%w: the person block or the certificate carries no Mongolian civil id to bind the signature to", ErrNotVerified)
	}
	if serial != "PNOMN-"+civilID {
		return nil, fmt.Errorf("%w: the person block is not the certificate's subject", ErrNotVerified)
	}
	signer := strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(in.SignerID), "PNOMN-")))
	if signer == "" {
		return nil, fmt.Errorf("%w: no record of whom the signature was asked of", ErrNotVerified)
	}
	regNo := strings.ToUpper(strings.TrimSpace(in.UserRegNo))
	if signer != strings.ToUpper(civilID) && (regNo == "" || signer != regNo) {
		return nil, fmt.Errorf("%w: the signer is not the citizen the signature was asked of", ErrNotVerified)
	}
	return crt, nil
}
