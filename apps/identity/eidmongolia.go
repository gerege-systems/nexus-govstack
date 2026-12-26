package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gerege-systems/eid-mongolia-sdk-go"
)

// eidMongolia is the national electronic identity (eidmongolia.mn). A person
// proves who they are with the PIN of the e-ID application on their phone; the
// PIN stays there, and what comes back is signed with their certificate.
type eidMongolia struct {
	client     *eid.Client
	revocation eid.RevocationChecker
	mode       eid.RevocationMode
}

const personPrefix = "PNOMN-"

var (
	civilNumber = regexp.MustCompile(`^[0-9]{6,14}$`)
	// registerNumber is the older one, which people know by heart.
	registerNumber = regexp.MustCompile(`^[А-ЯЁӨҮ]{2}[0-9]{8}$`)
	proofForm      = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)
)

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
	mode := eid.RevocationHardFail
	switch v := os.Getenv("EID_REVOCATION"); v {
	case "", string(eid.RevocationHardFail):
	case string(eid.RevocationSoftFail):
		mode = eid.RevocationSoftFail
	default:
		return nil, fmt.Errorf("EID_REVOCATION is hard-fail or soft-fail, not %q", v)
	}
	return newEIDMongolia(config, eid.NewOCSPChecker(eid.OCSPOptions{}), mode)
}

func newEIDMongolia(config eid.Config, check eid.RevocationChecker, mode eid.RevocationMode) (*eidMongolia, error) {
	client, err := eid.NewClient(config)
	if err != nil {
		return nil, err
	}
	return &eidMongolia{client, check, mode}, nil
}

// The application is on the person's own phone and opens with a PIN.
func (*eidMongolia) acr() string             { return "idbb:acr:linked-wallet-static-code" }
func (*eidMongolia) amr() []string           { return []string{"eid", "mfa"} } // the key on their phone, and its PIN
func (*eidMongolia) factors() [][]authFactor { return [][]authFactor{{{Type: "Wallet"}}} }
func (*eidMongolia) claims() []string {
	return []string{"name", "given_name", "family_name", "gender", "birthdate", claimGerege}
}
func (*eidMongolia) knows(id string) bool {
	return civilNumber.MatchString(id) || registerNumber.MatchString(id)
}

// eidState is what has to be kept of a request to check its answer. It has the
// session's secret, and is encrypted in the database.
type eidState struct {
	Session string                 `json:"session"`
	ACSP    *eid.ACSPContext       `json:"acsp"`
	Link    *eid.DeviceLinkSession `json:"link,omitempty"`
	// Verifier comes back with the person from the application on the same phone.
	Verifier string `json:"verifier,omitempty"`
}

func (s *eidState) samePhone() bool {
	return s.Link != nil && s.ACSP != nil && s.ACSP.InitialCallbackURL != ""
}

func screen(text string) []eid.Interaction {
	return []eid.Interaction{{Type: "displayTextAndPIN", DisplayText60: clip(text)}}
}

func started(s eidState, code string, expires time.Time) (begun, error) {
	state, err := json.Marshal(s)
	if expires.IsZero() {
		expires = time.Now().Add(attemptLife)
	}
	return begun{state: state, code: code, expires: expires}, err
}

func (e *eidMongolia) ask(ctx context.Context, id, text string) (begun, error) {
	s, err := e.client.Auth.NotificationByEtsi(ctx, personPrefix+id, screen(text), nil)
	var api *eid.APIError
	if errors.As(err, &api) && api.Status >= 400 && api.Status < 500 && api.Status != http.StatusTooManyRequests {
		return begun{}, errNoSuchPerson
	}
	if err != nil {
		return begun{}, fmt.Errorf("eidmongolia.mn: ask: %w", err)
	}
	return started(eidState{Session: s.SessionID, ACSP: s.ACSP}, s.VC, s.ExpiresAt)
}

func (e *eidMongolia) show(ctx context.Context, text, callback string) (begun, error) {
	s, err := e.client.Auth.DeviceLinkAnonymous(ctx, screen(text), &eid.AuthOptions{CallbackURL: callback})
	var api *eid.APIError
	if callback != "" && errors.As(err, &api) && api.Status >= 400 && api.Status < 500 && api.Status != http.StatusTooManyRequests {
		slog.WarnContext(ctx, "eidmongolia.mn does not take this block's return address; the code is shown instead", "callback", callback, "error", err)
		s, err = e.client.Auth.DeviceLinkAnonymous(ctx, screen(text), nil)
	}
	if err != nil {
		return begun{}, fmt.Errorf("eidmongolia.mn: show: %w", err)
	}
	return started(eidState{Session: s.SessionID, ACSP: s.ACSP, Link: s}, s.VC, s.ExpiresAt)
}

func (*eidMongolia) link(state []byte) (string, error) {
	var s eidState
	if err := json.Unmarshal(state, &s); err != nil || s.Link == nil || s.samePhone() {
		return "", errors.Join(errors.New("the request has no link"), err)
	}
	// It changes every second, so that a picture of it is soon worth nothing.
	return eid.BuildDeviceLink(s.Link.LinkInput(eid.LinkQR, "mon"))
}

func (*eidMongolia) app(state []byte) string {
	var s eidState
	if json.Unmarshal(state, &s) != nil || !s.samePhone() {
		return ""
	}
	link, _ := eid.BuildDeviceLink(s.Link.LinkInput(eid.LinkWeb2App, "mon"))
	return link
}

