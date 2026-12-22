/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package eid

import (
	"context"
	"fmt"
	"hash/fnv"
	"os"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	coreeid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
)

// mockApproveAfter is how long a mock session waits before it reads as
// approved on its own: never, unless EID_MOCK_APPROVE_AFTER (a Go duration,
// e.g. 1.5s) says so. A mock session waits for a developer's approval
// (ApproveMock, the screens' «Dev нэвтрэх») the way a real one waits for a
// phone — a sign-in that finished by itself a second after the dialog opened
// left nobody time to look at the dialog.
func mockApproveAfter() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("EID_MOCK_APPROVE_AFTER")); err == nil && d > 0 {
		return d
	}
	return 0
}

type mockSession struct {
	created  time.Time
	identity EIDIdentity
	approved bool
}

// mockApproved reports whether a mock session reads as approved now.
func (s *EIDService) mockApproved(m mockSession) bool {
	after := mockApproveAfter()
	return m.approved || (after > 0 && s.clock().Sub(m.created) >= after)
}

// pollMock holds a poll open until the session is approved, the caller goes
// away, or PollWindow passes — as the real rail does. A mock that answered at
// once had every screen asking twice a second while it waited for «Dev
// нэвтрэх», which the poll budget (sized for a long poll) refused.
func (s *EIDService) pollMock(ctx context.Context, sessionID string) *PollResult {
	deadline := time.Now().Add(PollWindow)
	for {
		s.mockMu.Lock()
		session, ok := s.mockSessions[sessionID]
		s.mockMu.Unlock()
		if !ok {
			return &PollResult{State: coreeid.StateExpired}
		}
		if s.mockApproved(session) {
			identity := session.identity
			return &PollResult{State: coreeid.StateComplete, Identity: &identity}
		}
		if !time.Now().Before(deadline) {
			return &PollResult{State: coreeid.StateRunning}
		}
		select {
		case <-ctx.Done():
			return &PollResult{State: coreeid.StateRunning}
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// ApproveMock approves a mock session, as the citizen's phone would. False
// off the mock rail, in production, or for a session it does not hold.
func (s *EIDService) ApproveMock(sessionID string) bool {
	if !s.mockMode || config.IsProduction() {
		return false
	}
	s.mockMu.Lock()
	defer s.mockMu.Unlock()
	m, ok := s.mockSessions[sessionID]
	if !ok {
		return false
	}
	m.approved = true
	s.mockSessions[sessionID] = m
	return true
}

func (s *EIDService) startMock(nationalID string, deviceLink bool) *StartResult {
	if nationalID == "" {
		nationalID = "AA90010111"
	}
	sessionID := fmt.Sprintf("mock-%d", time.Now().UnixNano())
	s.mockMu.Lock()
	s.mockSessions[sessionID] = mockSession{created: s.clock(), identity: EIDIdentity{
		CivilID: "CID-" + nationalID, RegNumber: nationalID, FirstName: "Баталгаажсан", LastName: "Иргэн",
		// The whole person block a real session carries (eid-mongolia-sdk-go Person), so that what
		// reads it — the profile details (00205) — looks locally as it does against the CA.
		FamilyName: "Боржигон", FirstNameEn: "BATALGAAJSAN", LastNameEn: "IRGEN", BirthDate: "1990-01-01", Gender: "M", Nationality: "MNG",
		GeID: mockGeID(nationalID), CertificateSerial: "MOCK-" + nationalID, CertificateIssuer: "CN=e-ID Mongolia Mock CA",
		Email: strings.ToLower(nationalID) + "@eidmongolia.mn", AuthMethod: AuthMethodPKISignature, VerifiedStatus: true, AuthenticatedAt: time.Now(),
	}}
	s.mockMu.Unlock()
	link := ""
	if deviceLink {
		link = sessionID
	}
	return &StartResult{SessionID: sessionID, DeviceLinkURL: link, VerificationCode: "2026", ExpiresAt: time.Now().Add(2 * time.Minute).Format(time.RFC3339), Mock: !config.IsProduction()}
}

// mockGeID is the Gerege number the mock gives a register: 400080 for the default person, as it always was, and a
// number of its own, the same every time, for any other — two registers are two people, not one account twice.
func mockGeID(nationalID string) int64 {
	if nationalID == "AA90010111" {
		return 400080
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(nationalID))
	return 500000 + int64(h.Sum32()%400000)
}
