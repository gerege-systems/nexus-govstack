package main

import (
	"context"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/gerege-systems/eid-mongolia-sdk-go"
	"github.com/gerege-systems/eid-mongolia-sdk-go/pades"
)

// eidMongolia is the national electronic identity (eidmongolia.mn). The key is
// in the e-ID application on the person's phone, and its PIN is typed there.
type eidMongolia struct {
	client     *eid.Client
	revocation eid.RevocationChecker
	authority
	tsa string
}

const personPrefix = "PNOMN-"

var civilNumber = regexp.MustCompile(`^[0-9]{6,14}$`)

func eidMongoliaFromEnv() (*eidMongolia, error) {
	config := eid.Config{
		BaseURL:     os.Getenv("EID_BASE_URL"),
		Credentials: eid.Credentials{RPUUID: os.Getenv("EID_RP_UUID"), RPName: os.Getenv("EID_RP_NAME"), APISecret: os.Getenv("EID_RP_SECRET")},
		Trust:       eid.TrustConfig{TrustAnchorsPEM: []string{eid.NationalRootCAPEM}},
	}
	if config.Credentials.RPUUID == "" || config.Credentials.RPName == "" || config.Credentials.APISecret == "" {
		return nil, errors.New("EID_RP_UUID, EID_RP_NAME and EID_RP_SECRET are needed: they are this system's registration at eidmongolia.mn")
	}
	// http.DefaultTransport carries the oldest version of TLS that this system
	// speaks, and its proxy.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	certFile, keyFile := os.Getenv("EID_CLIENT_CERT_FILE"), os.Getenv("EID_CLIENT_KEY_FILE")
	if (certFile == "") != (keyFile == "") {
		return nil, errors.New("EID_CLIENT_CERT_FILE and EID_CLIENT_KEY_FILE go together")
	}
	if certFile != "" {
		pair, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, fmt.Errorf("the certificate for eidmongolia.mn: %w", err)
		}
		if transport.TLSClientConfig == nil {
			transport.TLSClientConfig = &tls.Config{}
		}
		transport.TLSClientConfig.MinVersion = tls.VersionTLS13
		transport.TLSClientConfig.Certificates = []tls.Certificate{pair}
	}
	config.HTTPClient = &http.Client{Transport: transport}
	national, err := newAuthority(eid.NationalRootCAPEM, strings.Join(eid.CitizenIntermediatesPEM[:], "\n"), eid.CitizenIssuingCASKI)
	if err != nil {
		return nil, err
	}
	e, err := newEIDMongolia(config, eid.NewOCSPChecker(eid.OCSPOptions{}), national)
	if e != nil {
		e.tsa = os.Getenv("ESIGNATURE_TSA_URL")
	}
	return e, err
}

func newEIDMongolia(config eid.Config, check eid.RevocationChecker, a authority) (*eidMongolia, error) {
	client, err := eid.NewClient(config)
	if err != nil {
		return nil, err
	}
	return &eidMongolia{client: client, revocation: check, authority: a}, nil
}

func (*eidMongolia) knows(id string) bool { return civilNumber.MatchString(id) }

func (e *eidMongolia) trust() trust {
	return trust{authority: e.authority, tsa: e.tsa, http: noRedirects(http.DefaultTransport)}
}

// eidState is what has to be kept of a request to check its answer.
type eidState struct {
	Session     string                 `json:"session"`
	Digest      string                 `json:"digest,omitempty"`
	Hash        eid.HashAlgorithm      `json:"hash,omitempty"`
	Algorithm   eid.SignatureAlgorithm `json:"algorithm,omitempty"`
	Certificate []byte                 `json:"certificate,omitempty"`
}

func (e *eidMongolia) asked(s *eid.NotificationSession, err error, state eidState) (begun, error) {
	var api *eid.APIError
	switch {
	case errors.As(err, &api) && (api.Status == http.StatusNotFound || api.Status == http.StatusConflict):
		return begun{}, errNoCertificate
	case err != nil:
		return begun{}, fmt.Errorf("eidmongolia.mn: ask: %w", err)
	}
	state.Session = s.SessionID
	if s.Sign != nil {
		state.Digest, state.Hash, state.Algorithm = s.Sign.Digest, s.Sign.HashAlgorithm, s.Sign.SignatureAlgorithm
	}
	kept, err := json.Marshal(state)
	expires := s.ExpiresAt
	if expires.IsZero() {
		expires = time.Now().Add(eid.DefaultSignSessionTTL)
	}
	return begun{state: kept, code: s.VC, expires: expires}, err
}

func (e *eidMongolia) choose(ctx context.Context, id string) (begun, error) {
	s, err := e.client.Sign.CertificateChoiceByEtsi(ctx, personPrefix+id, nil)
	return e.asked(s, err, eidState{})
}

var eidHashes = map[crypto.Hash]struct {
	name      eid.HashAlgorithm
	algorithm eid.SignatureAlgorithm
}{
	crypto.SHA256: {eid.SHA256, eid.AlgSHA256WithRSA},
	crypto.SHA384: {eid.SHA384, eid.AlgSHA384WithRSA},
	crypto.SHA512: {eid.SHA512, eid.AlgSHA512WithRSA},
}

