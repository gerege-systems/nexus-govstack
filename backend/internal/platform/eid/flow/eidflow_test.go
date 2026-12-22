package flow

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

func TestTokenPrefersTheEchoAndFallsBackToTheCookie(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/eid/poll", nil)
	if got := Token(r, ""); got != "" {
		t.Fatalf("a request with neither carries no token, got %q", got)
	}
	r.AddCookie(&http.Cookie{Name: CookieName, Value: "from-cookie"})
	if got := Token(r, ""); got != "from-cookie" {
		t.Fatalf("a browser's token is its cookie, got %q", got)
	}
	if got := Token(r, " echoed "); got != "echoed" {
		t.Fatalf("a native client's echo wins, got %q", got)
	}
}

func TestTheCookieIsHttpOnlyAndScoped(t *testing.T) {
	t.Parallel()
	w := httptest.NewRecorder()
	SetCookie(w, "/api/v1", "tok")
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != CookieName || cookies[0].Value != "tok" ||
		!cookies[0].HttpOnly || cookies[0].Path != "/api/v1" || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected flow cookie: %+v", cookies)
	}
}

func TestAStoreWithoutADatabaseBindsNothing(t *testing.T) {
	t.Parallel()
	store := NewStore(nil)
	if _, err := store.Open(context.Background(), "s"); err == nil {
		t.Fatal("a store with no database opened a flow")
	}
	if outcome, _ := store.Consume(context.Background(), "s", "t"); outcome == Consumed {
		t.Fatal("a store with no database consumed a flow")
	}
}

// Against a migrated database, as each role that finishes a flow: the owner,
// the API's own login role (a citizen signing in), and the workspace role (linking an
// e-ID from a profile). Each
// opens, checks without spending, finishes once, and is refused a second time
// and with the wrong token.
func TestAFlowIsFinishedOnceAndOnlyWithItsToken(t *testing.T) {
	ctx := context.Background()
	pool := testutil.DB(t)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM registry.eid_flows WHERE session_id LIKE 'eidflow-test-%'`)
	})

	for _, role := range []string{"", "gerege_nexus_api", "gerege_nexus_workspace"} {
		t.Run("role="+role, func(t *testing.T) {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if role != "" {
				if _, err := tx.Exec(ctx, `SET LOCAL ROLE `+role); err != nil {
					t.Fatalf("become %s: %v", role, err)
				}
			}
			store := NewStore(tx)
			id := fmt.Sprintf("eidflow-test-%d", time.Now().UnixNano())

			token, err := store.Open(ctx, id)
			if err != nil || token == "" {
				t.Fatalf("open: %q %v", token, err)
			}
			if _, err := store.Open(ctx, id); err == nil {
				t.Fatal("a second client bound itself to a session already bound")
			}
			checker := store
			for range 2 {
				if got, err := checker.Check(ctx, id, token); err != nil || got != Held {
					t.Fatalf("a check before the finish: %q %v", got, err)
				}
			}
			if got, err := checker.Check(ctx, id, "not-the-token"); err != nil || got != Unbound {
				t.Fatalf("a check with the wrong token: %q %v", got, err)
			}
			if got, err := store.Consume(ctx, id, "not-the-token"); err != nil || got != Unbound {
				t.Fatalf("the wrong token: %q %v", got, err)
			}
			if got, err := store.Consume(ctx, id, ""); err != nil || got != Unbound {
				t.Fatalf("no token: %q %v", got, err)
			}
			if got, err := store.Consume(ctx, id, token); err != nil || got != Consumed {
				t.Fatalf("the first finish: %q %v", got, err)
			}
			if got, err := store.Consume(ctx, id, token); err != nil || got != Spent {
				t.Fatalf("a replayed finish: %q %v", got, err)
			}
			if got, err := checker.Check(ctx, id, token); err != nil || got != Spent {
				t.Fatalf("a check after the finish: %q %v", got, err)
			}
			// The API's login role reads every table on the platform path
			// (00115); only the plane roles are kept to the functions.
			if role != "" && role != "gerege_nexus_api" {
				if _, err := tx.Exec(ctx, `SAVEPOINT direct`); err != nil {
					t.Fatal(err)
				}
				if _, err := tx.Exec(ctx, `SELECT count(*) FROM registry.eid_flows`); err == nil {
					t.Errorf("%s reads registry.eid_flows directly; only the functions should reach it", role)
				}
				_, _ = tx.Exec(ctx, `ROLLBACK TO SAVEPOINT direct`)
			}
		})
	}

	// An expired flow cannot be finished, and the sweep removes it.
	id := fmt.Sprintf("eidflow-test-old-%d", time.Now().UnixNano())
	if _, err := pool.Exec(ctx,
		`SELECT registry.eid_flow_open($1::varchar(64), $2::varchar(64), NOW() - interval '1 second')`,
		id, secrethash.Hex("old")); err != nil {
		t.Fatal(err)
	}
	if got, err := NewStore(pool).Check(ctx, id, "old"); err != nil || got != Unbound {
		t.Fatalf("an expired flow checked as: %q %v", got, err)
	}
	if got, err := NewStore(pool).Consume(ctx, id, "old"); err != nil || got != Unbound {
		t.Fatalf("an expired flow: %q %v", got, err)
	}
	Sweep(ctx, pool)
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM registry.eid_flows WHERE session_id = $1`, id).Scan(&left); err != nil || left != 0 {
		t.Fatalf("the sweep left an expired flow: %d %v", left, err)
	}
}

