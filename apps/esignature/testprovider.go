package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"sync"
	"time"

	"github.com/digitorus/timestamp"
	"github.com/gerege-systems/eid-mongolia-sdk-go"
	"github.com/gerege-systems/eid-mongolia-sdk-go/pades"
	"golang.org/x/crypto/ocsp"
)

// testProvider is a national authority of its own, made anew at each start and
// kept in memory: citizens whose phones agree to everything after a while, a
// time stamp authority and an answer about revocation. The signatures are real,
// and worth nothing.
type testProvider struct {
	authority
	root, issuing, tsa testCertificate
	delay              time.Duration

	mu     sync.Mutex
	people map[string]testCertificate
	// For the tests of this package.
	says       outcome
	stampDown  bool
	ended      map[string]bool // the revoked, by serial number
	registered int
	asked      []string // what the phones showed
}

type testCertificate struct {
	*x509.Certificate
	key *rsa.PrivateKey
}

func newTestProvider(delay time.Duration) (*testProvider, error) {
	p := &testProvider{delay: delay, people: map[string]testCertificate{}, says: approved, ended: map[string]bool{}}
	ca := func(name string) *x509.Certificate {
		return &x509.Certificate{Subject: pkix.Name{CommonName: name}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	}
	var err error
	if p.root, err = issue(ca("TEST ONLY root"), nil); err != nil {
		return nil, err
	}
	if p.issuing, err = issue(ca("TEST ONLY citizens"), &p.root); err != nil {
		return nil, err
	}
	// RFC 3161 wants this use alone, and critical.
	use, err := asn1.Marshal([]asn1.ObjectIdentifier{{1, 3, 6, 1, 5, 5, 7, 3, 8}})
	if err != nil {
		return nil, err
	}
	if p.tsa, err = issue(&x509.Certificate{Subject: pkix.Name{CommonName: "TEST ONLY time stamps"}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtraExtensions: []pkix.Extension{{Id: asn1.ObjectIdentifier{2, 5, 29, 37}, Critical: true, Value: use}}}, &p.issuing); err != nil {
		return nil, err
	}
	p.authority, err = newAuthority(pemOf(p.root.Raw), pemOf(p.issuing.Raw), hex.EncodeToString(p.issuing.SubjectKeyId))
	return p, err
}

func issue(c *x509.Certificate, by *testCertificate) (testCertificate, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return testCertificate{}, err
	}
	if c.SerialNumber, err = rand.Int(rand.Reader, big.NewInt(1<<62)); err != nil {
		return testCertificate{}, err
	}
	c.NotBefore, c.NotAfter = time.Now().Add(-time.Hour), time.Now().AddDate(1, 0, 0)
	parent, signer := c, key
	if by != nil {
		parent, signer = by.Certificate, by.key
		c.OCSPServer, c.CRLDistributionPoints = []string{"http://ocsp.test/"}, []string{"http://crl.test/"}
	}
	der, err := x509.CreateCertificate(rand.Reader, c, parent, key.Public(), signer)
	if err != nil {
		return testCertificate{}, err
	}
	made, err := x509.ParseCertificate(der)
	return testCertificate{made, key}, err
}

// citizen makes a person's certificate when they first sign.
func (p *testProvider) citizen(id string) (testCertificate, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c, ok := p.people[id]; ok {
		return c, nil
	}
	// The statement that this is a qualified certificate (ETSI EN 319 412-5).
	qualified, err := asn1.Marshal([][]asn1.ObjectIdentifier{{{0, 4, 0, 1862, 1, 1}}})
	if err != nil {
		return testCertificate{}, err
	}
	c, err := issue(&x509.Certificate{Subject: pkix.Name{CommonName: "SORIL IRGEN", SerialNumber: personPrefix + id, ExtraNames: []pkix.AttributeTypeAndValue{
		{Type: asn1.ObjectIdentifier{2, 5, 4, 42}, Value: "IRGEN"}, {Type: asn1.ObjectIdentifier{2, 5, 4, 4}, Value: "SORIL"}}},
		KeyUsage: x509.KeyUsageContentCommitment, ExtraExtensions: []pkix.Extension{{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 1, 3}, Value: qualified}}}, &p.issuing)
	if err == nil {
		p.people[id] = c
	}
	return c, err
}

func (*testProvider) knows(id string) bool { return civilNumber.MatchString(id) }

type testState struct {
	At     time.Time `json:"at"`
	ID     string    `json:"id"`
	Digest []byte    `json:"digest"`
	Hash   int       `json:"hash"`
}

