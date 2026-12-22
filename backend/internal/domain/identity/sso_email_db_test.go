/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A provider that vouches for an address gives it to an account whose address
 * this platform invented: no code is mailed for what Google already proved. A
 * real address stays, and so does one another account holds.
 */

package identity

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/federation"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
)

func TestAVouchedAddressReplacesAnInventedOne(t *testing.T) {
	server, _, pool := ssoModeServer(t, settings.AccessPublic)
	ctx := context.Background()
	stamp := time.Now().UnixNano()

	account := func(email string) string {
		var id string
		if err := pool.QueryRow(ctx,
			`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Somebody') RETURNING id::text`,
			email).Scan(&id); err != nil {
			t.Fatalf("seed an account: %v", err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, id) })
		return id
	}
	emailOf := func(id string) string {
		var e string
		if err := pool.QueryRow(ctx, `SELECT email FROM registry.users WHERE id = $1::uuid`, id).Scan(&e); err != nil {
			t.Fatalf("read the address: %v", err)
		}
		return e
	}
	vouched := func(email string) *federation.Identity {
		return &federation.Identity{Subject: fmt.Sprintf("s-%d-%s", stamp, email), Email: email, EmailVerified: true}
	}

	invented := account(fmt.Sprintf("sso+%d@identity.invalid", stamp))
	google := fmt.Sprintf("person-%d@gmail.com", stamp)
	server.adoptProvidedEmail(ctx, invented, vouched(google))
	if got := emailOf(invented); got != google {
		t.Fatalf("an invented address stayed %q, want the vouched %q", got, google)
	}

	real := account(fmt.Sprintf("own-%d@example.mn", stamp))
	server.adoptProvidedEmail(ctx, real, vouched(fmt.Sprintf("other-%d@gmail.com", stamp)))
	if got := emailOf(real); got != fmt.Sprintf("own-%d@example.mn", stamp) {
		t.Fatalf("a real address was replaced with %q", got)
	}

	second := account(fmt.Sprintf("sso+2-%d@identity.invalid", stamp))
	server.adoptProvidedEmail(ctx, second, vouched(google))
	if got := emailOf(second); got == google {
		t.Fatal("an address another account holds was taken")
	}

	eid := account(fmt.Sprintf("eid+%d@identity.invalid", stamp))
	server.adoptProvidedEmail(ctx, eid, vouched(fmt.Sprintf("eid-%d@gmail.com", stamp)))
	if got := emailOf(eid); got != fmt.Sprintf("eid+%d@identity.invalid", stamp) {
		t.Fatalf("an e-ID account found by its invented address lost it to %q", got)
	}

	unvouched := account(fmt.Sprintf("sso+3-%d@identity.invalid", stamp))
	id := vouched(fmt.Sprintf("maybe-%d@gmail.com", stamp))
	id.EmailVerified = false
	server.adoptProvidedEmail(ctx, unvouched, id)
	if got := emailOf(unvouched); got != fmt.Sprintf("sso+3-%d@identity.invalid", stamp) {
		t.Fatalf("an address the provider did not vouch for was taken: %q", got)
	}
}
