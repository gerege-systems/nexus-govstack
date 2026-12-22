/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"errors"
	"testing"
	"time"
)

type keyClock struct{ at time.Time }

func (c *keyClock) now() time.Time          { return c.at }
func (c *keyClock) advance(d time.Duration) { c.at = c.at.Add(d) }
func newKeyClock() *keyClock                { return &keyClock{at: time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)} }
func fakeKey(kid string) *signingKey        { return &signingKey{KID: kid} }
func keyLoader(calls *int, key **signingKey, err *error) func(context.Context) (*signingKey, error) {
	return func(context.Context) (*signingKey, error) {
		*calls++
		return *key, *err
	}
}

// A database outage does not become a query per mint: the cached key keeps
// signing and the load is retried only after the backoff.
func TestAFailedKeyRefreshKeepsTheCachedKeyAndBacksOff(t *testing.T) {
	clock := newKeyClock()
	calls := 0
	key := fakeKey("good")
	var loadErr error
	s := &SSOProvider{now: clock.now, loadKey: keyLoader(&calls, &key, &loadErr)}
	ctx := context.Background()

	if got, err := s.signingKey(ctx); err != nil || got.KID != "good" || calls != 1 {
		t.Fatalf("first load: %v %v calls=%d", got, err, calls)
	}
	if _, _ = s.signingKey(ctx); calls != 1 {
		t.Fatalf("a fresh cache read the database again: calls=%d", calls)
	}

	clock.advance(keyCacheTTL + time.Second)
	key, loadErr = nil, errors.New("database is down")
	if got, err := s.signingKey(ctx); err != nil || got.KID != "good" || calls != 2 {
		t.Fatalf("stale cache with a failing database: %v %v calls=%d", got, err, calls)
	}
	for range 5 {
		if got, err := s.signingKey(ctx); err != nil || got.KID != "good" {
			t.Fatalf("inside the backoff: %v %v", got, err)
		}
	}
	if calls != 2 {
		t.Fatalf("the backoff did not hold: calls=%d", calls)
	}

	clock.advance(keyRetryBackoff + time.Second)
	key, loadErr = fakeKey("rotated"), nil
	if got, err := s.signingKey(ctx); err != nil || got.KID != "rotated" || calls != 3 {
		t.Fatalf("after the backoff: %v %v calls=%d", got, err, calls)
	}
}

// A process that never loaded a key fails, and does not retry on every call.
func TestAKeyThatNeverLoadedFailsWithoutHammeringTheDatabase(t *testing.T) {
	clock := newKeyClock()
	calls := 0
	var key *signingKey
	loadErr := errors.New("database is down")
	s := &SSOProvider{now: clock.now, loadKey: keyLoader(&calls, &key, &loadErr)}
	ctx := context.Background()

	if _, err := s.signingKey(ctx); !errors.Is(err, loadErr) {
		t.Fatalf("first load: %v", err)
	}
	for range 3 {
		if _, err := s.signingKey(ctx); !errors.Is(err, errSigningKeyUnavailable) {
			t.Fatalf("inside the backoff: %v", err)
		}
	}
	if calls != 1 {
		t.Fatalf("calls=%d, want 1", calls)
	}
	clock.advance(keyRetryBackoff)
	key, loadErr = fakeKey("good"), nil
	if got, err := s.signingKey(ctx); err != nil || got.KID != "good" {
		t.Fatalf("after the backoff: %v %v", got, err)
	}
}

// While one goroutine loads, the others sign with the cached key.
func TestAConcurrentLoadIsNotJoined(t *testing.T) {
	clock := newKeyClock()
	s := &SSOProvider{now: clock.now, key: fakeKey("cached"), keyLoaded: clock.now().Add(-keyCacheTTL - time.Second), keyLoading: true,
		loadKey: func(context.Context) (*signingKey, error) {
			t.Fatal("a second loader joined the one in flight")
			return nil, nil
		}}
	if got, err := s.signingKey(context.Background()); err != nil || got.KID != "cached" {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestIntrospectionStaysInsideOneWorkspace(t *testing.T) {
	s := &SSOProvider{}
	ctx := context.Background()
	own := &Client{ClientID: "a", WorkspaceID: "t1", ClientType: clientTypePublic}
	if !s.mayIntrospect(ctx, own, "a") {
		t.Error("a client could not introspect its own token")
	}
	// A public client never reaches the lookup (the provider has no store here).
	if s.mayIntrospect(ctx, own, "b") {
		t.Error("a public client introspected another client's token")
	}
	if !sameWorkspace(&Client{WorkspaceID: "t1"}, &Client{WorkspaceID: "t1"}) {
		t.Error("two clients of one workspace were not the same workspace")
	}
	if sameWorkspace(&Client{WorkspaceID: "t1"}, &Client{WorkspaceID: "t2"}) ||
		sameWorkspace(&Client{}, &Client{}) {
		t.Error("clients of different or no workspaces were treated as one")
	}
}

// A load that sees a cancelled context does not start the backoff: the next
// mint tries again at once instead of refusing id_tokens for thirty seconds.
func TestACancelledKeyLoadDoesNotBackOff(t *testing.T) {
	now := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	calls := 0
	p := &SSOProvider{now: func() time.Time { return now }}
	p.loadKey = func(ctx context.Context) (*signingKey, error) {
		calls++
		if calls == 1 {
			return nil, context.Canceled
		}
		return &signingKey{}, nil
	}
	if _, err := p.signingKey(context.Background()); err == nil {
		t.Fatal("the cancelled load produced a key")
	}
	if _, err := p.signingKey(context.Background()); err != nil {
		t.Fatalf("the load after a cancellation was held back: %v", err)
	}
	if calls != 2 {
		t.Errorf("loads = %d, want 2", calls)
	}
}

// The request's own cancellation does not reach the load.
func TestTheKeyLoadIgnoresTheRequestsCancellation(t *testing.T) {
	p := &SSOProvider{}
	p.loadKey = func(ctx context.Context) (*signingKey, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return &signingKey{}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.signingKey(ctx); err != nil {
		t.Errorf("a cancelled request stopped the key load: %v", err)
	}
}
