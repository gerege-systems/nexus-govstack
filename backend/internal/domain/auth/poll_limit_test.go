package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/security"
)

const officeAddr = "203.0.113.7:44001"

func exhaust(t *testing.T, limiter *security.IPRateLimiter, n int) int {
	t.Helper()
	handler := security.SharedRateLimitMiddleware(limiter, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	allowed := 0
	for i := 0; i < n; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/eid/poll", nil)
		req.RemoteAddr = officeAddr
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code == http.StatusOK {
			allowed++
		}
	}
	return allowed
}

// Polling used to share the sign-in budget, so a handful of citizens waiting on
// their phones behind one office address spent it and the next person could not
// sign in at all. The two counters have to be separate, and separate by more
// than name — copying the sign-in numbers into a second limiter would leave the
// office throttling itself out just the same.
func TestPollAndLoginBudgetsAreIndependent(t *testing.T) {
	loginLimiter, pollLimiter := NewLoginLimiter(), NewPollLimiter()

	if spent := exhaust(t, pollLimiter, PollBurst); spent == 0 {
		t.Fatal("the poll limiter refused everything")
	}
	if allowed := exhaust(t, loginLimiter, 1); allowed != 1 {
		t.Errorf("polling consumed the sign-in budget: a citizen at %s cannot sign in", officeAddr)
	}
	if PollRatePerMinute <= LoginRatePerMinute || PollBurst <= LoginBurst {
		t.Errorf("the poll budget (%d/min, burst %d) is no more generous than sign-in (%d/min, burst %d), so separating them changed nothing",
			PollRatePerMinute, PollBurst, LoginRatePerMinute, LoginBurst)
	}
}

// A citizen polls about once every 25s while they reach for their phone. The
// budget is stated per minute, so it has to cover a plausible number of them
// waiting behind one shared address at once.
func TestPollBudgetCoversAnOfficeWaitingAtOnce(t *testing.T) {
	const pollsPerCitizenPerMinute = 60.0 / 25.0

	limiter := NewPollLimiter()
	burst := exhaust(t, limiter, 100)
	if concurrent := float64(burst) / pollsPerCitizenPerMinute; concurrent < 5 {
		t.Errorf("the burst covers only %.1f citizens starting together, too few for a shared address", concurrent)
	}

	if perMinute := float64(PollRatePerMinute); perMinute/pollsPerCitizenPerMinute < 20 {
		t.Errorf("%.0f polls per minute sustains only %.1f waiting citizens per address", perMinute, perMinute/pollsPerCitizenPerMinute)
	}
}

// Sign-in itself stays tight: it is the endpoint worth guessing against, and
// starting a session pushes a notification to a real person's phone.
func TestLoginBudgetStaysTight(t *testing.T) {
	if LoginRatePerMinute > 10 {
		t.Errorf("login rate %d/min is no longer a meaningful brake on guessing", LoginRatePerMinute)
	}
	if allowed := exhaust(t, NewLoginLimiter(), 50); allowed > 10 {
		t.Errorf("a burst of %d sign-in attempts got through from one address", allowed)
	}
}

// A QR sign-in start pushes nothing and guesses nothing, and on the sign-in
// budget a carrier NAT ran out of it at launch. It has to be its own bucket —
// sign-ins spent at one address must not close the QR code there — and a
// bigger one. Which route draws on which bucket is route_chains.txt's to say.
func TestEIDStartBudgetIsItsOwnAndCoversASharedAddress(t *testing.T) {
	loginLimiter, startLimiter := NewLoginLimiter(), NewEIDStartLimiter()

	if spent := exhaust(t, loginLimiter, 100); spent > LoginBurst {
		t.Fatalf("login let %d through, more than its burst", spent)
	}
	if allowed := exhaust(t, startLimiter, EIDStartBurst); allowed != EIDStartBurst {
		t.Errorf("with the sign-in budget spent, only %d of %d QR starts got through", allowed, EIDStartBurst)
	}
	if EIDStartRatePerMinute < 4*LoginRatePerMinute || EIDStartBurst < 2*LoginBurst {
		t.Errorf("the QR start budget (%d/min, burst %d) is barely above sign-in (%d/min, burst %d)",
			EIDStartRatePerMinute, EIDStartBurst, LoginRatePerMinute, LoginBurst)
	}
}

// A relying party's sign-out and Apple's return are posted by ordinary
// people's browsers, and a mobile operator puts thousands of those behind one
// address: they do not draw on the sign-in budget, and theirs covers them.
func TestTheFormPostBudgetCoversASharedAddress(t *testing.T) {
	if spent := exhaust(t, NewLoginLimiter(), 100); spent > LoginBurst {
		t.Fatalf("login let %d through, more than its burst", spent)
	}
	if allowed := exhaust(t, NewFormPostLimiter(), FormPostBurst); allowed != FormPostBurst || allowed < 50 {
		t.Errorf("only %d people behind one address got through together", allowed)
	}
	if FormPostRatePerMinute < 240 {
		t.Errorf("%d posts a minute is too few for a carrier NAT", FormPostRatePerMinute)
	}
}
