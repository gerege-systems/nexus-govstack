/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package profile

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// An address change's code expires on the database's clock, the one confirming
// compares it with — as a phone code does
// (TestAPhoneCodeExpiresOnTheDatabasesClock). created_at defaults to NOW() in
// the same transaction, so an expiry from the same clock is that instant plus
// the lifetime to the microsecond; one computed in this process never is.
func TestAnEmailChangeCodeExpiresOnTheDatabasesClock(t *testing.T) {
	f := newProfileFixture(t)
	res := f.doWithSession(t, f.freshSession(t), http.MethodPost, "/api/v1/me/email/start",
		fmt.Sprintf(`{"email":%q}`, "clock-"+f.userID[:8]+"@example.org"))
	if res.Code != http.StatusOK {
		t.Fatalf("start answered %d: %s", res.Code, res.Body.String())
	}
	var pending pendingEmailChange
	if err := json.Unmarshal(res.Body.Bytes(), &pending); err != nil || pending.ID == "" {
		t.Fatalf("start answered %s (%v)", res.Body.String(), err)
	}
	var exact bool
	var stored time.Time
	if err := f.pool.QueryRow(context.Background(),
		`SELECT expires_at = created_at + $2::interval, expires_at FROM workspace.email_verifications WHERE id = $1`,
		pending.ID, codeTTL.String()).Scan(&exact, &stored); err != nil {
		t.Fatal(err)
	}
	if !exact {
		t.Error("the expiry is not the row's own created_at plus the lifetime: it came from another clock")
	}
	if !pending.ExpiresAt.Equal(stored) {
		t.Errorf("the answer says the code expires at %v, the row holds %v", pending.ExpiresAt, stored)
	}
}
