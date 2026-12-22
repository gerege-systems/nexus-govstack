/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package outbound sets how the platform calls other systems over TLS.
//
// Importing it is enough: it configures http.DefaultTransport while the program
// is starting, before anything clones it, so every client in the process is
// covered, including one written tomorrow.
package outbound

import (
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
)

// minVersionVar lowers the floor for a deployment that has to reach a server
// without TLS 1.3. GovStack requires 1.3, so a deployment that sets it to 1.2
// does not meet that requirement.
const minVersionVar = "OUTBOUND_TLS_MIN_VERSION"

func init() {
	// A value Check refuses gets the strict floor; the server then does not start.
	version, _ := minVersion(os.Getenv(minVersionVar))
	setFloor(http.DefaultTransport.(*http.Transport), version)
}

// Check refuses a value that is not a version, and says so in the log when the
// floor is below TLS 1.3.
func Check() error {
	version, err := minVersion(os.Getenv(minVersionVar))
	if err == nil && version < tls.VersionTLS13 {
		slog.Warn("outbound calls accept TLS 1.2; GovStack requires 1.3", "setting", minVersionVar)
	}
	return err
}

func minVersion(raw string) (uint16, error) {
	switch strings.TrimSpace(raw) {
	case "", "1.3":
		return tls.VersionTLS13, nil
	case "1.2":
		return tls.VersionTLS12, nil
	default:
		return tls.VersionTLS13, fmt.Errorf("%s must be 1.3 or 1.2, got %q", minVersionVar, raw)
	}
}

func setFloor(transport *http.Transport, version uint16) {
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{MinVersion: version}
		return
	}
	transport.TLSClientConfig.MinVersion = version
}