func (*eidMongolia) returned(state []byte, session, proof string) []byte {
	var s eidState
	if json.Unmarshal(state, &s) != nil || !s.samePhone() || s.Session != session || !proofForm.MatchString(proof) {
		return nil
	}
	s.Verifier = proof
	state, _ = json.Marshal(s) // it was JSON a moment ago
	return state
}

func (*eidMongolia) back(state []byte) bool {
	var s eidState
	return json.Unmarshal(state, &s) == nil && s.Verifier != ""
}

func (e *eidMongolia) result(ctx context.Context, state []byte) (outcome, *evidence, error) {
	return e.poll(ctx, state, time.Second)
}

func (e *eidMongolia) poll(ctx context.Context, state []byte, wait time.Duration) (outcome, *evidence, error) {
	var s eidState
	if err := json.Unmarshal(state, &s); err != nil {
		return waiting, nil, err
	}
	r, err := e.client.Session.Poll(ctx, s.Session, wait)
	var api *eid.APIError
	switch {
	case errors.As(err, &api) && api.Status == http.StatusNotFound:
		return expired, nil, nil
	case err != nil:
		return waiting, nil, fmt.Errorf("eidmongolia.mn: result: %w", err)
	case r.State != eid.StateComplete:
		return waiting, nil, nil
	case r.EndResult == eid.EndResultTimeout:
		return expired, nil, nil
	case r.EndResult != eid.EndResultOK:
		return refused, nil, nil
	}
	how := eid.ValidateAuthOptions{ExpectedFlowType: eid.FlowNotification}
	if s.samePhone() {
		// The page that waits has only seen that somebody approved. Whoever comes
		// back from the application has the proof that it was on this phone:
		// without it, a link sent to another would sign its sender in as them.
		if s.Verifier == "" {
			return waiting, nil, nil
		}
		how = eid.ValidateAuthOptions{ExpectedFlowType: eid.FlowWeb2App, UserChallengeVerifier: s.Verifier}
	} else if s.Link != nil {
		how.ExpectedFlowType = eid.FlowQR
	}
	who, err := e.check(ctx, r, s.ACSP, how)
	if errors.Is(err, eid.ErrOCSPNoAnswer) {
		// Nothing is wrong with the approval: the next try may get an answer.
		return waiting, nil, fmt.Errorf("eidmongolia.mn: is the certificate revoked: %w", err)
	}
	if err != nil {
		slog.WarnContext(ctx, "an answer from eidmongolia.mn did not verify", "reason", err.Error(), "log_type", "security")
		return refused, nil, nil
	}
	return approved, who, nil
}

// check takes no one's word that a person approved: the signature is made with
// the person's own certificate, issued under the national root and not revoked.
func (e *eidMongolia) check(ctx context.Context, r *eid.SessionResult, sent *eid.ACSPContext, how eid.ValidateAuthOptions) (*evidence, error) {
	v, err := e.client.Validator.ValidateAuth(r, sent, how)
	if err != nil {
		return nil, err
	}
	if _, err := e.client.Validator.CheckRevocationWith(ctx, v.Certificate, e.revocation, e.mode); err != nil {
		return nil, err
	}
	id, ok := strings.CutPrefix(v.Subject.SerialNumber, personPrefix)
	if !ok || !civilNumber.MatchString(id) {
		return nil, errors.New("the certificate is not a citizen's")
	}
	who := &evidence{id: id, attributes: map[string]string{}}
	set := func(claim, value string) {
		if value != "" {
			who.attributes[claim] = value
		}
	}
	names := func(tag, given, family string) {
		set("given_name"+tag, given)
		set("family_name"+tag, family)
		set("name"+tag, strings.TrimSpace(family+" "+given))
	}
	// The register's own words come outside the signature, so they count only
	// when they are about the person who signed.
	p := r.Person
	if !eid.PersonMatchesCertificate(p, v.Subject) {
		names("", v.Subject.GivenName, v.Subject.Surname)
		return who, nil
	}
	who.register = strings.ToUpper(strings.TrimSpace(p.RegNo))
	names("", p.FirstName, p.LastName)
	names("#en", p.FirstNameEn, p.LastNameEn)
	set("birthdate", p.BirthDate)
	if p.GeID > 0 {
		set(claimGerege, strconv.FormatInt(p.GeID, 10))
	}
	set("gender", map[string]string{"M": "male", "F": "female", "X": "other"}[p.Gender])
	return who, nil
}

// answer never takes a PIN: it asks on the person's phone, and waits there for
// less than the minute after which this block gives up on an answer.
func (e *eidMongolia) answer(ctx context.Context, id, text string, given challenge) (*evidence, error) {
	if given.AuthFactorType != "WLA" {
		return nil, errNotProven
	}
	b, err := e.ask(ctx, id, text)
	if errors.Is(err, errNoSuchPerson) {
		return nil, errNotProven
	}
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	for {
		got, who, err := e.poll(ctx, b.state, 10*time.Second)
		switch {
		case ctx.Err() != nil:
			return nil, errNotProven
		case err != nil:
			return nil, err
		case got == approved:
			return who, nil
		case got != waiting:
			return nil, errNotProven
		}
	}
}
