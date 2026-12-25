package identity

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/identity/eid"
	eidflow "github.com/govstack-mn/nexus-govstack/backend/internal/platform/eid/flow"
	coreeid "github.com/govstack-mn/nexus-govstack/backend/internal/platform/eid/rp"
)

// completeRP answers every poll as an approved session for one citizen,
// verified or not as the test says. Only Session is called.
type completeRP struct {
	coreeid.Client
	verified bool
}

func (f completeRP) Session(context.Context, string, int) (*coreeid.SessionResult, error) {
	return &coreeid.SessionResult{State: coreeid.StateComplete, Identity: &coreeid.Identity{
		CivilID: "100000000017", NationalID: "АА90010111", FirstName: "Бат", Verified: f.verified,
	}}, nil
}

// fakeFlows remembers which token opened which session, and spends each once.
type fakeFlows struct {
	tokens map[string]string
	spent  map[string]bool
}

func newFakeFlows() *fakeFlows {
	return &fakeFlows{tokens: map[string]string{}, spent: map[string]bool{}}
}

func (f *fakeFlows) Open(_ context.Context, sessionID string) (string, error) {
	token := "token-for-" + sessionID
	f.tokens[sessionID] = token
	return token, nil
}

func (f *fakeFlows) Consume(_ context.Context, sessionID, token string) (eidflow.Outcome, error) {
	if token == "" || f.tokens[sessionID] != token {
		return eidflow.Unbound, nil
	}
	if f.spent[sessionID] {
		return eidflow.Spent, nil
	}
	f.spent[sessionID] = true
	return eidflow.Consumed, nil
}

func (f *fakeFlows) Check(_ context.Context, sessionID, token string) (eidflow.Outcome, error) {
	if token == "" || f.tokens[sessionID] != token {
		return eidflow.Unbound, nil
	}
	if f.spent[sessionID] {
		return eidflow.Spent, nil
	}
	return eidflow.Held, nil
}

func (f *fakeFlows) Reopen(_ context.Context, sessionID, token string) error {
	if f.tokens[sessionID] == token {
		f.spent[sessionID] = false
	}
	return nil
}

func pollRequest(body string, cookie *http.Cookie) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/eid/poll", strings.NewReader(body))
	if cookie != nil {
		r.AddCookie(cookie)
	}
	return r
}

