package identity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/identity/eid"
	coreeid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
)

// pushRP answers a push by registration number: started for one number, and
// e-ID's own refusal for every other.
type pushRP struct {
	coreeid.Client
	enrolled string
}

func (f pushRP) Initiate(_ context.Context, nationalID, _, _ string) (*coreeid.StartResult, error) {
	if nationalID != f.enrolled {
		return nil, coreeid.ErrInitiateRejected
	}
	return &coreeid.StartResult{SessionID: "real-session", VerificationCode: "0489"}, nil
}

func (f pushRP) Session(ctx context.Context, _ string, _ int) (*coreeid.SessionResult, error) {
	return &coreeid.SessionResult{State: coreeid.StateRunning}, nil
}

func startByID(t *testing.T, h *Handlers, nationalID string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/eid/start-id",
		strings.NewReader(`{"national_id":"`+nationalID+`"}`))
	w := httptest.NewRecorder()
	h.HandleEIDStartByNationalID(w, r)
	return w
}

func answerShape(t *testing.T, w *httptest.ResponseRecorder) (keys []string, cookie bool) {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("not JSON: %s", w.Body.String())
	}
	for k := range body {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys, len(w.Result().Cookies()) > 0
}

// Whether a national ID is enrolled with e-ID is not something an anonymous
// caller can read off /auth/eid/start-id: a refused number answers with the
// same status, the same fields and the same flow cookie as an enrolled one.
func TestStartByNationalIDDoesNotSayWhetherTheNumberIsEnrolled(t *testing.T) {
	h := &Handlers{eidSvc: eid.NewEIDServiceWith(pushRP{enrolled: "АА90010111"}, coreeid.VerifyEnforce), flows: newFakeFlows()}

	enrolled := startByID(t, h, "АА90010111")
	unknown := startByID(t, h, "ББ12345678")
	if enrolled.Code != http.StatusOK || unknown.Code != enrolled.Code {
		t.Fatalf("enrolled answered %d, unknown answered %d: %s", enrolled.Code, unknown.Code, unknown.Body.String())
	}
	enrolledKeys, enrolledCookie := answerShape(t, enrolled)
	unknownKeys, unknownCookie := answerShape(t, unknown)
	if !slices.Equal(enrolledKeys, unknownKeys) || enrolledCookie != unknownCookie {
		t.Fatalf("the answers differ in shape: %v/%v vs %v/%v", enrolledKeys, enrolledCookie, unknownKeys, unknownCookie)
	}
	if strings.Contains(unknown.Body.String(), "NOT_REGISTERED") {
		t.Fatalf("the refusal is still named: %s", unknown.Body.String())
	}

	// And its poll waits like a push nobody has answered yet.
	var started struct {
		SessionID string `json:"session_id"`
		FlowToken string `json:"flow_token"`
	}
	_ = json.Unmarshal(unknown.Body.Bytes(), &started)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	w := httptest.NewRecorder()
	h.HandleEIDPoll(w, pollRequest(`{"session_id":"`+started.SessionID+`","flow_token":"`+started.FlowToken+`"}`, nil).WithContext(ctx))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), coreeid.StateRunning) {
		t.Fatalf("the decoy's poll answered %d: %s", w.Code, w.Body.String())
	}
}

// downRP is e-ID during an incident: every push fails for a reason that is not
// a refusal of the number.
type downRP struct{ coreeid.Client }

func (downRP) Initiate(context.Context, string, string, string) (*coreeid.StartResult, error) {
	return nil, errors.New("eid: initiate: status 503")
}

// The decoy exists to hide a refusal, not an outage. When e-ID itself is down a
// citizen gets told so rather than handed a session that spins for the length
// of the incident — and since every number fails the same way, the answer says
// nothing about enrolment.
func TestStartByNationalIDReportsAnOutageInsteadOfADecoy(t *testing.T) {
	h := &Handlers{eidSvc: eid.NewEIDServiceWith(downRP{}, coreeid.VerifyEnforce), flows: newFakeFlows()}

	w := startByID(t, h, "АА90010111")
	if w.Code != http.StatusBadGateway {
		t.Fatalf("an e-ID outage answered %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "503") {
		t.Fatalf("the upstream error leaked: %s", w.Body.String())
	}
	if len(w.Result().Cookies()) != 0 {
		t.Fatal("an outage answer bound a flow cookie as if a push had started")
	}
}
