package eid

import (
	"context"
	"testing"
	"time"

	coreeid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// A decoy runs like an unanswered push and then expires; it never completes.
func TestADecoySessionRunsThenExpires(t *testing.T) {
	now := time.Now()
	s := &EIDService{now: func() time.Time { return now }}

	started := s.StartDecoy(context.Background())
	if started.SessionID == "" || len(started.VerificationCode) != 4 {
		t.Fatalf("the decoy does not look like a started session: %+v", started)
	}

	// A poll that is dropped straight away still answers RUNNING.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err := s.poll(ctx, started.SessionID)
	if err != nil || result.State != coreeid.StateRunning {
		t.Fatalf("a live decoy answered %+v, %v; want RUNNING", result, err)
	}

	now = now.Add(decoyTTL + time.Second)
	result, err = s.poll(context.Background(), started.SessionID)
	if err != nil || result.State != coreeid.StateExpired {
		t.Fatalf("an expired decoy answered %+v, %v; want EXPIRED", result, err)
	}
}

// A decoy is told apart from a real push neither by its lifetime nor by the
// replica a poll lands on: a real push stays RUNNING for over nine minutes and
// its record is in the database, so a decoy's is too.
func TestADecoyRunsOnEveryReplicaAsLongAsARealPush(t *testing.T) {
	if decoyTTL < 9*time.Minute {
		t.Errorf("a decoy expires after %s; a real push is still RUNNING after nine minutes", decoyTTL)
	}
	ctx := context.Background()
	pool := testutil.DB(t)

	one, other := &EIDService{}, &EIDService{mockMode: true}
	one.KeepDecoysIn(pool)
	other.KeepDecoysIn(pool)
	started := one.StartDecoy(ctx)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM registry.eid_rp_pending WHERE session_id = $1`, decoyKey(started.SessionID))
	})

	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	result, err := other.poll(short, started.SessionID)
	if err != nil || result.State != coreeid.StateRunning {
		t.Fatalf("the decoy polled on another replica answered %+v, %v; want RUNNING", result, err)
	}
}