// An approval whose signature did not verify signs nobody in on an enforcing
// deployment — the check that read a constant true until now.
func TestTheSignInPollRefusesAnUnverifiedIdentity(t *testing.T) {
	t.Setenv("GEREGE_API_URL", "")
	flows := newFakeFlows()
	h := &Handlers{eidSvc: eid.NewEIDServiceWith(completeRP{verified: false}, coreeid.VerifyEnforce), flows: flows}
	token, _ := flows.Open(context.Background(), "s1")

	w := httptest.NewRecorder()
	h.HandleEIDPoll(w, pollRequest(`{"session_id":"s1","flow_token":"`+token+`"}`, nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("an unverified approval answered %d: %s", w.Code, w.Body.String())
	}
	if flows.spent["s1"] {
		t.Fatal("a refused approval spent the flow")
	}
}

func TestLinkingRefusesAnUnverifiedIdentity(t *testing.T) {
	t.Setenv("GEREGE_API_URL", "")
	flows := newFakeFlows()
	h := &Handlers{eidSvc: eid.NewEIDServiceWith(completeRP{verified: false}, coreeid.VerifyEnforce), flows: flows, signIns: freshSignIn{}}
	// Under the link's key: a link finishes only what the link start began.
	token, _ := flows.Open(context.Background(), linkFlowKey("s1"))
	r := httptest.NewRequest(http.MethodPost, "/api/v1/me/identities/eid", strings.NewReader(`{"session_id":"s1","flow_token":"`+token+`"}`))
	r = r.WithContext(auth.WithUserContext(r.Context(), auth.UserClaims{UserID: "user-1"}))
	w := httptest.NewRecorder()
	h.HandleLinkEID(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("linking an unverified approval answered %d: %s", w.Code, w.Body.String())
	}
}

// The session id is in the QR code. Knowing it — with no cookie and no echoed
// token, as curl would ask — finishes nothing; and neither does the right
// token a second time.
func TestAVerifiedApprovalIsFinishedOnlyByItsClientAndOnlyOnce(t *testing.T) {
	t.Setenv("GEREGE_API_URL", "")
	flows := newFakeFlows()
	h := &Handlers{eidSvc: eid.NewEIDServiceWith(completeRP{verified: true}, coreeid.VerifyEnforce), flows: flows}
	token, _ := flows.Open(context.Background(), "s1")

	for name, req := range map[string]*http.Request{
		"no token at all (curl)": pollRequest(`{"session_id":"s1"}`, nil),
		"somebody else's cookie": pollRequest(`{"session_id":"s1"}`, &http.Cookie{Name: eidflow.CookieName, Value: "token-for-s2"}),
		"a guessed echo":         pollRequest(`{"session_id":"s1","flow_token":"guess"}`, nil),
	} {
		w := httptest.NewRecorder()
		h.HandleEIDPoll(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s: answered %d, want 403: %s", name, w.Code, w.Body.String())
		}
	}
	if flows.spent["s1"] {
		t.Fatal("a refused finish spent the flow")
	}

	// The browser's cookie is accepted; the consume happens before a session
	// is issued, so a second poll with the same cookie is refused even though
	// this test has no sign-in behind it to reach.
	cookie := &http.Cookie{Name: eidflow.CookieName, Value: token}
	if outcome, _ := flows.Consume(context.Background(), "s1", eidflow.Token(pollRequest(`{}`, cookie), "")); outcome != eidflow.Consumed {
		t.Fatalf("the starting browser's cookie did not finish its session: %s", outcome)
	}
	w := httptest.NewRecorder()
	h.HandleEIDPoll(w, pollRequest(`{"session_id":"s1"}`, cookie))
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "already been used") {
		t.Fatalf("a replayed finish answered %d: %s", w.Code, w.Body.String())
	}
}

// challengeRP answers every poll as a verified approval whose device signed
// the given userChallenge.
type challengeRP struct {
	coreeid.Client
	userChallenge string
}

func (f challengeRP) Session(context.Context, string, int) (*coreeid.SessionResult, error) {
	return &coreeid.SessionResult{State: coreeid.StateComplete, Identity: &coreeid.Identity{
		CivilID: "100000000017", NationalID: "АА90010111", FirstName: "Бат", Verified: true,
		UserChallenge: f.userChallenge,
	}}, nil
}

// After a same-device approval the e-ID app returns with userChallengeVerifier,
// whose hash is the userChallenge the device signed. A verifier that does not
// hash to it is refused before the flow is spent; the right one, or none at
// all (the tab that started the session polls without it), goes on to the
// finish — here already spent, so reaching it reads "already been used".
func TestASameDeviceReturnMustCarryTheApprovalsVerifier(t *testing.T) {
	t.Setenv("GEREGE_API_URL", "")
	const verifier = "dGhlLXZlcmlmaWVyLXRoZS1waG9uZS1nZW5lcmF0ZWQt"
	sum := sha256.Sum256([]byte(verifier))
	flows := newFakeFlows()
	h := &Handlers{eidSvc: eid.NewEIDServiceWith(challengeRP{userChallenge: base64.RawURLEncoding.EncodeToString(sum[:])}, coreeid.VerifyEnforce), flows: flows}
	token, _ := flows.Open(context.Background(), "s1")
	poll := func(extra string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.HandleEIDPoll(w, pollRequest(`{"session_id":"s1","flow_token":"`+token+`"`+extra+`}`, nil))
		return w
	}

	if w := poll(`,"user_challenge_verifier":"not a verifier!"`); w.Code != http.StatusBadRequest {
		t.Fatalf("a malformed verifier answered %d: %s", w.Code, w.Body.String())
	}
	w := poll(`,"user_challenge_verifier":"c29tZWJvZHktZWxzZXMtdmVyaWZpZXItZm9yLWFub3RoZXI"`)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "does not match") {
		t.Fatalf("a verifier for another approval answered %d: %s", w.Code, w.Body.String())
	}
	if flows.spent["s1"] {
		t.Fatal("a refused verifier spent the flow")
	}

	if outcome, _ := flows.Consume(context.Background(), "s1", token); outcome != eidflow.Consumed {
		t.Fatalf("could not spend the flow for the rest of the test: %s", outcome)
	}
	for name, extra := range map[string]string{
		"the approval's own verifier": `,"user_challenge_verifier":"` + verifier + `"`,
		"no verifier":                 ``,
	} {
		if w := poll(extra); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "already been used") {
			t.Fatalf("%s did not reach the finish: %d %s", name, w.Code, w.Body.String())
		}
	}
}

