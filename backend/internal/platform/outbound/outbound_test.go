/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package outbound

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"
)

// serverUpTo is an HTTPS server that speaks at most the given version, and a
// client that trusts it, built the way the platform builds one.
func serverUpTo(t *testing.T, version uint16) (*httptest.Server, *http.Transport) {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, MaxVersion: version}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig.RootCAs = srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	t.Cleanup(transport.CloseIdleConnections)
	return srv, transport
}

func get(transport *http.Transport, url string) error {
	res, err := (&http.Client{Transport: transport}).Get(url)
	if err == nil {
		_ = res.Body.Close()
	}
	return err
}

func TestTheDefaultTransportRefusesTLS12(t *testing.T) {
	srv, transport := serverUpTo(t, tls.VersionTLS12)
	if err := get(transport, srv.URL); err == nil {
		t.Fatal("a server that only speaks TLS 1.2 was called")
	}
	setFloor(transport, tls.VersionTLS12)
	if err := get(transport, srv.URL); err != nil {
		t.Fatalf("with the floor lowered: %v", err)
	}
}

func TestTheDefaultTransportSpeaksTLS13(t *testing.T) {
	srv, transport := serverUpTo(t, tls.VersionTLS13)
	if err := get(transport, srv.URL); err != nil {
		t.Fatal(err)
	}
}

func TestMinVersion(t *testing.T) {
	for raw, want := range map[string]uint16{"": tls.VersionTLS13, "1.3": tls.VersionTLS13, " 1.2 ": tls.VersionTLS12} {
		if got, err := minVersion(raw); err != nil || got != want {
			t.Errorf("minVersion(%q) = %x, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"1.1", "TLS1.2", "2"} {
		if got, err := minVersion(raw); err == nil || got != tls.VersionTLS13 {
			t.Errorf("minVersion(%q) = %x, %v; want an error and the strict floor", raw, got, err)
		}
	}
}