// A flow's expiry is TTL added to the database's clock, because the functions
// that finish it compare expires_at with the database's clock. created_at
// defaults to NOW() in the same statement, so an expiry from the same clock is
// that instant plus TTL to the microsecond; one computed in this process never
// is.
func TestAFlowExpiresOnTheDatabasesClock(t *testing.T) {
	ctx := context.Background()
	pool := testutil.DB(t)
	id := fmt.Sprintf("eidflow-test-clock-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.eid_flows WHERE session_id = $1`, id)
	})

	if _, err := NewStore(pool).Open(ctx, id); err != nil {
		t.Fatal(err)
	}
	var exact bool
	if err := pool.QueryRow(ctx,
		`SELECT expires_at = created_at + $2::interval FROM registry.eid_flows WHERE session_id = $1`,
		id, TTL.String()).Scan(&exact); err != nil {
		t.Fatal(err)
	}
	if !exact {
		t.Error("the expiry is not the row's own created_at plus TTL: it came from another clock")
	}
}

// The first finish's answer can be lost (a poll called off as its tab hid, a browser iOS suspended): for
// RefinishWindow the same token reads back whom it signed in, so that browser is signed in after all. Nobody else's
// token does, nor one that never finished, as every role that finishes a sign-in.
func TestAFinishedFlowIsReadBackOnlyByItsOwnToken(t *testing.T) {
	ctx := context.Background()
	pool := testutil.DB(t)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM registry.eid_flows WHERE session_id LIKE 'eidflow-refinish-%'`)
	})
	for _, role := range []string{"", "gerege_nexus_api", "gerege_nexus_workspace"} {
		t.Run("role="+role, func(t *testing.T) {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if role != "" {
				if _, err := tx.Exec(ctx, `SET LOCAL ROLE `+role); err != nil {
					t.Fatalf("become %s: %v", role, err)
				}
			}
			store := NewStore(tx)
			ref := store.(Refinisher)
			id := fmt.Sprintf("eidflow-refinish-%d", time.Now().UnixNano())
			token, err := store.Open(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if who, err := ref.Refinish(ctx, id, token); err != nil || who != nil {
				t.Fatalf("an unfinished flow read back %+v %v", who, err)
			}
			if got, _ := store.Consume(ctx, id, token); got != Consumed {
				t.Fatalf("the first finish: %q", got)
			}
			if who, err := ref.Refinish(ctx, id, token); err != nil || who != nil {
				t.Fatalf("a finish not yet recorded read back %+v %v", who, err)
			}
			who := Finished{UserID: "6f1c3c1e-8a4b-4c8e-9a51-1d2a3b4c5d6e", WorkspaceID: "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d", Challenge: "ch"}
			if err := ref.Record(ctx, id, token, who); err != nil {
				t.Fatal(err)
			}
			if got, err := ref.Refinish(ctx, id, token); err != nil || got == nil || *got != who {
				t.Fatalf("its own token read back %+v %v, want %+v", got, err, who)
			}
			if got, err := ref.Refinish(ctx, id, "not-the-token"); err != nil || got != nil {
				t.Fatalf("another token read back %+v %v", got, err)
			}
			// Past the window: an old finish signs nobody in again.
			if role == "" {
				if _, err := tx.Exec(ctx, `UPDATE registry.eid_flows SET consumed_at = clock_timestamp() - interval '3 minutes' WHERE session_id = $1`, id); err != nil {
					t.Fatal(err)
				}
				if got, err := ref.Refinish(ctx, id, token); err != nil || got != nil {
					t.Fatalf("a finish past the window read back %+v %v", got, err)
				}
			}
		})
	}
}
