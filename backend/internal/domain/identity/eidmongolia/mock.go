package eidmongolia

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	signuc "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/sign"
)

// The mock rail serves canned ceremonies so the screens, the demo deployment
// and the tests run without a relying-party registration.
//
// It keeps the shape of the real thing — a ceremony that stays running for a
// moment, a four-digit verification code, a terminal completion — because the
// polling UI is the part most likely to be wrong, and a mock that completed
// instantly would never exercise it.
//
// What it cannot fake is the cryptography. The document comes back unchanged:
// no PKCS#7, no certificate chain, no timestamp. A document signed in mock mode
// is a demo artefact, and callers say so rather than presenting it as a
// qualified signature.

// mockApproval is how long a mock ceremony pretends the citizen is reaching for
// their phone.
const mockApproval = 2 * time.Second

type mockState struct {
	RegNo     string `json:"reg_no"`
	FileName  string `json:"file_name"`
	PDFBase64 string `json:"pdf_b64"`
	StartedAt string `json:"started_at"`
}

const mockPrefix = "mocksign:"

// mockStateTTL is how long a demo ceremony is kept.
const mockStateTTL = 30 * time.Minute

func (s *Service) mockStart(ctx context.Context, in SignRequest) (InitResult, error) {
	id, code := randomHex(16), randomDigits(4)
	// The signer's signature and stamp images go on as the real rail puts them,
	// so a mock signature shows what a real one would.
	if len(in.Marks) > 0 {
		marked, err := signuc.ApplyMarks(ctx, in.PDF, in.Marks)
		if err != nil {
			return InitResult{}, err
		}
		in.PDF = marked
	}

	raw, err := json.Marshal(mockState{
		RegNo:     in.RegNo,
		FileName:  in.FileName,
		PDFBase64: base64.StdEncoding.EncodeToString(in.PDF),
		StartedAt: time.Now().Format(time.RFC3339Nano),
	})
	if err != nil {
		return InitResult{}, err
	}
	store := &stateStore{db: s.db}
	if err := store.Set(ctx, mockPrefix+id, string(raw), mockStateTTL); err != nil {
		return InitResult{}, err
	}

	sum := sha256.Sum256(in.PDF)
	return InitResult{
		SessionID:        id,
		DocumentHash:     hex.EncodeToString(sum[:]),
		VerificationCode: code,
		Filename:         in.FileName,
	}, nil
}

func (s *Service) mockPoll(ctx context.Context, sessionID string) (string, error) {
	state, err := s.loadMock(ctx, sessionID)
	if err != nil {
		// A ceremony nobody can find has effectively expired, which is what the
		// real rail reports for a session e-ID has reaped.
		return StateExpired, nil //nolint:nilerr // absence is the answer, not a failure
	}
	// An unparseable timestamp is treated as "not yet approved" rather than an
	// error: this is the mock rail, and reporting a parse failure to a caller
	// polling a demo ceremony helps nobody.
	started, parseErr := time.Parse(time.RFC3339Nano, state.StartedAt)
	if parseErr != nil {
		return StateRunning, nil //nolint:nilerr // a demo ceremony keeps waiting rather than erroring
	}
	if time.Since(started) < mockApproval {
		return StateRunning, nil
	}
	return StateCompleted, nil
}

func (s *Service) mockDownload(ctx context.Context, sessionID string) (DownloadResult, error) {
	state, err := s.loadMock(ctx, sessionID)
	if err != nil {
		return DownloadResult{}, err
	}
	started, parseErr := time.Parse(time.RFC3339Nano, state.StartedAt)
	if parseErr != nil || time.Since(started) < mockApproval {
		return DownloadResult{}, errors.New("eidmongolia: the signing ceremony has not completed")
	}
	pdf, err := base64.StdEncoding.DecodeString(state.PDFBase64)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("eidmongolia: decoding the mock document: %w", err)
	}
	return DownloadResult{
		PDF:      pdf,
		Filename: strings.TrimSuffix(state.FileName, ".pdf") + "-signed.pdf",
	}, nil
}

func (s *Service) loadMock(ctx context.Context, sessionID string) (mockState, error) {
	store := &stateStore{db: s.db}
	raw, err := store.Get(ctx, mockPrefix+sessionID)
	if err != nil {
		return mockState{}, err
	}
	var state mockState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return mockState{}, fmt.Errorf("eidmongolia: decoding the mock ceremony: %w", err)
	}
	return state, nil
}

// crypto/rand.Read cannot fail (Go 1.24+), so these return no error.
func randomHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func randomDigits(n int) string {
	const digits = "0123456789"
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	for i := range buf {
		buf[i] = digits[int(buf[i])%len(digits)]
	}
	return string(buf)
}