// countingRP answers every poll RUNNING and counts how often it was asked.
type countingRP struct {
	coreeid.Client
	asked *int
}

func (f countingRP) Session(context.Context, string, int) (*coreeid.SessionResult, error) {
	*f.asked++
	return &coreeid.SessionResult{State: "RUNNING"}, nil
}

// Before COMPLETE the poll used to ask the CA for anybody holding the session
// id, which is in the QR code, and hand its answer back. Every finish now
// shows its token first: without it the CA is never asked.
func TestAPollWithoutTheFlowNeverReachesTheCA(t *testing.T) {
	t.Setenv("GEREGE_API_URL", "")
	asked := 0
	flows := newFakeFlows()
	h := &Handlers{eidSvc: eid.NewEIDServiceWith(countingRP{asked: &asked}, coreeid.VerifyEnforce), flows: flows, signIns: freshSignIn{}}
	token, _ := flows.Open(context.Background(), "s1")
	for name, poll := range map[string]func(*http.Request){
		"/auth/eid/poll": func(r *http.Request) { h.HandleEIDPoll(httptest.NewRecorder(), r) },
		"/me/identities/eid": func(r *http.Request) {
			h.HandleLinkEID(httptest.NewRecorder(),
				r.WithContext(auth.WithUserContext(r.Context(), auth.UserClaims{UserID: "user-1"})))
		},
	} {
		for _, body := range []string{`{"session_id":"s1"}`, `{"session_id":"s1","flow_token":"guess"}`} {
			poll(pollRequest(body, nil))
		}
		if asked != 0 {
			t.Fatalf("%s asked the CA %d times for a caller without the flow", name, asked)
		}
	}

	w := httptest.NewRecorder()
	h.HandleEIDPoll(w, pollRequest(`{"session_id":"s1","flow_token":"`+token+`"}`, nil))
	if w.Code != http.StatusOK || asked != 1 {
		t.Fatalf("the starting client's poll answered %d after %d CA calls: %s", w.Code, asked, w.Body.String())
	}
	if flows.spent["s1"] {
		t.Fatal("a RUNNING poll spent the flow")
	}
}

