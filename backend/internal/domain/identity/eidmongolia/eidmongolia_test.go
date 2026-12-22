/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The adapter's own behaviour, without e-ID and without a database: the
 * identifiers every other package keys citizens by, where the PEM material
 * comes from, and that each call reaches the library with the arguments it was
 * given. The library itself is tested in internal/platform/eid/rp and eidsign.
 */

package eidmongolia

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	signuc "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/sign"
)

func TestFirstNonEmptySkipsBlankAndTrims(t *testing.T) {
	if got := firstNonEmpty("", "  ", " second ", "third"); got != "second" {
		t.Errorf("got %q, want %q", got, "second")
	}
	if got := firstNonEmpty("", " "); got != "" {
		t.Errorf("all blank: got %q, want empty", got)
	}
}

func TestPemFromEnv(t *testing.T) {
	const inlineVar, fileVar = "EIDMN_TEST_PEM_INLINE", "EIDMN_TEST_PEM_FILE"
	path := filepath.Join(t.TempDir(), "signer.pem")
	if err := os.WriteFile(path, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("escaped newlines in an inline value become real ones", func(t *testing.T) {
		t.Setenv(inlineVar, `-----BEGIN X-----\nAAAA\n-----END X-----`)
		t.Setenv(fileVar, "")
		if got := string(config.PEMFromEnv(inlineVar, fileVar)); got != "-----BEGIN X-----\nAAAA\n-----END X-----" {
			t.Errorf("got %q", got)
		}
	})
	t.Run("inline wins over a file", func(t *testing.T) {
		t.Setenv(inlineVar, "inline")
		t.Setenv(fileVar, path)
		if got := string(config.PEMFromEnv(inlineVar, fileVar)); got != "inline" {
			t.Errorf("got %q, want inline", got)
		}
	})
	t.Run("a file is read when nothing is inline", func(t *testing.T) {
		t.Setenv(inlineVar, "  ")
		t.Setenv(fileVar, path)
		if got := string(config.PEMFromEnv(inlineVar, fileVar)); got != "from-file\n" {
			t.Errorf("got %q", got)
		}
	})
	t.Run("a missing file is no material rather than a failure", func(t *testing.T) {
		t.Setenv(inlineVar, "")
		t.Setenv(fileVar, filepath.Join(t.TempDir(), "absent.pem"))
		if got := config.PEMFromEnv(inlineVar, fileVar); got != nil {
			t.Errorf("got %q, want nil", got)
		}
	})
	t.Run("neither set", func(t *testing.T) {
		t.Setenv(inlineVar, "")
		t.Setenv(fileVar, "")
		if got := config.PEMFromEnv(inlineVar, fileVar); got != nil {
			t.Errorf("got %q, want nil", got)
		}
	})
}

func TestEncodeState(t *testing.T) {
	got, err := encodeState("already a string")
	if err != nil || got != "already a string" {
		t.Errorf("a string is stored as is: got %q, %v", got, err)
	}
	got, err = encodeState(struct {
		A string `json:"a"`
	}{A: "b"})
	if err != nil || got != `{"a":"b"}` {
		t.Errorf("a struct is stored as its JSON: got %q, %v", got, err)
	}
	if _, err := encodeState(make(chan int)); err == nil {
		t.Error("a value JSON cannot encode is an error, not an empty row")
	}
}

func TestRandomDigitsAndHex(t *testing.T) {
	for range 50 {
		code := randomDigits(4)
		if len(code) != 4 || strings.Trim(code, "0123456789") != "" {
			t.Fatalf("randomDigits(4) = %q", code)
		}
	}
	id := randomHex(16)
	if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
		t.Fatalf("randomHex(16) = %q", id)
	}
}

func TestEnabled(t *testing.T) {
	t.Run("mock is enabled without a registration", func(t *testing.T) {
		t.Setenv("EID_RP_UUID", "")
		t.Setenv("EID_RP_SECRET", "")
		if !(&Service{mock: true}).Enabled() {
			t.Error("mock rail reported disabled")
		}
	})
	t.Run("a live rail needs both the id and the secret", func(t *testing.T) {
		t.Setenv("EID_RP_UUID", "rp")
		t.Setenv("EID_RP_SECRET", "")
		if (&Service{}).Enabled() {
			t.Error("enabled without a secret")
		}
		t.Setenv("EID_RP_SECRET", "secret")
		if !(&Service{}).Enabled() {
			t.Error("disabled with both set")
		}
		t.Setenv("EID_RP_UUID", "")
		if (&Service{}).Enabled() {
			t.Error("enabled without an id")
		}
	})
}

// fakeSigner records what the adapter hands the signing usecase.
type fakeSigner struct {
	calls []string
	args  []any
}

func (f *fakeSigner) record(name string, args ...any) {
	f.calls = append(f.calls, name)
	f.args = args
}

func (f *fakeSigner) Init(_ context.Context, regNo, fullName, filename string, pdf []byte, onBehalfOfOrg, signatureURL, stampURL string, _ signuc.PDFLook) (signuc.InitResult, error) {
	f.record("Init", regNo, fullName, filename, string(pdf), onBehalfOfOrg, signatureURL, stampURL)
	return signuc.InitResult{SessionID: "live"}, nil
}

