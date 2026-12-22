package emailverify

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// These tests exercise the flow against a real schema, because what they
// protect lives partly in SQL: the conditional UPDATE that spends one attempt
// at a time, the one that makes a code good exactly once, and the counts the
// local limits are computed from. The hosted service is stubbed — what is
// under test is this platform's half.
//
// They are skipped unless a migrated throwaway database is provided:
//
//	TEST_DATABASE_URL=postgres://... go test ./internal/domain/emailverify/...
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testutil.DB(t)
	t.Cleanup(pool.Close)
	return pool
}

type fixture struct {
	svc         *Service
	stub        *stubProvider
	pool        *pgxpool.Pool
	workspaceID string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	stub := newStubProvider(t)
	pool := testPool(t)

	var workspaceID string
	slug := fmt.Sprintf("emailverify-test-%d", time.Now().UnixNano())
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1, $2) RETURNING id::text`,
		slug, "Email verification integration test").Scan(&workspaceID); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	t.Cleanup(func() {
		// The schema cascades from registry.workspaces, so one delete clears this test's
		// verifications with it.
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1`, workspaceID)
	})

	return &fixture{svc: NewService(pool), stub: stub, pool: pool, workspaceID: workspaceID}
}

// send asks for a code and fails the test if it was not sent.
func (f *fixture) send(t *testing.T, email string) *Verification {
	t.Helper()
	v, err := f.svc.Send(context.Background(), f.workspaceID, Request{Email: email})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	return v
}

// row reads back what Check works from.
func (f *fixture) row(t *testing.T, id string) (status, requestID string, attempts int) {
	t.Helper()
	var rid *string
	if err := f.pool.QueryRow(context.Background(),
		`SELECT status, provider_request_id, attempts FROM workspace.email_verifications WHERE id = $1`,
		id).Scan(&status, &rid, &attempts); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if rid != nil {
		requestID = *rid
	}
	return status, requestID, attempts
}

