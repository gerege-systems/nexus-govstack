package identity

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/identity/eid"
	kerneleid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid"
)

func auditedFor(t *testing.T, f *linkFixture, action string) bool {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM workspace.audit_events WHERE user_id = $1 AND action = $2`, f.userID, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// Adding or removing a way into an account is the account's history: a
// Google link, an e-ID link from the profile and an unlink each leave an audit
// row, as a password change already did.
func TestLinkingAndUnlinkingAreAudited(t *testing.T) {
	t.Setenv("ENVIRONMENT", "test") // a mock runs only in a named non-production environment
	t.Setenv("EID_MOCK_MODE", "true")
	// The mock approves on its own here, as these flows were written for.
	t.Setenv("EID_MOCK_APPROVE_AFTER", "1.5s")
	f := newLinkFixture(t)
	audit.UseDatabase(f.pool)
	t.Cleanup(func() { audit.UseDatabase(nil) })

	authorizeURL, jar := f.press(t, f.session)
	if landing := f.returnFromGoogle(t, authorizeURL, jar, f.session); strings.Contains(landing, "link_error") {
		t.Fatalf("link failed: %s", landing)
	}
	if !auditedFor(t, f, "identity.google_linked") {
		t.Error("a Google link left no audit row")
	}

	body := strings.NewReader(`{"kind":"sso","issuer":"` + f.google.server.URL + `","subject":"` + f.google.subject + `"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/me/identities/unlink", body)
	req = req.WithContext(auth.WithUserContext(req.Context(), auth.UserClaims{UserID: f.userID}))
	rec := httptest.NewRecorder()
	f.server.HandleUnlinkIdentity(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unlink returned %d", rec.Code)
	}
	if !auditedFor(t, f, "identity.unlinked") {
		t.Error("an unlink left no audit row")
	}

	f.server.eidSvc = eid.NewEIDService()
	if _, err := f.pool.Exec(context.Background(),
		`UPDATE registry.user_eid_identities SET user_etsi = $2 WHERE user_id = $1`,
		f.userID, kerneleid.UserEtsi("CID-AA90010111")); err != nil {
		t.Fatal(err)
	}
	if rec := linkEIDFromProfile(t, f); !strings.Contains(rec.Body.String(), `"COMPLETE"`) {
		t.Fatalf("the e-ID link answered %d: %s", rec.Code, rec.Body)
	}
	if !auditedFor(t, f, "identity.eid_linked") {
		t.Error("an e-ID link from the profile left no audit row")
	}
}
