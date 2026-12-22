/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The e-ID relying party's mutual-TLS certificate.
 *
 * In the SDK rather than in internal/platform/config because a module calls the
 * CA as this relying party too (a distribution's workspace screens, with
 * EID_RP_SECRET) and a module cannot reach internal/platform/config.
 * internal/platform/config still answers to the same names — it delegates here,
 * so there is one certificate and not two.
 */

package nexus

import (
	"crypto/tls"
	"fmt"
	"net/http"
	"os"
	"strings"
)

// EIDClientCertFiles is the mutual-TLS certificate the CA issued this relying
// party (admin sign-csr, profile rp): EID_CLIENT_CERT_FILE and
// EID_CLIENT_KEY_FILE, PEM. Both empty means none — a relying party the CA
// does not require_mtls for still calls it with its Bearer secret alone.
func EIDClientCertFiles() (certFile, keyFile string) {
	return strings.TrimSpace(os.Getenv("EID_CLIENT_CERT_FILE")), strings.TrimSpace(os.Getenv("EID_CLIENT_KEY_FILE"))
}

// EIDTransport is what every call to the CA as this relying party goes
// through: nil, the default transport, unless EIDClientCertFiles is set. Then
// it presents that certificate when the CA asks for one; the pair is read at
// each handshake, so a renewed certificate is picked up without a restart, and
// a missing or broken one fails the handshake — visibly — instead of quietly
// going without. A module calling the CA with EID_RP_SECRET puts this in its
// http.Client: once the CA sets require_mtls, a call without it is refused.
func EIDTransport() http.RoundTripper {
	certFile, keyFile := EIDClientCertFiles()
	if certFile == "" && keyFile == "" {
		return nil
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{}
	}
	// The CA takes mutual TLS over 1.3 only, so a deployment that lowers the
	// floor for some other system (OUTBOUND_TLS_MIN_VERSION) does not lower it here.
	transport.TLSClientConfig.MinVersion = tls.VersionTLS13
	transport.TLSClientConfig.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		pair, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, fmt.Errorf("eid client certificate: %w", err)
		}
		return &pair, nil
	}
	return transport
}