func (f *fakeSigner) InitDigest(_ context.Context, regNo, fullName, digestHex, displayText, docName, onBehalfOfOrg string) (signuc.InitResult, error) {
	f.record("InitDigest", regNo, fullName, digestHex, displayText, docName, onBehalfOfOrg)
	return signuc.InitResult{SessionID: "digest"}, nil
}

func (f *fakeSigner) Completed(_ context.Context, ownerRegNo, sessionID string) (signuc.Completed, error) {
	f.record("Completed", ownerRegNo, sessionID)
	return signuc.Completed{}, nil
}

func (f *fakeSigner) VerifiedDigest(_ context.Context, ownerRegNo, sessionID string) (string, error) {
	f.record("VerifiedDigest", ownerRegNo, sessionID)
	return "digest-b64", nil
}

func (f *fakeSigner) Poll(_ context.Context, ownerRegNo, sessionID string) (string, error) {
	f.record("Poll", ownerRegNo, sessionID)
	return StateRunning, nil
}

func (f *fakeSigner) Download(_ context.Context, ownerRegNo, sessionID string) (signuc.DownloadResult, error) {
	f.record("Download", ownerRegNo, sessionID)
	return signuc.DownloadResult{Filename: "signed.pdf"}, nil
}

func (f *fakeSigner) Stamp(_ context.Context, ownerRegNo, sessionID string) (signuc.DownloadResult, error) {
	f.record("Stamp", ownerRegNo, sessionID)
	return signuc.DownloadResult{Filename: "signed.pdf"}, nil
}

func sameArgs(t *testing.T, f *fakeSigner, call string, want ...any) {
	t.Helper()
	if len(f.calls) == 0 || f.calls[len(f.calls)-1] != call {
		t.Fatalf("last call = %v, want %s", f.calls, call)
	}
	if len(f.args) != len(want) {
		t.Fatalf("%s args = %v, want %v", call, f.args, want)
	}
	for i := range want {
		if f.args[i] != want[i] {
			t.Errorf("%s arg %d = %v, want %v", call, i, f.args[i], want[i])
		}
	}
}

func TestALiveServiceHandsEachCallToTheLibraryUnchanged(t *testing.T) {
	ctx := context.Background()
	signer := &fakeSigner{}
	s := &Service{sign: signer}

	if _, err := s.SignPDF(ctx, SignRequest{
		RegNo: "УБ1", FullName: "Бат", FileName: "a.pdf", PDF: []byte("%PDF"),
		OnBehalfOfOrg: "NTRMN-1", SignatureURL: "https://sig", StampURL: "https://stamp",
	}); err != nil {
		t.Fatal(err)
	}
	sameArgs(t, signer, "Init", "УБ1", "Бат", "a.pdf", "%PDF", "NTRMN-1", "https://sig", "https://stamp")

	if _, err := s.PollSign(ctx, "УБ1", "sess"); err != nil {
		t.Fatal(err)
	}
	sameArgs(t, signer, "Poll", "УБ1", "sess")

	if _, err := s.DownloadSigned(ctx, "УБ1", "sess"); err != nil {
		t.Fatal(err)
	}
	sameArgs(t, signer, "Download", "УБ1", "sess")

	if _, err := s.StampSigned(ctx, "УБ1", "sess"); err != nil {
		t.Fatal(err)
	}
	sameArgs(t, signer, "Stamp", "УБ1", "sess")

	if _, err := s.VerifiedDigest(ctx, "УБ1", "sess"); err != nil {
		t.Fatal(err)
	}
	sameArgs(t, signer, "VerifiedDigest", "УБ1", "sess")

	if _, err := s.Completed(ctx, "УБ1", "sess"); err != nil {
		t.Fatal(err)
	}
	sameArgs(t, signer, "Completed", "УБ1", "sess")
}

func TestSignDigestFallsBackToTheConfiguredDisplayText(t *testing.T) {
	ctx := context.Background()
	signer := &fakeSigner{}
	s := &Service{sign: signer, displayText: "Гүйлгээ батлах"}

	if _, err := s.SignDigest(ctx, "УБ1", "Бат", "abcd", "", "tx", ""); err != nil {
		t.Fatal(err)
	}
	sameArgs(t, signer, "InitDigest", "УБ1", "Бат", "abcd", "Гүйлгээ батлах", "tx", "")

	// The caller's own text is what the citizen reads when there is one.
	if _, err := s.SignDigest(ctx, "УБ1", "Бат", "abcd", "10,000₮ шилжүүлэх", "tx", "NTRMN-1"); err != nil {
		t.Fatal(err)
	}
	sameArgs(t, signer, "InitDigest", "УБ1", "Бат", "abcd", "10,000₮ шилжүүлэх", "tx", "NTRMN-1")
}

// A trust store that cannot be built stops a production deployment that signs
// live; everywhere else it is logged and signatures fail closed.
func TestRequireSignTrust(t *testing.T) {
	broken := errors.New("no anchor")
	if err := requireSignTrust(broken, true, true); err == nil {
		t.Error("production with live signing started without a trust store")
	}
	for _, c := range []struct {
		name             string
		production, live bool
	}{
		{"development", false, true},
		{"production without e-ID signing", true, false},
		{"development without e-ID signing", false, false},
	} {
		if err := requireSignTrust(broken, c.production, c.live); err != nil {
			t.Errorf("%s was refused: %v", c.name, err)
		}
	}
	if err := requireSignTrust(nil, true, true); err != nil {
		t.Errorf("a built trust store was refused: %v", err)
	}
}