func (p *testProvider) begin(s testState) (begun, error) {
	s.At = time.Now().Add(p.delay)
	state, err := json.Marshal(s)
	return begun{state: state, code: "47222", expires: time.Now().Add(eid.DefaultSignSessionTTL)}, err
}

// choose knows everybody but those whose number ends in 000.
func (p *testProvider) choose(_ context.Context, id string) (begun, error) {
	if len(id) > 3 && id[len(id)-3:] == "000" {
		return begun{}, errNoCertificate
	}
	return p.begin(testState{ID: id})
}

func (p *testProvider) ask(_ context.Context, h holder, digest []byte, hash crypto.Hash, text, _ string) (begun, error) {
	p.mu.Lock()
	p.asked = append(p.asked, text)
	p.mu.Unlock()
	return p.begin(testState{ID: h.Device, Digest: digest, Hash: int(hash)})
}

func (p *testProvider) answer(raw []byte) (outcome, testState, testCertificate, error) {
	var s testState
	if err := json.Unmarshal(raw, &s); err != nil || p.phone(s.At) != approved {
		return p.phone(s.At), s, testCertificate{}, err
	}
	c, err := p.citizen(s.ID)
	return approved, s, c, err
}

func (p *testProvider) phone(at time.Time) outcome {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Now().Before(at) {
		return waiting
	}
	return p.says
}

func (p *testProvider) chosen(_ context.Context, raw []byte) (outcome, *holder, error) {
	got, s, c, err := p.answer(raw)
	if got != approved || err != nil {
		return got, nil, err
	}
	return approved, &holder{Certificate: c.Raw, Device: s.ID}, nil
}

func (p *testProvider) signed(_ context.Context, raw []byte) (outcome, []byte, error) {
	got, s, c, err := p.answer(raw)
	if got != approved || err != nil {
		return got, nil, err
	}
	signature, err := rsa.SignPKCS1v15(rand.Reader, c.key, crypto.Hash(s.Hash), s.Digest)
	return approved, signature, err
}

func (p *testProvider) register(context.Context, *pades.Completed, []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.registered++
	return nil
}

func (p *testProvider) revoked(_ context.Context, c *x509.Certificate) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ended[c.SerialNumber.String()], nil
}

func (p *testProvider) trust() trust {
	return trust{authority: p.authority, rootsDER: [][]byte{p.root.Raw}, chainDER: [][]byte{p.issuing.Raw}, tsa: "http://tsa.test/", http: noRedirects(p)}
}

// RoundTrip is the authority's servers, without a network.
func (p *testProvider) RoundTrip(r *http.Request) (*http.Response, error) {
	var body, out []byte
	var err error
	if r.Body != nil {
		if body, err = io.ReadAll(r.Body); err != nil {
			return nil, err
		}
		_ = r.Body.Close()
	}
	status := http.StatusOK
	switch r.URL.Host {
	case "tsa.test":
		p.mu.Lock()
		down := p.stampDown
		p.mu.Unlock()
		if down {
			status = http.StatusServiceUnavailable
			break
		}
		var q *timestamp.Request
		if q, err = timestamp.ParseRequest(body); err == nil {
			t := timestamp.Timestamp{HashAlgorithm: q.HashAlgorithm, HashedMessage: q.HashedMessage, Time: time.Now().UTC(), Nonce: q.Nonce,
				Policy: asn1.ObjectIdentifier{1, 2, 3}, AddTSACertificate: true, Certificates: []*x509.Certificate{p.issuing.Certificate}}
			out, err = t.CreateResponseWithOpts(p.tsa.Certificate, p.tsa.key, crypto.SHA256)
		}
	case "ocsp.test":
		var q *ocsp.Request
		if q, err = ocsp.ParseRequest(body); err == nil {
			by := p.issuing
			if q.SerialNumber.Cmp(p.issuing.SerialNumber) == 0 {
				by = p.root
			}
			a := ocsp.Response{Status: ocsp.Good, SerialNumber: q.SerialNumber, ThisUpdate: time.Now().UTC(), NextUpdate: time.Now().Add(time.Hour).UTC(), IssuerHash: crypto.SHA1}
			p.mu.Lock()
			if p.ended[q.SerialNumber.String()] {
				a.Status, a.RevokedAt = ocsp.Revoked, time.Now().Add(-time.Minute).UTC()
			}
			p.mu.Unlock()
			out, err = ocsp.CreateResponse(by.Certificate, by.Certificate, a, by.key)
		}
	default:
		status = http.StatusNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("the test authority: %w", err)
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(out)), Request: r}, nil
}
