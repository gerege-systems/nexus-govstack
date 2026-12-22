package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeClientCert writes a self-signed clientAuth certificate and its key,
// valid until notAfter, and returns the certificate and the two paths.
func writeClientCert(t *testing.T, notAfter time.Time) (*x509.Certificate, string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "rp.test", Organization: []string{"Test RP"}},
		NotBefore:    notAfter.Add(-48 * time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "rp.crt"), filepath.Join(dir, "rp.key")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return cert, certFile, keyFile
}

func TestEIDTransportPresentsClientCert(t *testing.T) {
	cert, certFile, keyFile := writeClientCert(t, time.Now().Add(24*time.Hour))
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.PeerCertificates) == 0 {
			http.Error(w, "no client cert", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(r.TLS.PeerCertificates[0].Subject.CommonName))
	}))
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool}
	srv.StartTLS()
	defer srv.Close()
	serverCAs := x509.NewCertPool()
	serverCAs.AddCert(srv.Certificate())

	get := func(rt http.RoundTripper) (*http.Response, error) {
		if tr, ok := rt.(*http.Transport); ok {
			tr.TLSClientConfig.RootCAs = serverCAs
		} else {
			rt = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: serverCAs}}
		}
		return (&http.Client{Transport: rt, Timeout: 5 * time.Second}).Get(srv.URL)
	}

	t.Setenv("EID_CLIENT_CERT_FILE", "")
	t.Setenv("EID_CLIENT_KEY_FILE", "")
	if EIDTransport() != nil {
		t.Fatal("no certificate configured should mean the default transport")
	}
	if resp, err := get(nil); err == nil {
		resp.Body.Close()
		t.Fatal("a server requiring a client certificate accepted none")
	}

	t.Setenv("EID_CLIENT_CERT_FILE", certFile)
	t.Setenv("EID_CLIENT_KEY_FILE", keyFile)
	resp, err := get(EIDTransport())
	if err != nil {
		t.Fatalf("with the certificate configured: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}

	if resp.TLS.Version != tls.VersionTLS13 {
		t.Fatalf("mutual TLS over %s, want 1.3", tls.VersionName(resp.TLS.Version))
	}
	if floor := EIDTransport().(*http.Transport).TLSClientConfig.MinVersion; floor != tls.VersionTLS13 {
		t.Fatalf("the floor is %s, want 1.3 whatever the rest of the platform allows", tls.VersionName(floor))
	}

	t.Setenv("EID_CLIENT_KEY_FILE", filepath.Join(t.TempDir(), "missing.key"))
	if resp, err := get(EIDTransport()); err == nil {
		resp.Body.Close()
		t.Fatal("an unreadable key must fail the handshake, not go without a certificate")
	}
}

func TestValidateEIDClientCert(t *testing.T) {
	_, certFile, keyFile := writeClientCert(t, time.Now().Add(24*time.Hour))
	_, oldCert, oldKey := writeClientCert(t, time.Now().Add(-time.Hour))
	_, futureCert, futureKey := writeClientCert(t, time.Now().Add(72*time.Hour))
	cases := []struct {
		name, cert, key, wantErr string
	}{
		{"none", "", "", ""},
		{"both", certFile, keyFile, ""},
		{"cert only", certFile, "", "set together"},
		{"key only", "", keyFile, "set together"},
		{"unreadable", certFile, filepath.Join(t.TempDir(), "missing.key"), "EID_CLIENT_KEY_FILE"},
		{"expired", oldCert, oldKey, "expired"},
		{"not yet valid", futureCert, futureKey, "not valid until"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("EID_CLIENT_CERT_FILE", tc.cert)
			t.Setenv("EID_CLIENT_KEY_FILE", tc.key)
			err := validateEIDClientCert()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want one mentioning %q", err, tc.wantErr)
			}
		})
	}
}
