/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package sign

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	eidrp "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
)

// A fake e-ID that signs like the real one: a root, a citizen issuer below it,
// and a citizen's SIGN certificate (emailProtection, non-repudiation,
// PNOMN-<civil id>) whose key signs the digest the ceremony was opened with.
type signingCA struct {
	trust *eidrp.TrustStore
	key   *ecdsa.PrivateKey
	leaf  *x509.Certificate
	// newLeaf issues another SIGN certificate for the same citizen under
	// the same issuer, with its own key.
	newLeaf func() (*x509.Certificate, *ecdsa.PrivateKey)
	mu      sync.Mutex
	sent    map[string]any // the last initiate body
	digest  []byte         // what to sign; nil = what was sent
	answer  func(map[string]any)
	// reps is what the representations lookup lists.
	reps []map[string]any
	// certChoices and signStarts count the sessions opened; signPath is the
	// last PIN2 session's path; registered counts registrations, which
	// registerDown makes e-ID refuse with a 503.
	certChoices, signStarts, registered int
	signPath                            string
	registerDown                        bool
	// certsForbidden makes e-ID refuse to list certificates (no PKI_READ),
	// which sends a PDF ceremony to the phone's certificate choice.
	certsForbidden bool
}

func newSigningCA(t *testing.T) *signingCA {
	t.Helper()
	mk := func(tpl, parent *x509.Certificate, pub, parentKey any) *x509.Certificate {
		der, err := x509.CreateCertificate(rand.Reader, tpl, parent, pub, parentKey)
		if err != nil {
			t.Fatal(err)
		}
		c, _ := x509.ParseCertificate(der)
		return c
	}
	validity := func(tpl *x509.Certificate) *x509.Certificate {
		tpl.NotBefore, tpl.NotAfter = time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour)
		tpl.BasicConstraintsValid = true
		return tpl
	}
	rootKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	rootTpl := validity(&x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test Root"},
		IsCA: true, KeyUsage: x509.KeyUsageCertSign})
	root := mk(rootTpl, rootTpl, &rootKey.PublicKey, rootKey)
	issKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	issuing := mk(validity(&x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "Test Issuing CA"},
		IsCA: true, KeyUsage: x509.KeyUsageCertSign}), root, &issKey.PublicKey, rootKey)
	serial := int64(2)
	newLeaf := func() (*x509.Certificate, *ecdsa.PrivateKey) {
		serial++
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		return mk(validity(&x509.Certificate{SerialNumber: big.NewInt(serial),
			Subject:         pkix.Name{CommonName: "Болд", SerialNumber: "PNOMN-100000000017"},
			KeyUsage:        x509.KeyUsageDigitalSignature | x509.KeyUsageContentCommitment,
			ExtraExtensions: qualified(),
			ExtKeyUsage:     []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection}}), issuing, &key.PublicKey, issKey), key
	}
	leaf, key := newLeaf()

	trust := &eidrp.TrustStore{Roots: x509.NewCertPool(), Intermediates: x509.NewCertPool(),
		CitizenIssuers: map[string]bool{hex.EncodeToString(issuing.SubjectKeyId): true}}
	trust.Roots.AddCert(root)
	trust.Intermediates.AddCert(issuing)
	return &signingCA{trust: trust, key: key, leaf: leaf, newLeaf: newLeaf}
}