// A send writes one PENDING row carrying the provider's request id, with no
// attempts spent and the local deadline when the provider names none.
func TestASendRecordsTheProvidersRequestID(t *testing.T) {
	f := newFixture(t)
	f.stub.set("/send", reply{status: http.StatusOK, body: `{"request_id":"req_recorded"}`})

	before := time.Now()
	sent, err := f.svc.Send(context.Background(), f.workspaceID, Request{
		Email: "User@Example.com", Purpose: "signup", Source: "io.gerege.nexus.contacts",
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if sent.Status != StatusPending {
		t.Fatalf("a fresh request is %q, want PENDING", sent.Status)
	}
	if sent.Email != "user@example.com" || sent.Purpose != "signup" || sent.Source != "io.gerege.nexus.contacts" {
		t.Fatalf("the row reads %+v", sent)
	}
	if _, payload := f.stub.seen("/send"); payload["to"] != "user@example.com" || payload["channel"] != "email" {
		t.Fatalf("the provider was sent %v", payload)
	}
	status, requestID, attempts := f.row(t, sent.ID)
	if status != "PENDING" || requestID != "req_recorded" || attempts != 0 {
		t.Fatalf("stored status=%q request_id=%q attempts=%d", status, requestID, attempts)
	}
	if lo, hi := before.Add(CodeTTL-time.Minute), time.Now().Add(CodeTTL+time.Minute); sent.ExpiresAt.Before(lo) || sent.ExpiresAt.After(hi) {
		t.Fatalf("with no expiry from the provider the row expires at %v, want about CodeTTL from now", sent.ExpiresAt)
	}
}

// The provider's deadline is the one that governs the code; ours was only a
// placeholder written before the call.
func TestTheProvidersExpiryReplacesThePlaceholder(t *testing.T) {
	f := newFixture(t)
	deadline := time.Now().Add(3 * time.Hour).UTC().Truncate(time.Second)
	f.stub.set("/send", reply{status: http.StatusOK,
		body: fmt.Sprintf(`{"request_id":"req_1","expires_at":%q}`, deadline.Format(time.RFC3339))})

	sent := f.send(t, "deadline@example.com")
	if !sent.ExpiresAt.UTC().Truncate(time.Second).Equal(deadline) {
		t.Fatalf("the row expires at %v, want the provider's %v", sent.ExpiresAt.UTC(), deadline)
	}
}

// A request the provider refused — or accepted without a request id, which
// can never be checked — must leave nothing behind.
func TestARefusedRequestLeavesNoRowBehind(t *testing.T) {
	for name, answer := range map[string]reply{
		"refused":       {status: http.StatusBadGateway, body: `{"error":"send_failed"}`},
		"no request id": {status: http.StatusOK, body: `{"ok":true}`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.stub.set("/send", answer)

			if _, err := f.svc.Send(context.Background(), f.workspaceID, Request{Email: "nowhere@example.com"}); !errors.Is(err, ErrUpstream) {
				t.Fatalf("got %v, want ErrUpstream", err)
			}
			var count int
			if err := f.pool.QueryRow(context.Background(),
				`SELECT COUNT(*) FROM workspace.email_verifications WHERE workspace_id = $1`,
				f.workspaceID).Scan(&count); err != nil {
				t.Fatalf("count: %v", err)
			}
			if count != 0 {
				t.Fatalf("%d rows survived, want none", count)
			}
		})
	}
}

// Without a key nothing can be asked for, and the provider must not be called
// to find that out.
func TestSendingWithoutAKeyIsRefusedLocally(t *testing.T) {
	f := newFixture(t)
	t.Setenv("EMAIL_VERIFY_API_KEY", "")

	if _, err := f.svc.Send(context.Background(), f.workspaceID, Request{Email: "nokey@example.com"}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("got %v, want ErrNotConfigured", err)
	}
	if calls, _ := f.stub.seen("/send"); calls != 0 {
		t.Fatalf("the provider was called %d times with no key configured", calls)
	}
}

// The recipient never asked for any of this. Writing to the same address twice
// in a minute is the shape of a mail-bombing tool, whoever is asking — and it
// is refused here rather than by provoking the provider's own limit.
func TestTheSameAddressIsNotWrittenToTwiceInAMinute(t *testing.T) {
	f := newFixture(t)
	f.send(t, "target@example.com")

	_, err := f.svc.Send(context.Background(), f.workspaceID, Request{Email: "TARGET@example.com"})
	var limited *RateLimitedError
	if !errors.As(err, &limited) {
		t.Fatalf("an immediate resend got %v, want a rate limit", err)
	}
	if limited.RetryAfter <= 0 || limited.RetryAfter > ResendInterval {
		t.Fatalf("Retry-After is %v, want it inside the resend interval", limited.RetryAfter)
	}
	if calls, _ := f.stub.seen("/send"); calls != 1 {
		t.Fatalf("the provider was called %d times, want the refused resend not to have reached it", calls)
	}
}

// The whole point: an approved code verifies the row, once.
func TestAnApprovedCodeVerifiesExactlyOnce(t *testing.T) {
	f := newFixture(t)
	sent := f.send(t, "user@example.com")
	f.stub.set("/check", reply{status: http.StatusOK, body: `{"status":"APPROVED"}`})

	confirmed, err := f.svc.Check(context.Background(), sent.ID, " 123456 ")
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if confirmed.Status != StatusVerified || confirmed.VerifiedAt == nil || confirmed.ID != sent.ID {
		t.Fatalf("check returned %+v, want this row verified with a timestamp", confirmed)
	}
	if _, payload := f.stub.seen("/check"); payload["request_id"] != "req_123" || payload["code"] != "123456" {
		t.Fatalf("the provider was asked %v, want the stored request id and the trimmed code", payload)
	}

	// A second submission — a double click, a replay — gets nothing, and does
	// not reach the provider.
	if _, err := f.svc.Check(context.Background(), sent.ID, "123456"); !errors.Is(err, ErrCodeSpent) {
		t.Fatalf("a second check got %v, want ErrCodeSpent", err)
	}
	if calls, _ := f.stub.seen("/check"); calls != 1 {
		t.Fatalf("the provider was asked %d times, want once", calls)
	}
	// And a verification nobody issued reads the same as a spent one.
	if _, err := f.svc.Check(context.Background(), "00000000-0000-0000-0000-000000000000", "123456"); !errors.Is(err, ErrCodeSpent) {
		t.Fatalf("an invented verification got %v, want ErrCodeSpent", err)
	}
}

// A code the provider refuses — by status code or by a status other than
// approved — is wrong, spends an attempt, and leaves the row PENDING.
func TestAWrongCodeSpendsAnAttemptAndLeavesTheRowPending(t *testing.T) {
	f := newFixture(t)
	sent := f.send(t, "wrong@example.com")

	answers := []reply{
		{status: http.StatusBadRequest, body: `{"error":"invalid_code"}`},
		{status: http.StatusUnprocessableEntity, body: `{"error":"expired"}`},
		{status: http.StatusOK, body: `{"status":"denied"}`},
		{status: http.StatusOK, body: `{"status":"pending"}`},
	}
	for i, answer := range answers {
		f.stub.set("/check", answer)
		if _, err := f.svc.Check(context.Background(), sent.ID, "000000"); !errors.Is(err, ErrWrongCode) {
			t.Fatalf("provider answer %d %s got %v, want ErrWrongCode", answer.status, answer.body, err)
		}
		status, _, attempts := f.row(t, sent.ID)
		if status != "PENDING" || attempts != i+1 {
			t.Fatalf("after %d wrong codes the row is %s with %d attempts", i+1, status, attempts)
		}
	}
}

// Five tries and the verification is spent: even the right code is refused
// after that, without the provider being asked.
func TestAttemptsAreCappedEvenForTheRightCode(t *testing.T) {
	f := newFixture(t)
	sent := f.send(t, "guess@example.com")

	f.stub.set("/check", reply{status: http.StatusBadRequest, body: `{"error":"invalid_code"}`})
	for i := 0; i < MaxCodeAttempts; i++ {
		if _, err := f.svc.Check(context.Background(), sent.ID, fmt.Sprintf("%06d", i)); !errors.Is(err, ErrWrongCode) {
			t.Fatalf("guess %d got %v, want ErrWrongCode", i+1, err)
		}
	}

	f.stub.set("/check", reply{status: http.StatusOK, body: `{"status":"approved"}`})
	if _, err := f.svc.Check(context.Background(), sent.ID, "123456"); !errors.Is(err, ErrCodeSpent) {
		t.Fatalf("the right code after %d misses got %v, want ErrCodeSpent", MaxCodeAttempts, err)
	}
	if calls, _ := f.stub.seen("/check"); calls != MaxCodeAttempts {
		t.Fatalf("the provider was asked %d times, want %d", calls, MaxCodeAttempts)
	}
	if status, _, attempts := f.row(t, sent.ID); status != "PENDING" || attempts != MaxCodeAttempts {
		t.Fatalf("the row is %s with %d attempts", status, attempts)
	}
}

// Many submissions at once must not get more than MaxCodeAttempts to the
// provider between them: a read-then-write would let them all through.
func TestConcurrentChecksCannotExceedTheCap(t *testing.T) {
	f := newFixture(t)
	sent := f.send(t, "race@example.com")
	f.stub.set("/check", reply{status: http.StatusBadRequest, body: `{"error":"invalid_code"}`})

	const arrivals = 20
	var wg sync.WaitGroup
	results := make([]error, arrivals)
	start := make(chan struct{})
	for i := 0; i < arrivals; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			<-start
			_, results[slot] = f.svc.Check(context.Background(), sent.ID, "000000")
		}(i)
	}
	close(start)
	wg.Wait()

	wrong, spent := 0, 0
	for _, err := range results {
		switch {
		case errors.Is(err, ErrWrongCode):
			wrong++
		case errors.Is(err, ErrCodeSpent):
			spent++
		default:
			t.Fatalf("unexpected result from a concurrent check: %v", err)
		}
	}
	if wrong != MaxCodeAttempts || spent != arrivals-MaxCodeAttempts {
		t.Fatalf("%d wrong and %d spent, want %d and %d", wrong, spent, MaxCodeAttempts, arrivals-MaxCodeAttempts)
	}
	if calls, _ := f.stub.seen("/check"); calls != MaxCodeAttempts {
		t.Fatalf("the provider was asked %d times, want %d", calls, MaxCodeAttempts)
	}
	if _, _, attempts := f.row(t, sent.ID); attempts != MaxCodeAttempts {
		t.Fatalf("the row records %d attempts, want %d", attempts, MaxCodeAttempts)
	}
}

