/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package emailverify

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// A module reads nexus's errors, never this package's: each one the rail can
// answer arrives as the sentinel a module's handler switches on.
func TestTheModuleSeesNexusErrors(t *testing.T) {
	cases := []struct {
		in   error
		want error
	}{
		{ErrWrongCode, nexus.ErrEmailCodeWrong},
		{ErrCodeSpent, nexus.ErrEmailCodeSpent},
		{ErrNotConfigured, nexus.ErrEmailVerificationUnavailable},
		{ErrUnauthorizedKey, nexus.ErrEmailVerificationUnavailable},
		{ErrUpstream, nexus.ErrEmailVerificationUnavailable},
		{invalid("the email address is not valid"), nexus.ErrEmailInvalid},
	}
	for _, c := range cases {
		if got := moduleError(c.in); !errors.Is(got, c.want) {
			t.Errorf("moduleError(%v) = %v, want %v", c.in, got, c.want)
		}
	}

	var limited *nexus.EmailRateLimitedError
	if got := moduleError(&RateLimitedError{RetryAfter: 42 * time.Second, msg: "slow down"}); !errors.As(got, &limited) || limited.RetryAfter != 42*time.Second {
		t.Fatalf("a rate limit arrived as %v, want EmailRateLimitedError with its RetryAfter", got)
	}

	// A failure it does not name is not one of the caller's mistakes.
	other := moduleError(fmt.Errorf("connection reset"))
	for _, sentinel := range []error{nexus.ErrEmailInvalid, nexus.ErrEmailCodeWrong, nexus.ErrEmailCodeSpent, nexus.ErrEmailVerificationUnavailable} {
		if errors.Is(other, sentinel) {
			t.Fatalf("an unnamed failure arrived as %v", sentinel)
		}
	}
}

// No workspace is the module's mistake, not the person's address.
func TestSendingForNoWorkspaceIsNotABadAddress(t *testing.T) {
	_, err := AsEmailVerifier(NewService(nil)).Send(context.Background(), " ", nexus.EmailVerificationRequest{Email: "a@example.com"})
	if err == nil || errors.Is(err, nexus.ErrEmailInvalid) {
		t.Fatalf("Send without a workspace answered %v", err)
	}
}

// The module path sends and checks like the portal, records the module as the
// source, and refuses another workspace's verification before an attempt is
// spent on it — answering it exactly as a spent code.
func TestAModuleVerifiesOnlyItsOwnWorkspacesAddresses(t *testing.T) {
	f := newFixture(t)
	rail := AsEmailVerifier(f.svc)
	ctx := nexus.WithAppID(context.Background(), "mn.example.shop")

	sent, err := rail.Send(ctx, f.workspaceID, nexus.EmailVerificationRequest{Email: " Support@Example.com ", Purpose: "support_contact"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if sent.Email != "support@example.com" || sent.Verified || sent.Purpose != "support_contact" {
		t.Fatalf("send answered %+v", sent)
	}
	var source string
	if err := f.pool.QueryRow(context.Background(),
		`SELECT source FROM workspace.email_verifications WHERE id = $1`, sent.ID).Scan(&source); err != nil || source != "mn.example.shop" {
		t.Fatalf("source = %q, %v; want the module's id", source, err)
	}

	f.stub.set("/check", reply{status: http.StatusOK, body: `{"status":"APPROVED"}`})
	other := "00000000-0000-0000-0000-000000000001"
	if _, err := rail.Check(ctx, other, sent.ID, "123456"); !errors.Is(err, nexus.ErrEmailCodeSpent) {
		t.Fatalf("another workspace's check answered %v, want ErrEmailCodeSpent", err)
	}
	if _, _, attempts := f.row(t, sent.ID); attempts != 0 {
		t.Fatalf("another workspace's check spent %d attempts", attempts)
	}
	if calls, _ := f.stub.seen("/check"); calls != 0 {
		t.Fatalf("another workspace's check reached the provider %d times", calls)
	}

	checked, err := rail.Check(ctx, f.workspaceID, sent.ID, "123456")
	if err != nil || !checked.Verified || checked.VerifiedAt == nil {
		t.Fatalf("own check answered %+v, %v", checked, err)
	}
	if _, err := rail.Check(ctx, f.workspaceID, sent.ID, "123456"); !errors.Is(err, nexus.ErrEmailCodeSpent) {
		t.Fatalf("a second check answered %v, want ErrEmailCodeSpent", err)
	}
}