func (c *signingCA) handler(endResult string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		switch {
		case strings.Contains(r.URL.Path, "/organization/representations/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"personEtsi": "PNOMN-ТТ90010111", "representations": c.reps})
		case strings.Contains(r.URL.Path, "/certificates/etsi/"):
			if c.certsForbidden {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"title":"PKI_READ required"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"personEtsi": "PNOMN-ТТ90010111", "certificates": []map[string]any{
				{"documentNumber": "PNOMN-100000000017-MOCK-Q", "type": "SIGN", "keyMedium": "MOBILE", "status": "VALID",
					"certificateLevel": "QUALIFIED", "notBefore": "2026-01-01T00:00:00Z", "notAfter": "2031-01-01T00:00:00Z",
					"certValue": base64.StdEncoding.EncodeToString(c.leaf.Raw)},
				{"documentNumber": "PNOMN-100000000017-MOCK-A", "type": "AUTH", "keyMedium": "MOBILE", "status": "VALID",
					"certValue": base64.StdEncoding.EncodeToString(c.leaf.Raw)},
			}})
		case strings.Contains(r.URL.Path, "/signature/certificate-choice/"):
			c.certChoices++
			_, _ = w.Write([]byte(`{"sessionID":"cert-1","vc":{"value":"1111"}}`))
		case strings.Contains(r.URL.Path, "/signature/device-link/"):
			c.signStarts++
			c.signPath = r.URL.Path
			c.sent = map[string]any{}
			_ = json.NewDecoder(r.Body).Decode(&c.sent)
			_, _ = w.Write([]byte(`{"sessionID":"eid-1","sessionToken":"tok-1","sessionSecret":"c2VjcmV0LXNlY3JldA==","deviceLinkBase":"https://ca.test/dl","vc":{"value":"4722"}}`))
		case strings.Contains(r.URL.Path, "/signature/notification/"):
			c.signStarts++
			c.signPath = r.URL.Path
			c.sent = map[string]any{}
			_ = json.NewDecoder(r.Body).Decode(&c.sent)
			_, _ = w.Write([]byte(`{"sessionID":"eid-1","vc":{"value":"4722"}}`))
		case strings.Contains(r.URL.Path, "/pdf/signatures"):
			c.registered++
			if c.registerDown {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/session/cert-1"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"state":  "COMPLETE",
				"result": map[string]any{"endResult": "OK", "documentNumber": "PNOMN-100000000017-MOCK-Q"},
				"cert":   map[string]any{"value": base64.StdEncoding.EncodeToString(c.leaf.Raw), "certificateLevel": "QUALIFIED"},
			})
		default:
			digest := c.digest
			if digest == nil {
				// The digest flow sends it at the top; the SDK's PIN2 session
				// nests it in signatureProtocolParameters.
				sent, _ := c.sent["digest"].(string)
				if params, ok := c.sent["signatureProtocolParameters"].(map[string]any); ok {
					sent, _ = params["digest"].(string)
				}
				digest, _ = base64.StdEncoding.DecodeString(sent)
			}
			sig, _ := ecdsa.SignASN1(rand.Reader, c.key, digest)
			answer := map[string]any{
				"state": "COMPLETE", "signatureProtocol": "RAW_DIGEST_SIGNATURE",
				"result": map[string]any{"endResult": endResult},
				"signature": map[string]any{"value": base64.StdEncoding.EncodeToString(sig),
					"signatureAlgorithm": "ecdsa-with-SHA256", "signatureProtocol": "RAW_DIGEST_SIGNATURE"},
				"cert":   map[string]any{"value": base64.StdEncoding.EncodeToString(c.leaf.Raw), "certificateLevel": "QUALIFIED"},
				"person": map[string]any{"civilId": "100000000017", "regNo": "ТТ90010111"},
			}
			if c.answer != nil {
				c.answer(answer)
			}
			_ = json.NewEncoder(w).Encode(answer)
		}
	}
}

func startDigest(t *testing.T, u *usecase) InitResult {
	t.Helper()
	sum := sha256.Sum256([]byte("шилжүүлэг"))
	started, err := u.InitDigest(context.Background(), "ТТ90010111", "Иргэн", hex.EncodeToString(sum[:]), "Шилжүүлэг", "", "")
	if err != nil {
		t.Fatalf("initiate: %v", err)
	}
	return started
}