// An expired verification refuses even the right code, and the sweep marks it.
func TestAnExpiredRequestIsRefusedAndSweptUp(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	sent := f.send(t, "late@example.com")

	// Age it rather than waiting for it.
	if _, err := f.pool.Exec(ctx,
		`UPDATE workspace.email_verifications SET expires_at = NOW() - INTERVAL '1 minute' WHERE id = $1`,
		sent.ID); err != nil {
		t.Fatalf("age the request: %v", err)
	}

	if _, err := f.svc.Check(ctx, sent.ID, "123456"); !errors.Is(err, ErrCodeSpent) {
		t.Fatalf("an expired code got %v, want ErrCodeSpent", err)
	}
	if calls, _ := f.stub.seen("/check"); calls != 0 {
		t.Fatalf("the provider was asked %d times about an expired verification", calls)
	}

	f.svc.sweep(ctx)
	if status, _, _ := f.row(t, sent.ID); status != string(StatusExpired) {
		t.Fatalf("after the sweep the row is %q, want EXPIRED", status)
	}
}

// History past the retention window is dropped by the same sweep.
func TestTheSweepPurgesHistoryPastRetention(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	old := f.send(t, "old@example.com")
	if _, err := f.pool.Exec(ctx,
		`UPDATE workspace.email_verifications SET created_at = NOW() - $2::interval WHERE id = $1`,
		old.ID, (Retention + time.Hour).String()); err != nil {
		t.Fatalf("age the row: %v", err)
	}

	f.svc.sweep(ctx)
	var count int
	if err := f.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM workspace.email_verifications WHERE id = $1`, old.ID).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 0 {
		t.Fatal("a row past the retention window survived the sweep")
	}
}

// An administrator seeing nothing arrive has to be able to tell "nobody asked"
// from "the service is down".
func TestHealthSaysWhenTheProviderIsDown(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	if err := f.svc.Health(ctx); err != nil {
		t.Fatalf("health with the provider up: %v", err)
	}

	f.stub.server.Close()
	err := f.svc.Health(ctx)
	if err == nil {
		t.Fatal("health passed with the provider down")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "could not send") &&
		!strings.Contains(strings.ToLower(err.Error()), "health check") {
		t.Fatalf("the health message reads %q, which does not say what is wrong", err)
	}
}

// A screen asks whose a verification is before it spends an attempt, so
// another workspace cannot burn somebody's tries; a malformed or unknown id
// answers like a spent code rather than a server error.
func TestWorkspaceOfNamesTheOwnerAndRefusesNonsense(t *testing.T) {
	f := newFixture(t)
	sent := f.send(t, "owner@example.com")

	owner, err := f.svc.WorkspaceOf(context.Background(), sent.ID)
	if err != nil || owner != sent.WorkspaceID {
		t.Fatalf("WorkspaceOf answered %q, %v; want %q", owner, err, sent.WorkspaceID)
	}
	for _, id := range []string{"not-a-uuid", "00000000-0000-0000-0000-000000000000"} {
		if _, err := f.svc.WorkspaceOf(context.Background(), id); !errors.Is(err, ErrCodeSpent) {
			t.Fatalf("WorkspaceOf(%q) answered %v, want ErrCodeSpent", id, err)
		}
	}
	if _, err := f.svc.Check(context.Background(), "not-a-uuid", "123456"); !errors.Is(err, ErrCodeSpent) {
		t.Fatalf("a malformed id answered %v, want ErrCodeSpent", err)
	}
	if _, _, attempts := f.row(t, sent.ID); attempts != 0 {
		t.Fatalf("asking whose it is spent %d attempts", attempts)
	}
}
