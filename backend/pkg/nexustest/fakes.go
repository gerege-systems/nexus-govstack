/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexustest

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// EID is a nexus.EIDSigner in mock mode whose citizen approves at once: Poll
// answers completed with the registration number the ceremony was started for.
// State, when set, is answered instead and carries no identity.
//
// The zero value is ready to use; it is safe for concurrent calls.
type EID struct {
	State string

	mu       sync.Mutex
	sessions map[string]string
}

var _ nexus.EIDSigner = (*EID)(nil)

func (e *EID) Mode() string { return "mock" }

func (e *EID) StartSignature(_ context.Context, nationalID, _, _ string) (*nexus.SignatureCeremony, error) {
	nationalID = strings.ToUpper(strings.TrimSpace(nationalID))
	if nationalID == "" {
		return nil, errors.New("nexustest: a ceremony needs a registration number")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sessions == nil {
		e.sessions = map[string]string{}
	}
	id := fmt.Sprintf("nexustest-eid-%d", len(e.sessions)+1)
	e.sessions[id] = nationalID
	return &nexus.SignatureCeremony{SessionID: id, VerificationCode: "1234",
		ExpiresAt: time.Now().Add(5 * time.Minute).UTC().Format(time.RFC3339)}, nil
}

func (e *EID) Poll(_ context.Context, sessionID string) (*nexus.CeremonyState, error) {
	e.mu.Lock()
	reg, ok := e.sessions[sessionID]
	e.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("nexustest: no e-ID session %q", sessionID)
	}
	if e.State != "" && e.State != "completed" {
		return &nexus.CeremonyState{State: e.State}, nil
	}
	return &nexus.CeremonyState{State: "completed", Identity: &nexus.SignerIdentity{
		RegNumber: reg, FirstName: "Test", LastName: "Citizen",
		CertificateSerial: "nexustest", CertificateIssuer: "nexustest",
	}}, nil
}

// People is a nexus.UserIdentities: the registration number e-ID proved for
// each user id. A user not in the map has no e-ID, as an account opened with a
// password has none.
//
//	nexustest.Provide[nexus.UserIdentities](t, nexustest.People{alice: "УБ99010112"})
type People map[string]string

func (p People) UserOf(ctx context.Context) (nexus.UserIdentity, error) {
	claims, err := nexus.UserFromContext(ctx)
	if err != nil {
		return nexus.UserIdentity{}, err
	}
	reg, ok := p[claims.UserID]
	if !ok {
		return nexus.UserIdentity{}, nexus.ErrNoEID
	}
	return nexus.UserIdentity{UserID: claims.UserID, RegNumber: strings.ToUpper(strings.TrimSpace(reg))}, nil
}

// FreshSignIn is a nexus.FreshSignInChecker that answers the same for every
// session: Fresh says whether the sign-in counts, At when it was. Provide it
// for a module test of a step-up route —
//
//	nexus.Provide[nexus.FreshSignInChecker](&nexustest.FreshSignIn{Fresh: true})
//
// — and withdraw it in t.Cleanup (Provide[nexus.FreshSignInChecker](nil)).
// Handler's gates carry a session token, so a request through them reaches it.
type FreshSignIn struct {
	At    time.Time
	Fresh bool
	Err   error
}

var _ nexus.FreshSignInChecker = (*FreshSignIn)(nil)

func (f *FreshSignIn) SignedInWithin(context.Context, string, time.Duration) (time.Time, bool, error) {
	return f.At, f.Fresh, f.Err
}

// EmailVerifier is a nexus.EmailVerifier that mails nothing: every code it
// "sends" is Code ("123456" when empty). What it keeps from the real rail is
// what a module's logic depends on — a verification belongs to the workspace
// that sent it and answers ErrEmailCodeSpent to any other, a code is good
// once, and five wrong codes spend it. Disabled makes Enabled false and Send
// answer ErrEmailVerificationUnavailable; Sent lists the addresses written to.
//
//	rail := &nexustest.EmailVerifier{}
//	nexus.Provide[nexus.EmailVerifier](rail)
//	t.Cleanup(func() { nexus.Provide[nexus.EmailVerifier](nil) })
//
// The zero value is ready to use; it is safe for concurrent calls.
type EmailVerifier struct {
	Code     string
	Disabled bool

	mu      sync.Mutex
	pending map[string]*emailPending
	sent    []string
}

type emailPending struct {
	workspace string
	v         nexus.EmailVerification
	attempts  int
}

var _ nexus.EmailVerifier = (*EmailVerifier)(nil)

func (e *EmailVerifier) Enabled() bool { return !e.Disabled }

func (e *EmailVerifier) Send(_ context.Context, workspaceID string, req nexus.EmailVerificationRequest) (nexus.EmailVerification, error) {
	if e.Disabled {
		return nexus.EmailVerification{}, nexus.ErrEmailVerificationUnavailable
	}
	address := strings.ToLower(strings.TrimSpace(req.Email))
	if at := strings.LastIndex(address, "@"); at < 1 || at == len(address)-1 {
		return nexus.EmailVerification{}, nexus.ErrEmailInvalid
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pending == nil {
		e.pending = map[string]*emailPending{}
	}
	v := nexus.EmailVerification{
		ID: newUUID(), Email: address, Purpose: req.Purpose, ExpiresAt: time.Now().Add(10 * time.Minute),
	}
	e.pending[v.ID] = &emailPending{workspace: workspaceID, v: v}
	e.sent = append(e.sent, address)
	return v, nil
}

func (e *EmailVerifier) Check(_ context.Context, workspaceID, verificationID, code string) (nexus.EmailVerification, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p, ok := e.pending[verificationID]
	if !ok || p.workspace != workspaceID || p.v.Verified || p.attempts >= 5 {
		return nexus.EmailVerification{}, nexus.ErrEmailCodeSpent
	}
	p.attempts++
	want := e.Code
	if want == "" {
		want = "123456"
	}
	if strings.TrimSpace(code) != want {
		return nexus.EmailVerification{}, nexus.ErrEmailCodeWrong
	}
	now := time.Now()
	p.v.Verified, p.v.VerifiedAt = true, &now
	return p.v, nil
}

// Sent is every address a code went to, in order.
func (e *EmailVerifier) Sent() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.sent...)
}

// newUUID is a random version-4 UUID, the shape a real verification id has.
func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