// A signature e-ID reports is completed only when it verifies — and kept.
func TestAVerifiedSignatureCompletesTheCeremonyWithItsEvidence(t *testing.T) {
	ca := newSigningCA(t)
	u, _ := newTestUsecase(t, ca.handler("OK"))
	u.cfg.Trust = ca.trust
	started := startDigest(t, u)

	if got := ca.sent["signatureProtocol"]; got != "RAW_DIGEST_SIGNATURE" {
		t.Errorf("signatureProtocol sent = %v, want RAW_DIGEST_SIGNATURE", got)
	}
	if got := ca.sent["certificateLevel"]; got != "QUALIFIED" {
		t.Errorf("certificateLevel sent = %v, want QUALIFIED", got)
	}
	state, err := u.Poll(context.Background(), "ТТ90010111", started.SessionID)
	if err != nil || state != "completed" {
		t.Fatalf("poll = %q, %v; want completed", state, err)
	}
	st, _ := u.loadState(context.Background(), started.SessionID)
	if st.SignerCert == "" || len(st.Signature) == 0 || st.SignerSerial != "PNOMN-100000000017" {
		t.Errorf("the evidence was not kept: cert %t, signature %t, serial %q", st.SignerCert != "", len(st.Signature) > 0, st.SignerSerial)
	}
}

