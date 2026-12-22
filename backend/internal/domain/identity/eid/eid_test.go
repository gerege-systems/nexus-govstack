package eid_test

import (
	"context"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/identity/eid"
)

func TestEIDAppSessionFlow(t *testing.T) {
	// The mock rail runs only in a named non-production environment; anywhere
	// else the flag is refused and the live gateway would be called.
	t.Setenv("ENVIRONMENT", "test")
	t.Setenv("EID_MOCK_MODE", "true")
	service := eid.NewEIDService()
	now := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	service.SetClock(func() time.Time { return now })
	started, err := service.StartByNationalID(context.Background(), "AA90010111", "")
	if err != nil || started.SessionID == "" || started.VerificationCode == "" || !started.Mock {
		t.Fatalf("invalid start result: %#v, %v", started, err)
	}
	// A mock session waits for a developer's approval, however long it takes;
	// the poll holds open meanwhile, as the real rail's does, until the caller
	// gives up.
	now = now.Add(time.Minute)
	waiting, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	first, err := service.Poll(waiting, started.SessionID)
	if err != nil || first.State != "RUNNING" {
		t.Fatalf("expected RUNNING until approved, got %#v, %v", first, err)
	}
	if service.ApproveMock("mock-unknown") {
		t.Fatal("approved a session the mock does not hold")
	}
	if !service.ApproveMock(started.SessionID) {
		t.Fatal("could not approve the mock session")
	}
	complete, err := service.Poll(context.Background(), started.SessionID)
	if err != nil || complete.State != "COMPLETE" || complete.Identity == nil || !complete.Identity.VerifiedStatus {
		t.Fatalf("expected verified COMPLETE, got %#v, %v", complete, err)
	}
}

// EID_MOCK_APPROVE_AFTER brings back the approval that lands on its own.
func TestEIDMockApprovesAfterWhenAsked(t *testing.T) {
	t.Setenv("ENVIRONMENT", "test")
	t.Setenv("EID_MOCK_MODE", "true")
	t.Setenv("EID_MOCK_APPROVE_AFTER", "1.5s")
	service := eid.NewEIDService()
	now := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	service.SetClock(func() time.Time { return now })
	started, err := service.StartByNationalID(context.Background(), "AA90010111", "")
	if err != nil {
		t.Fatal(err)
	}
	waiting, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if first, _ := service.Poll(waiting, started.SessionID); first.State != "RUNNING" {
		t.Fatalf("expected RUNNING, got %#v", first)
	}
	now = now.Add(1600 * time.Millisecond)
	if complete, _ := service.Poll(context.Background(), started.SessionID); complete.State != "COMPLETE" {
		t.Fatalf("expected COMPLETE after 1.5s, got %#v", complete)
	}
}