// Starting hands both kinds of client their copy: the cookie for a browser and
// flow_token for a native shell, which keeps no cookies.
func TestStartingBindsTheFlowForEveryKindOfClient(t *testing.T) {
	flows := newFakeFlows()
	h := &Handlers{flows: flows}
	w := httptest.NewRecorder()
	h.bindEIDFlow(w, httptest.NewRequest(http.MethodPost, "/api/v1/auth/eid/start", nil),
		&eid.StartResult{SessionID: "s9", VerificationCode: "1234"})
	if w.Code != http.StatusOK {
		t.Fatalf("start answered %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), `"flow_token":"token-for-s9"`) || !strings.Contains(w.Body.String(), `"session_id":"s9"`) {
		t.Fatalf("the start response lacks the session or its flow token: %s", w.Body.String())
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Value != "token-for-s9" || !cookies[0].HttpOnly || cookies[0].Path != eidFlowPath {
		t.Fatalf("unexpected flow cookie: %+v", cookies)
	}
}

func TestPushesAreBudgetedPerRegistrationNumber(t *testing.T) {
	h := &Handlers{pushLocal: newPushLimiter()}
	ctx := context.Background()
	for i := 0; i < pushBurst; i++ {
		if !h.allowPush(ctx, "аа90010111", "198.51.100.7") {
			t.Fatalf("push %d of %d was refused", i+1, pushBurst)
		}
	}
	if h.allowPush(ctx, " АА90010111 ", "198.51.100.7") {
		t.Fatal("the same number, spelled differently, got another push past its budget")
	}
	if !h.allowPush(ctx, "УБ88010101", "198.51.100.7") {
		t.Fatal("another citizen's number shared the budget")
	}
	if key := pushKey("АА90010111"); strings.Contains(key, "90010111") {
		t.Fatalf("the limiter key carries the number in the clear: %s", key)
	}
}

// Audit №28: one address spending a number's budget must not lock the citizen
// out, and many addresses together must still hit a ceiling.
func TestOneAddressCannotLockACitizenOutOfPush(t *testing.T) {
	h := &Handlers{pushLocal: newPushLimiter()}
	ctx := context.Background()
	const id = "АА90010111"
	for i := 0; i < pushBurst; i++ {
		h.allowPush(ctx, id, "203.0.113.66")
	}
	// The attacker keeps trying; refused attempts must not eat the ceiling.
	for i := 0; i < 20; i++ {
		if h.allowPush(ctx, id, "203.0.113.66") {
			t.Fatal("the attacker's address got past its own budget")
		}
	}
	if !h.allowPush(ctx, id, "192.0.2.10") {
		t.Fatal("the citizen was locked out by somebody else's attempts")
	}

	// Spread over many addresses, the number still stops at the ceiling.
	allowed := pushBurst + 1
	for i := 0; i < 20; i++ {
		ip := "198.51.100." + strconv.Itoa(i)
		for j := 0; j < pushBurst; j++ {
			if h.allowPush(ctx, id, ip) {
				allowed++
			}
		}
	}
	if allowed != pushCeiling {
		t.Fatalf("the number received %d pushes in a window, want the ceiling %d", allowed, pushCeiling)
	}
}

// A failure of ours after the spend gives the approval back: the browser's next
// poll finishes it, and the cookie that proves the browser is still there.
func TestAFailedFinishGivesTheFlowBack(t *testing.T) {
	flows := newFakeFlows()
	h := &Handlers{flows: flows}
	token, _ := flows.Open(context.Background(), "s1")
	cookie := &http.Cookie{Name: eidflow.CookieName, Value: token}

	w := httptest.NewRecorder()
	flow, ok := h.finishEIDFlow(w, pollRequest(`{}`, cookie), "s1", "")
	if !ok || !flows.spent["s1"] {
		t.Fatalf("the first finish did not spend the flow: ok=%v body=%s", ok, w.Body.String())
	}
	flow.giveBack()
	if flows.spent["s1"] {
		t.Fatal("giving the flow back left it spent")
	}
	if len(w.Result().Cookies()) != 0 {
		t.Fatal("a failed finish cleared the browser's flow cookie")
	}

	w = httptest.NewRecorder()
	flow, ok = h.finishEIDFlow(w, pollRequest(`{}`, cookie), "s1", "")
	if !ok {
		t.Fatalf("the retry after a give-back was refused: %d %s", w.Code, w.Body.String())
	}
	flow.finished()
	if cookies := w.Result().Cookies(); len(cookies) != 1 || cookies[0].MaxAge >= 0 {
		t.Fatalf("a finished flow did not clear its cookie: %+v", cookies)
	}
}

// qrRP draws a v3 QR for one session and has none for the rest.
type qrRP struct{ coreeid.Client }

func (qrRP) QRLink(_ context.Context, sessionID string) (string, error) {
	if sessionID != "s1" {
		return "", coreeid.ErrNoDeviceLink
	}
	return "https://ca.eidmongolia.mn/dl?deviceLinkType=QR&elapsedSeconds=3", nil
}

// The v3 QR code is redrawn only for the client that started the session:
// the session id is in the code on screen, the flow token is not.
func TestTheQRCodeIsRedrawnOnlyForItsClient(t *testing.T) {
	flows := newFakeFlows()
	h := &Handlers{eidSvc: eid.NewEIDServiceWith(qrRP{}, coreeid.VerifyEnforce), flows: flows}
	token, _ := flows.Open(context.Background(), "s1")
	linkToken, _ := flows.Open(context.Background(), linkFlowKey("s1"))
	other, _ := flows.Open(context.Background(), "s2")
	ask := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.HandleEIDQR(w, httptest.NewRequest(http.MethodPost, "/api/v1/auth/eid/qr", strings.NewReader(body)))
		return w
	}
	if w := ask(`{"session_id":"s1"}`); w.Code != http.StatusForbidden {
		t.Fatalf("no token: %d", w.Code)
	}
	if w := ask(`{"session_id":"s1","flow_token":"` + linkToken + `"}`); w.Code != http.StatusForbidden {
		t.Fatalf("a link's token drew the sign-in's QR: %d", w.Code)
	}
	w := ask(`{"session_id":"s1","flow_token":"` + token + `"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "elapsedSeconds=3") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("holder: %d %s", w.Code, w.Body.String())
	}
	if w := ask(`{"session_id":"s1","flow_token":"` + linkToken + `","link":true}`); w.Code != http.StatusOK {
		t.Fatalf("link holder: %d %s", w.Code, w.Body.String())
	}
	if w := ask(`{"session_id":"s2","flow_token":"` + other + `"}`); w.Code != http.StatusNotFound {
		t.Fatalf("a session without a v3 link: %d", w.Code)
	}
	if flows.spent["s1"] {
		t.Fatal("drawing the QR spent the flow")
	}
}

// refinishingFlows is fakeFlows that also remembers whom a finish signed in (eidflow.Refinisher).
type refinishingFlows struct {
	*fakeFlows
	finished map[string]eidflow.Finished
}

func (f *refinishingFlows) Record(_ context.Context, sessionID, token string, who eidflow.Finished) error {
	if f.tokens[sessionID] == token && f.spent[sessionID] {
		f.finished[sessionID] = who
	}
	return nil
}

func (f *refinishingFlows) Refinish(_ context.Context, sessionID, token string) (*eidflow.Finished, error) {
	who, ok := f.finished[sessionID]
	if !ok || token == "" || f.tokens[sessionID] != token || !f.spent[sessionID] {
		return nil, nil
	}
	return &who, nil
}

// A second finish signs in again only the browser whose token spent the flow, after its finish was recorded, and a
// return that carries a verifier only with this approval's — everything else is the ordinary poll and its 403.
func TestASpentSignInIsFinishedAgainOnlyByItsOwnBrowser(t *testing.T) {
	t.Setenv("GEREGE_API_URL", "")
	flows := &refinishingFlows{fakeFlows: newFakeFlows(), finished: map[string]eidflow.Finished{}}
	h := &Handlers{eidSvc: eid.NewEIDServiceWith(completeRP{verified: true}, coreeid.VerifyEnforce), flows: flows}
	token, _ := flows.Open(context.Background(), "s1")
	if outcome, _ := flows.Consume(context.Background(), "s1", token); outcome != eidflow.Consumed {
		t.Fatal("setup: the first finish")
	}
	own := &http.Cookie{Name: eidflow.CookieName, Value: token}

	refused := func(name string, r *http.Request, verifier string) {
		t.Helper()
		if h.refinishEIDSignIn(httptest.NewRecorder(), r, "s1", "", verifier) {
			t.Fatalf("%s: signed in again", name)
		}
	}
	refused("not yet recorded", pollRequest(`{}`, own), "")
	_ = flows.Record(context.Background(), "s1", token, eidflow.Finished{UserID: "u1", WorkspaceID: "t1", Challenge: "the-challenge"})
	refused("no token (curl)", pollRequest(`{}`, nil), "")
	refused("somebody else's cookie", pollRequest(`{}`, &http.Cookie{Name: eidflow.CookieName, Value: "token-for-s2"}), "")
	refused("another approval's verifier", pollRequest(`{}`, own), "dGhlLXZlcmlmaWVyLXRoZS1waG9uZS1nZW5lcmF0ZWQt")
}
