/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package rp

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// noRedirect leaves a redirect as the answer. The CA never sends one, and
// following it would present this relying party's certificate, and the request,
// to whatever address the answer named.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (c *client) post(ctx context.Context, path string, body any) ([]byte, int, error) {
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, 0, fmt.Errorf("eid: encode the request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(buf))
	if err != nil {
		return nil, 0, fmt.Errorf("eid: build the request: %w", err)
	}
	return c.do(req)
}

func (c *client) get(ctx context.Context, path string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, http.NoBody)
	if err != nil {
		return nil, 0, fmt.Errorf("eid: build the request: %w", err)
	}
	return c.do(req)
}

func (c *client) do(req *http.Request) ([]byte, int, error) {
	if c.secret != "" {
		req.Header.Set("Authorization", "Bearer "+c.secret)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("eid: http: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes+1))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("eid: read response: %w", err)
	}
	if len(raw) > maxRespBytes {
		return nil, resp.StatusCode, fmt.Errorf("eid: response exceeds %d bytes", maxRespBytes)
	}
	return raw, resp.StatusCode, nil
}

// checkInitiateStatus separates the citizen's mistake from this platform's.
func checkInitiateStatus(raw []byte, status int) error {
	if status >= 400 && status < 500 {
		return fmt.Errorf("%w: status %d: %s", ErrInitiateRejected, status, snippet(raw))
	}
	if status >= 300 {
		return fmt.Errorf("eid initiate: status %d: %s", status, snippet(raw))
	}
	return nil
}

// randomChallenge is the 32-byte ACSP_V2 challenge, base64 standard encoded.
func randomChallenge() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf), nil
}

// parseVerificationCode reads the code the citizen compares on their phone. The
// anonymous flow returns a bare string ("7270"), the notification flow an
// object; both arrive here.
func parseVerificationCode(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var object struct {
		Value string `json:"value"`
	}
	if json.Unmarshal(raw, &object) == nil {
		return object.Value
	}
	return ""
}

func parseCertificate(b64 string) *Certificate {
	der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil || len(der) == 0 {
		return nil
	}
	crt, err := x509.ParseCertificate(der)
	if err != nil {
		return nil
	}
	return &Certificate{
		Serial:    crt.SerialNumber.Text(16),
		NotBefore: crt.NotBefore,
		NotAfter:  crt.NotAfter,
		Issuer:    crt.Issuer.CommonName,
		KeyType:   keyTypeOf(crt),
	}
}

func keyTypeOf(crt *x509.Certificate) string {
	switch pub := crt.PublicKey.(type) {
	case *ecdsa.PublicKey:
		return "ECDSA " + pub.Curve.Params().Name
	case *rsa.PublicKey:
		return fmt.Sprintf("RSA %d", pub.N.BitLen())
	default:
		return crt.PublicKeyAlgorithm.String()
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if runes := []rune(s); len(runes) > 200 {
		return string(runes[:200])
	}
	return s
}
