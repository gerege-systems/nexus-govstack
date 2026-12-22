package rp

import (
	stdcrypto "crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"
)

// A signing certificate the way the CA's SIGN profile issues one:
// emailProtection, digitalSignature + contentCommitment, PNOMN-<civil id>.
func signLeaf(t *testing.T, parent *x509.Certificate, parentKey any, civilID string, ec bool, eku []x509.ExtKeyUsage, ku x509.KeyUsage) *citizen {
	t.Helper()
	var key, pub any
	if ec {
		k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		key, pub = k, &k.PublicKey
	} else {
		k, _ := rsa.GenerateKey(rand.Reader, 2048)
		key, pub = k, &k.PublicKey
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "Болд", SerialNumber: "PNOMN-" + civilID},
		NotBefore:    time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		ExtKeyUsage: eku, KeyUsage: ku, BasicConstraintsValid: true,
	}
	if ku&x509.KeyUsageContentCommitment != 0 {
		tpl.ExtraExtensions = qualified()
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, parent, pub, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return &citizen{key: key, cert: c}
}

const signKU = x509.KeyUsageDigitalSignature | x509.KeyUsageContentCommitment

var signEKU = []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection}

// signedDigest is a well-formed QUALIFIED response over digest, signed by who.
func signedDigest(t *testing.T, who *citizen, digest []byte) SignedDigest {
	t.Helper()
	block := map[string]any{"signatureProtocol": "RAW_DIGEST_SIGNATURE"}
	switch k := who.key.(type) {
	case *ecdsa.PrivateKey:
		sig, _ := ecdsa.SignASN1(rand.Reader, k, digest)
		block["value"], block["signatureAlgorithm"] = base64.StdEncoding.EncodeToString(sig), "ecdsa-with-SHA256"
	case *rsa.PrivateKey:
		sig, err := rsa.SignPSS(rand.Reader, k, stdcrypto.SHA256, digest, &rsa.PSSOptions{SaltLength: 32})
		if err != nil {
			t.Fatal(err)
		}
		block["value"], block["signatureAlgorithm"] = base64.StdEncoding.EncodeToString(sig), "rsassa-pss"
		block["signatureAlgorithmParameters"] = map[string]any{"hashAlgorithm": "SHA-256", "saltLength": 32, "trailerField": "0xbc",
			"maskGenAlgorithm": map[string]any{"algorithm": "id-mgf1", "parameters": map[string]any{"hashAlgorithm": "SHA-256"}}}
	}
	raw, _ := json.Marshal(block)
	return SignedDigest{
		Digest: digest, Signature: raw,
		CertValue: base64.StdEncoding.EncodeToString(who.cert.Raw), CertLevel: "QUALIFIED",
		RequestedLevel: "QUALIFIED", UserCivilID: "100000000017", UserRegNo: "ТТ90010111",
		SignerID: "ТТ90010111",
	}
}

func TestASignatureOverTheDigestVerifies(t *testing.T) {
	fc := newFakeChain(t)
	digest := sha256.Sum256([]byte("%PDF-1.7 гэрээ"))
	for _, ec := range []bool{false, true} {
		in := signedDigest(t, signLeaf(t, fc.issuing, fc.issKey, "100000000017", ec, signEKU, signKU), digest[:])
		if _, err := VerifySignedDigest(fc.trust, in); err != nil {
			t.Errorf("ecdsa=%v: %v", ec, err)
		}
		// Started with the civil id rather than the registration number.
		in.SignerID = "PNOMN-100000000017"
		if _, err := VerifySignedDigest(fc.trust, in); err != nil {
			t.Errorf("ecdsa=%v, by civil id: %v", ec, err)
		}
	}
}

func TestASignatureThatCannotBeTrustedIsRefused(t *testing.T) {
	fc := newFakeChain(t)
	digest := sha256.Sum256([]byte("%PDF-1.7 гэрээ"))
	other := sha256.Sum256([]byte("%PDF-1.7 өөр баримт"))
	good := func() *citizen { return signLeaf(t, fc.issuing, fc.issKey, "100000000017", false, signEKU, signKU) }

	// An issuer under the same root that is not a citizen issuer (05).
	orgKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	orgCA := issue(t, fc.root, fc.rootKey, &orgKey.PublicKey, pkix.Name{CommonName: "Test Organization CA"}, true, nil)
	fc.trust.Intermediates.AddCert(orgCA)

	cases := map[string]func() SignedDigest{
		"a different digest": func() SignedDigest {
			in := signedDigest(t, good(), other[:])
			in.Digest = digest[:]
			return in
		},
		"an issuer that is not a citizen CA": func() SignedDigest {
			return signedDigest(t, signLeaf(t, orgCA, orgKey, "100000000017", false, signEKU, signKU), digest[:])
		},
		"a clientAuth-only certificate": func() SignedDigest {
			return signedDigest(t, signLeaf(t, fc.issuing, fc.issKey, "100000000017", false,
				[]x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, signKU), digest[:])
		},
		"a sign-in certificate (no non-repudiation)": func() SignedDigest {
			return signedDigest(t, signLeaf(t, fc.issuing, fc.issKey, "100000000017", false,
				[]x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageEmailProtection},
				x509.KeyUsageDigitalSignature|x509.KeyUsageKeyEncipherment), digest[:])
		},
		"ADVANCED when QUALIFIED was asked for": func() SignedDigest {
			in := signedDigest(t, good(), digest[:])
			in.CertLevel = "ADVANCED"
			return in
		},
		"a person block naming somebody else": func() SignedDigest {
			in := signedDigest(t, good(), digest[:])
			in.UserCivilID = "222222222222"
			return in
		},
		"a signer other than the one asked": func() SignedDigest {
			in := signedDigest(t, good(), digest[:])
			in.SignerID = "АА00112233"
			return in
		},
		"no person block": func() SignedDigest {
			in := signedDigest(t, good(), digest[:])
			in.UserCivilID, in.UserRegNo = "", ""
			return in
		},
		"no signature": func() SignedDigest {
			in := signedDigest(t, good(), digest[:])
			in.Signature = nil
			return in
		},
		"a hash other than SHA-256": func() SignedDigest {
			in := signedDigest(t, good(), digest[:])
			in.Signature = json.RawMessage(strings.ReplaceAll(string(in.Signature), `"SHA-256"`, `"SHA-512"`))
			return in
		},
	}
	for name, build := range cases {
		_, err := VerifySignedDigest(fc.trust, build())
		t.Logf("%s: %v", name, err)
		if !errors.Is(err, ErrNotVerified) {
			t.Errorf("%s: got %v, want ErrNotVerified", name, err)
		}
	}
	if _, err := VerifySignedDigest(nil, signedDigest(t, good(), digest[:])); !errors.Is(err, ErrNotVerified) {
		t.Errorf("no trust store: got %v, want ErrNotVerified", err)
	}
}

// qualified is the qcStatements extension (QcCompliance) the CA writes into a
// signing certificate; without it the certificate supports ADVANCED only.
func qualified() []pkix.Extension {
	type statement struct{ ID asn1.ObjectIdentifier }
	der, _ := asn1.Marshal([]statement{{asn1.ObjectIdentifier{0, 4, 0, 1862, 1, 1}}})
	return []pkix.Extension{{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 1, 3}, Value: der}}
}