func (e *eidMongolia) ask(ctx context.Context, h holder, digest []byte, hash crypto.Hash, text, title string) (begun, error) {
	certificate, err := x509.ParseCertificate(h.Certificate)
	if err != nil {
		return begun{}, err
	}
	signer := &eid.Signer{DocumentNumber: h.Device, Certificate: certificate, CertChoiceSessionID: h.Choice}
	s, err := e.client.Sign.DigestForSigner(ctx, signer, base64.StdEncoding.EncodeToString(digest),
		[]eid.Interaction{{Type: "displayTextAndPIN", DisplayText60: text}},
		&eid.SignOptions{HashAlgorithm: eidHashes[hash].name, SignatureAlgorithm: eidHashes[hash].algorithm, FileName: title})
	return e.asked(s, err, eidState{Certificate: h.Certificate})
}

// answer waits a moment for the phone. result is nil unless the person agreed.
func (e *eidMongolia) answer(ctx context.Context, raw []byte) (outcome, *eid.SessionResult, eidState, error) {
	var state eidState
	if err := json.Unmarshal(raw, &state); err != nil {
		return waiting, nil, state, err
	}
	r, err := e.client.Session.Poll(ctx, state.Session, time.Second)
	var api *eid.APIError
	switch {
	case errors.As(err, &api) && api.Status == http.StatusNotFound:
		return expired, nil, state, nil
	case err != nil:
		return waiting, nil, state, fmt.Errorf("eidmongolia.mn: result: %w", err)
	case r.State != eid.StateComplete:
		return waiting, nil, state, nil
	case r.EndResult == eid.EndResultTimeout:
		return expired, nil, state, nil
	case r.EndResult != eid.EndResultOK:
		return refused, nil, state, nil
	}
	return approved, r, state, nil
}

func unverified(ctx context.Context, err error) outcome {
	slog.WarnContext(ctx, "an answer from eidmongolia.mn did not verify", "reason", err.Error(), "log_type", "security")
	return refused
}

func (e *eidMongolia) chosen(ctx context.Context, raw []byte) (outcome, *holder, error) {
	got, r, state, err := e.answer(ctx, raw)
	if got != approved || err != nil {
		return got, nil, err
	}
	signer, err := e.client.Validator.ValidateCertificateChoice(r, state.Session)
	if err != nil {
		return unverified(ctx, err), nil, nil
	}
	return approved, &holder{Certificate: signer.Certificate.Raw, Device: signer.DocumentNumber, Choice: state.Session}, nil
}

func (e *eidMongolia) signed(ctx context.Context, raw []byte) (outcome, []byte, error) {
	got, r, state, err := e.answer(ctx, raw)
	if got != approved || err != nil {
		return got, nil, err
	}
	certificate, err := x509.ParseCertificate(state.Certificate)
	if err != nil {
		return waiting, nil, err
	}
	// "OK" is a word: what counts is the person's own key over this digest.
	v, err := e.client.Validator.ValidateSign(r, state.Digest, state.Hash, eid.ValidateSignOptions{
		ExpectedFlowType: eid.FlowNotification, ExpectedAlgorithm: state.Algorithm, ExpectedCertificate: certificate})
	if err != nil {
		return unverified(ctx, err), nil, nil
	}
	signature, err := base64.StdEncoding.DecodeString(v.SignatureValueB64)
	if err != nil {
		return unverified(ctx, err), nil, nil
	}
	return approved, asn1Signature(signature, certificate.PublicKey), nil
}

func (e *eidMongolia) register(ctx context.Context, done *pades.Completed, raw []byte) error {
	var state eidState
	if err := json.Unmarshal(raw, &state); err != nil {
		return err
	}
	r, err := pades.Registration(done, pades.RegistrationOptions{Medium: eid.PDFMediumPhone, SessionID: state.Session})
	if err == nil {
		_, err = e.client.PDF.RegisterSignature(ctx, r)
	}
	if err != nil {
		return fmt.Errorf("eidmongolia.mn: register the document: %w", err)
	}
	return nil
}

func (e *eidMongolia) revoked(ctx context.Context, certificate *x509.Certificate) (bool, error) {
	status, err := e.client.Validator.CheckRevocationWith(ctx, certificate, e.revocation, eid.RevocationHardFail)
	if status == eid.RevocationRevoked {
		return true, nil
	}
	return false, err
}

// authority is a national public key infrastructure that issues certificates to
// citizens.
type authority struct {
	roots, chain *x509.CertPool
	// issuer is the key identifier of the one that issues to citizens, in hex.
	issuer string
}

func newAuthority(roots, chain, issuer string) (authority, error) {
	a := authority{x509.NewCertPool(), x509.NewCertPool(), issuer}
	for _, from := range []struct {
		pool *x509.CertPool
		text string
	}{{a.roots, roots}, {a.chain, chain}} {
		if !from.pool.AppendCertsFromPEM([]byte(from.text)) {
			return a, errors.New("the authority's certificates cannot be read")
		}
	}
	return a, nil
}

// person is whose certificate it is, checked up to the root at a time.
func (a authority) person(certificate *x509.Certificate, at time.Time) (string, error) {
	chains, err := certificate.Verify(x509.VerifyOptions{Roots: a.roots, Intermediates: a.chain, CurrentTime: at, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}})
	if err != nil {
		return "", err
	}
	id, citizen := strings.CutPrefix(certificate.Subject.SerialNumber, personPrefix)
	switch {
	case hex.EncodeToString(chains[0][1].SubjectKeyId) != a.issuer || !citizen || !civilNumber.MatchString(id):
		return "", errors.New("the certificate is not a citizen's")
	case certificate.KeyUsage&x509.KeyUsageContentCommitment == 0:
		return "", errors.New("the certificate is not for signatures")
	}
	return id, nil
}

func pemOf(certificate []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate}))
}

func noRedirects(t http.RoundTripper) *http.Client {
	return &http.Client{Timeout: 10 * time.Second, Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
