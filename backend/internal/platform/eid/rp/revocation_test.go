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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	eid "github.com/gerege-systems/eid-mongolia-sdk-go"
)

func TestARevokedCertificateDoesNotSignIn(t *testing.T) {
	fc := newFakeChain(t)
	noAnswer := errors.New("responder timed out")
	cases := []struct {
		name   string
		mode   RevocationMode
		status eid.RevocationStatus
		err    error
		want   error
	}{
		{"good", RevocationHardFail, eid.RevocationGood, nil, nil},
		{"revoked", RevocationHardFail, eid.RevocationRevoked, nil, ErrNotVerified},
		{"revoked, soft", RevocationSoftFail, eid.RevocationRevoked, nil, ErrNotVerified},
		{"no answer", RevocationHardFail, eid.RevocationUnknown, noAnswer, ErrRevocationUnknown},
		{"no answer, no reason", RevocationHardFail, eid.RevocationUnknown, nil, ErrRevocationUnknown},
		{"no answer, soft", RevocationSoftFail, eid.RevocationUnknown, noAnswer, nil},
		{"off", RevocationOff, eid.RevocationRevoked, nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := good(t, fc)
			check := func(_ context.Context, leaf, issuer *x509.Certificate) (eid.RevocationStatus, error) {
				if !leaf.Equal(f.who.cert) || !issuer.Equal(fc.issuing) {
					t.Error("asked about another certificate or issuer")
				}
				return tc.status, tc.err
			}
			c := NewClient(f.start(t), "rp-uuid", "Gerege Nexus", "rp_sk_test", "",
				WithVerification(VerifyEnforce, fc.trust), withRevocationChecker(tc.mode, check))
			if _, err := c.QRInitiate(context.Background(), "Нэвтрэх", "", ""); err != nil {
				t.Fatal(err)
			}
			res, err := c.Session(context.Background(), "s-1", 1000)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if tc.want == nil && !res.Identity.Verified {
				t.Fatal("admitted but not marked verified")
			}
		})
	}
}

func TestParseRevocationMode(t *testing.T) {
	for raw, want := range map[string]RevocationMode{"": RevocationHardFail, " Soft-Fail ": RevocationSoftFail, "off": RevocationOff} {
		if got, known := ParseRevocationMode(raw); got != want || !known {
			t.Errorf("%q: %q %v", raw, got, known)
		}
	}
	if got, known := ParseRevocationMode("no"); got != RevocationHardFail || known {
		t.Errorf("an unknown value must stay hard-fail: %q %v", got, known)
	}
}

func TestAResponseCannotClaimMoreThanTheCertificateSupports(t *testing.T) {
	fc := newFakeChain(t)
	f := good(t, fc)
	// clientAuth with neither keyEncipherment nor the
	// national policy: not one of the CA's citizen sign-in profiles.
	f.who = signLeaf(t, fc.issuing, fc.issKey, "100000000017", false,
		[]x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, x509.KeyUsageDigitalSignature)
	if _, err := run(t, f, fc.trust, VerifyEnforce, "", false); err != nil {
		t.Fatalf("ADVANCED is what the certificate supports: %v", err)
	}
	f.level = "QUALIFIED"
	if _, err := run(t, f, fc.trust, VerifyEnforce, "", false); !errors.Is(err, ErrNotVerified) || !strings.Contains(err.Error(), "claims level QUALIFIED") {
		t.Fatalf("got %v", err)
	}
}

func TestTheClientDoesNotFollowRedirects(t *testing.T) {
	followed := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
	defer other.Close()
	ca := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer ca.Close()
	c := NewClient(ca.URL, "rp-uuid", "Gerege Nexus", "rp_sk_test", "")
	if _, err := c.Session(context.Background(), "s-1", 1000); err == nil || followed {
		t.Fatalf("err %v, followed %v", err, followed)
	}
}
