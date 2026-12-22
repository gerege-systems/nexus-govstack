/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package rp

import (
	"crypto/x509"
	"embed"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io/fs"
	"strings"
)

// The certificates a citizen's sign-in certificate must chain to. Copied from
// the CA repository's pki/chain/ (see trust/README.md); the CA does not serve
// its chain over HTTP, so the relying party carries it.
//
//go:embed trust/*.pem
var trustFS embed.FS

// TrustStore is what the verifier chains a certificate against.
type TrustStore struct {
	Roots         *x509.CertPool
	Intermediates *x509.CertPool
	// Anchors and Links count what went in, for the startup log and the tests.
	Anchors, Links int
	// CitizenIssuers are the Subject Key Identifiers (lower-case hex) of the
	// CAs allowed to issue a citizen's sign-in certificate. Chaining is not
	// enough: the Organization Issuing CA (05) sits under the same root and
	// issues clientAuth certificates too (RP mTLS, organisation
	// representatives), and nothing in such a certificate but its issuer says
	// it is not a citizen's. Empty admits nobody.
	CitizenIssuers map[string]bool
}

// citizenIssuerSKIDefault is e-ID Mongolia Issuing CA (04,
// trust/04-eid-mongolia-issuing-ca.pem) — the only CA that issues citizen
// AUTH/SIGN certificates (checked against the CA's database, 2026-09-26).
const citizenIssuerSKIDefault = "b8a37f2c64ad677912db7d9e34f246358a2fb909"

// DefaultTrustStore is the embedded chain: the national root as the anchor,
// everything issued below it as intermediates, and 04 as the only citizen
// issuer.
func DefaultTrustStore() (*TrustStore, error) {
	ts := &TrustStore{
		Roots: x509.NewCertPool(), Intermediates: x509.NewCertPool(),
		CitizenIssuers: map[string]bool{citizenIssuerSKIDefault: true},
	}
	entries, err := fs.ReadDir(trustFS, "trust")
	if err != nil {
		return nil, fmt.Errorf("eid trust: read the embedded chain: %w", err)
	}
	for _, e := range entries {
		raw, err := trustFS.ReadFile("trust/" + e.Name())
		if err != nil {
			return nil, fmt.Errorf("eid trust: %s: %w", e.Name(), err)
		}
		certs, err := parsePEMCertificates(raw)
		if err != nil {
			return nil, fmt.Errorf("eid trust: %s: %w", e.Name(), err)
		}
		for _, c := range certs {
			ts.add(c)
		}
	}
	if ts.Anchors == 0 {
		return nil, fmt.Errorf("eid trust: the embedded chain has no anchor")
	}
	return ts, nil
}

// AddPEM adds operator-supplied certificates (EID_ROOT_CA_PEM / _FILE): a
// staging CA, or a new anchor before this binary learns it. Self-signed
// certificates become anchors, the rest intermediates.
func (ts *TrustStore) AddPEM(raw []byte) error {
	certs, err := parsePEMCertificates(raw)
	if err != nil {
		return err
	}
	for _, c := range certs {
		ts.add(c)
	}
	return nil
}

// SetCitizenIssuers replaces the citizen-issuer allowlist with raw
// (EID_CITIZEN_ISSUER_SKIS): comma-separated Subject Key Identifiers in hex,
// any case, colons allowed. For a staging CA added with AddPEM; list the
// default too if that CA's citizens must still sign in. On an error the
// allowlist is left as it was.
func (ts *TrustStore) SetCitizenIssuers(raw string) error {
	set := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		ski := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(part), ":", ""))
		if ski == "" {
			continue
		}
		if b, err := hex.DecodeString(ski); err != nil || len(b) == 0 {
			return fmt.Errorf("citizen issuer %q is not a hex key identifier", strings.TrimSpace(part))
		}
		set[ski] = true
	}
	if len(set) == 0 {
		return fmt.Errorf("no citizen issuer key identifier")
	}
	ts.CitizenIssuers = set
	return nil
}

func (ts *TrustStore) add(c *x509.Certificate) {
	if isSelfSigned(c) {
		ts.Roots.AddCert(c)
		ts.Anchors++
		return
	}
	ts.Intermediates.AddCert(c)
	ts.Links++
}

func isSelfSigned(c *x509.Certificate) bool {
	return c.IsCA && c.CheckSignatureFrom(c) == nil
}

func parsePEMCertificates(raw []byte) ([]*x509.Certificate, error) {
	var out []*x509.Certificate
	rest := []byte(strings.TrimSpace(string(raw)))
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse certificate: %w", err)
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no CERTIFICATE block")
	}
	return out, nil
}
