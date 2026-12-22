package emailverify

import (
	"context"
	"net/http"
	"testing"
)

// A verification's own deadline — the one that stands when the provider names
// none — is CodeTTL added to the database's clock, because takeAttempt and the
// sweep compare expires_at with the database's NOW(). created_at defaults to
// NOW() in the same statement, so an expiry from the same clock is that instant
// plus CodeTTL to the microsecond; one computed in this process never is.
func TestAVerificationExpiresOnTheDatabasesClock(t *testing.T) {
	f := newFixture(t)
	f.stub.set("/send", reply{status: http.StatusOK, body: `{"request_id":"req_clock"}`})
	sent := f.send(t, "clock@example.com")

	var exact bool
	if err := f.pool.QueryRow(context.Background(),
		`SELECT expires_at = created_at + $2::interval FROM workspace.email_verifications WHERE id = $1`,
		sent.ID, CodeTTL.String()).Scan(&exact); err != nil {
		t.Fatal(err)
	}
	if !exact {
		t.Error("the expiry is not the row's own created_at plus CodeTTL: it came from another clock")
	}
}
