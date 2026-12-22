/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package rp

import (
	"log/slog"
	"net/http"
	"strings"
)

// WithTransport sets how the CA is reached — the platform passes one carrying
// its mutual-TLS certificate (config.EIDTransport). nil keeps the default.
func WithTransport(rt http.RoundTripper) Option {
	return func(c *client) {
		if rt != nil {
			c.http.Transport = rt
		}
	}
}

// WithDeviceLinks chooses the device link a QR session is handed out with and
// the sealer its sessionSecret is kept under. v3 without a sealer is refused
// at the first initiate rather than issued with the secret in the clear.
func WithDeviceLinks(mode DeviceLinkMode, sealer SecretSealer) Option {
	return func(c *client) {
		if mode == DeviceLinkV3 {
			c.linkMode = DeviceLinkV3
		}
		c.sealer = sealer
	}
}

// Option adjusts the client beyond the credentials.
type Option func(*client)

// WithVerification turns on response verification against trust (verify.go).
// A nil trust store with any mode other than VerifyOff is a configuration
// error and is treated as VerifyOff with a log line, never as a silent pass.
func WithVerification(mode VerifyMode, trust *TrustStore) Option {
	return func(c *client) {
		if mode == VerifyOff || trust == nil {
			if mode != VerifyOff {
				slog.Error("eid: response verification requested without a trust store; running unverified")
			}
			c.mode, c.v = VerifyOff, nil
			return
		}
		c.mode = mode
		c.v = &verifier{trust: trust, schemeName: acspSchemeNameDefault}
	}
}

// WithSchemeName sets the ACSP scheme name the CA publishes as
// capabilities.acsp_scheme_name (default "smart-id"). Applied after
// WithVerification.
func WithSchemeName(name string) Option {
	return func(c *client) {
		if name = strings.TrimSpace(name); name != "" && c.v != nil {
			c.v.schemeName = name
		}
	}
}