// A digest signed in an organisation's name tells e-ID so, and the finished
// ceremony says which organisation e-ID confirmed — not the one asked for.
func TestADigestSignedForAnWorkspaceCarriesItThrough(t *testing.T) {
	ca := newSigningCA(t)
	ca.answer = func(answer map[string]any) {
		answer["onBehalfOf"] = map[string]any{"orgEtsi": "NTRMN-1234567", "orgName": "Тест ХХК"}
	}
	u, _ := newTestUsecase(t, ca.handler("OK"))
	u.cfg.Trust = ca.trust
	ctx := context.Background()
	sum := sha256.Sum256([]byte("гэрээ"))
	started, err := u.InitDigest(ctx, "ТТ90010111", "Иргэн", hex.EncodeToString(sum[:]), "Гэрээ", "", " ntrmn-1234567 ")
	if err != nil {
		t.Fatalf("initiate: %v", err)
	}
	if got := ca.sent["onBehalfOf"]; got != "NTRMN-1234567" {
		t.Errorf("onBehalfOf sent = %v", got)
	}
	if _, err := u.Completed(ctx, "ТТ90010111", started.SessionID); !errors.Is(err, ErrNotCompleted) {
		t.Errorf("a running ceremony reported %v, want ErrNotCompleted", err)
	}
	if state, err := u.Poll(ctx, "ТТ90010111", started.SessionID); err != nil || state != "completed" {
		t.Fatalf("poll = %q, %v", state, err)
	}
	if _, err := u.Completed(ctx, "АА00112233", started.SessionID); !errors.Is(err, ErrSessionNotFound) {
		t.Errorf("somebody else's ceremony answered %v", err)
	}
	done, err := u.Completed(ctx, "ТТ90010111", started.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if done.OnBehalfOfOrg != "NTRMN-1234567" || done.OnBehalfOfOrgName != "Тест ХХК" ||
		done.SignerSerial != "PNOMN-100000000017" || done.SignerCert == "" || done.SignedAt.IsZero() {
		t.Errorf("completed = %+v", done)
	}
}

// "OK" that does not verify is a failed ceremony, whatever the reason.
func TestAnUnverifiableSignatureFailsTheCeremony(t *testing.T) {
	other := sha256.Sum256([]byte("өөр баримт"))
	cases := map[string]func(ca *signingCA, u *usecase){
		"no trust store":           func(_ *signingCA, u *usecase) { u.cfg.Trust = nil },
		"a signature over another": func(ca *signingCA, _ *usecase) { ca.digest = other[:] },
		"no signature at all": func(ca *signingCA, _ *usecase) {
			ca.answer = func(a map[string]any) { delete(a, "signature") }
		},
		"a different citizen": func(ca *signingCA, _ *usecase) {
			ca.answer = func(a map[string]any) {
				a["person"] = map[string]any{"civilId": "100000000017", "regNo": "АА00112233"}
			}
		},
		"an ADVANCED certificate": func(ca *signingCA, _ *usecase) {
			ca.answer = func(a map[string]any) {
				a["cert"].(map[string]any)["certificateLevel"] = "ADVANCED"
			}
		},
	}
	for name, setup := range cases {
		ca := newSigningCA(t)
		u, _ := newTestUsecase(t, ca.handler("OK"))
		u.cfg.Trust = ca.trust
		setup(ca, u)
		started := startDigest(t, u)
		state, err := u.Poll(context.Background(), "ТТ90010111", started.SessionID)
		if err != nil || state != "failed" {
			t.Errorf("%s: poll = %q, %v; want failed", name, state, err)
		}
		if _, err := u.VerifiedDigest(context.Background(), "ТТ90010111", started.SessionID); !errors.Is(err, ErrFailed) {
			t.Errorf("%s: VerifiedDigest answered %v, want ErrFailed", name, err)
		}
	}
}

// A 403 is "not a representative" only when the signature was asked for in an
// organisation's name; otherwise it is this deployment lacking the right.
func TestA403IsNotARepresentationRefusalWithoutAnWorkspace(t *testing.T) {
	u, _ := newTestUsecase(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	_, err := u.InitDigest(context.Background(), "ТТ90010111", "Иргэн", strings.Repeat("ab", 32), "Шилжүүлэг", "", "")
	if err == nil || errors.Is(err, ErrNotRepresentative) {
		t.Fatalf("error is %v, want a generic refusal", err)
	}
	if !strings.Contains(err.Error(), "403") {
		t.Errorf("the refusal lost its status: %v", err)
	}
}

// e-ID's PAdES profile takes at most pades.MaxInputBytes, so a larger
// document is refused before the phone is asked anything.
func TestADocumentEIDCannotStampIsRefusedUpFront(t *testing.T) {
	u, _ := newTestUsecase(t, func(http.ResponseWriter, *http.Request) {
		t.Error("an oversized document reached e-ID")
	})
	big := make([]byte, 10<<20+1)
	if _, err := u.Init(context.Background(), "ТТ90010111", "Иргэн", "big.pdf", big, "", "", "", PDFLook{}); !errors.Is(err, ErrBadDocument) {
		t.Fatalf("error is %v, want ErrBadDocument", err)
	}
}

// failingCompletion refuses to store a completed state, as a database blip
// would, and stores everything else.
type failingCompletion struct {
	*memoryCache
	fail bool
}

func (c *failingCompletion) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	if c.fail && strings.Contains(value.(string), `"state":"completed"`) {
		return errors.New("database unavailable")
	}
	return c.memoryCache.Set(ctx, key, value, ttl)
}

// A completed signature that could not be stored is not reported as completed:
// the caller would go on to stamp a state that still says running. The poll
// fails, the state stays running, and the next poll completes it.
func TestAnUnstoredCompletionIsNotReportedAsCompleted(t *testing.T) {
	ca := newSigningCA(t)
	u, store := newTestUsecase(t, ca.handler("OK"))
	u.cfg.Trust = ca.trust
	flaky := &failingCompletion{memoryCache: store, fail: true}
	u.cache = flaky
	ctx := context.Background()
	started := startDigest(t, u)
	if state, err := u.Poll(ctx, "ТТ90010111", started.SessionID); err == nil {
		t.Fatalf("an unstored completion answered %q with no error", state)
	}
	flaky.fail = false
	if state, err := u.Poll(ctx, "ТТ90010111", started.SessionID); err != nil || state != "completed" {
		t.Fatalf("the next poll = %q, %v; want completed", state, err)
	}
}

// qualified is the qcStatements extension (QcCompliance) the CA writes into a
// signing certificate; without it the certificate supports ADVANCED only.
func qualified() []pkix.Extension {
	type statement struct{ ID asn1.ObjectIdentifier }
	der, _ := asn1.Marshal([]statement{{asn1.ObjectIdentifier{0, 4, 0, 1862, 1, 1}}})
	return []pkix.Extension{{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 1, 3}, Value: der}}
}
