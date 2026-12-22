/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * registry.notify and registry.notifications (migrations 00149, 00171): one key
 * is one message and one mail, only a message that asks for it is mailed, a
 * person reads only their own (person_isolation), and a link is a path on this
 * site.
 */

package me_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/me"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

func note(userID, key string) nexus.Notification {
	return nexus.Notification{
		UserID: userID, App: "io.gerege.lease", Key: key, Kind: "lease.expiring",
		Title: map[string]string{"mn": "Түрээс дуусах гэж байна", "en": "Your lease is ending"},
		Body:  map[string]string{"mn": "42 дугаар гэрээ 11-р сард дуусна."},
		Link:  "/apps/lease/42",
		// News a person wants in their mailbox; without it the bell's only (00171).
		SendEmail: true,
	}
}

// verifyEmail gives the person a proven address, the way the hosted check
// leaves one: a VERIFIED row in some workspace's verification log.
func verifyEmail(t *testing.T, pool *pgxpool.Pool, userID string) string {
	t.Helper()
	workspace := seedWorkspace(t, pool)
	var email string
	if err := pool.QueryRow(context.Background(), `
		INSERT INTO workspace.email_verifications (workspace_id, email, token_hash, status, expires_at, verified_at)
		SELECT $1::uuid, u.email, md5(random()::text) || md5(random()::text), 'VERIFIED', NOW(), NOW()
		  FROM registry.users u WHERE u.id = $2::uuid
		RETURNING email`, workspace, userID).Scan(&email); err != nil {
		t.Fatal(err)
	}
	return email
}

// mailbox records what the sweep sent, by address.
type mailbox struct {
	mu   sync.Mutex
	sent map[string][]string
}

func (m *mailbox) send(_ context.Context, to, subject, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sent == nil {
		m.sent = map[string][]string{}
	}
	m.sent[to] = append(m.sent[to], subject+"\n"+body)
	return nil
}

func TestTheSameKeyTwiceIsOneNotificationAndOneMail(t *testing.T) {
	pool := openPool(t)
	store := me.New(pool)
	ctx := context.Background()
	_, userID := seedUser(t, pool)
	email := verifyEmail(t, pool, userID)

	for range 2 {
		if err := store.Notify(ctx, note(userID, "lease-42-2026-11")); err != nil {
			t.Fatalf("notify: %v", err)
		}
	}
	var rows int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM registry.notifications WHERE user_id = $1::uuid`, userID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("two calls with one key left %d rows; want 1", rows)
	}

	box := &mailbox{}
	for range 2 {
		if _, err := store.MailPending(ctx, box.send); err != nil {
			t.Fatalf("mail: %v", err)
		}
	}
	if got := box.sent[email]; len(got) != 1 {
		t.Fatalf("the person was mailed %d times; want once", len(got))
	} else if !strings.Contains(got[0], "/apps/lease/42") || !strings.HasPrefix(got[0], "Түрээс") {
		t.Errorf("the mail is %q", got[0])
	}

	items, err := store.Notifications(ctx, userID, "en", "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Title != "Your lease is ending" || !strings.HasPrefix(items[0].Body, "42") {
		t.Errorf("the bell shows %+v; want the English title and the Mongolian body", items)
	}
	// A team workspace's «Мэдэгдэл» is what that workspace sent: this one sent nothing.
	if theirs, err := store.Notifications(ctx, userID, "en", "", "00000000-0000-0000-0000-0000000000ff", 10); err != nil || len(theirs) != 0 {
		t.Errorf("another workspace's list shows %+v (%v); want nothing", theirs, err)
	}
	if n, _ := store.UnreadCount(ctx, userID); n != 1 {
		t.Errorf("unread = %d; want 1", n)
	}
	if err := store.MarkRead(ctx, userID, ""); err != nil {
		t.Fatal(err)
	}
	if n, _ := store.UnreadCount(ctx, userID); n != 0 {
		t.Errorf("unread after read-all = %d; want 0", n)
	}
}

func TestAMutedKindOrAnUnprovenAddressIsNotMailed(t *testing.T) {
	pool := openPool(t)
	store := me.New(pool)
	ctx := context.Background()
	_, unproven := seedUser(t, pool)
	_, muted := seedUser(t, pool)
	verifyEmail(t, pool, muted)
	if err := store.SetEmailMute(ctx, muted, "lease.expiring", true); err != nil {
		t.Fatal(err)
	}

	for _, userID := range []string{unproven, muted} {
		if err := store.Notify(ctx, note(userID, "k")); err != nil {
			t.Fatal(err)
		}
		var state string
		if err := pool.QueryRow(ctx,
			`SELECT email_state FROM registry.notifications WHERE user_id = $1::uuid`, userID).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state != "none" {
			t.Errorf("email_state = %q; want none", state)
		}
	}
}

func TestALinkIsAPathOnThisSite(t *testing.T) {
	pool := openPool(t)
	store := me.New(pool)
	ctx := context.Background()
	_, userID := seedUser(t, pool)

	for _, link := range []string{"//evil.mn", "/\\evil.mn", "https://evil.mn", "javascript:alert(1)", "apps/x"} {
		n := note(userID, "link-"+link)
		n.Link = link
		if err := store.Notify(ctx, n); !errors.Is(err, nexus.ErrNotificationInvalid) {
			t.Errorf("Notify accepted the link %q (err %v)", link, err)
		}
	}
	// And the database holds the line for a caller that skips Validate.
	if _, err := pool.Exec(ctx,
		`SELECT registry.notify($1::uuid, 'a', 'k', 'k', '{"mn":"x"}', '{"mn":"x"}', '//evil.mn')`, userID); err == nil {
		t.Error("registry.notify stored //evil.mn")
	}
}

// person_isolation, from the role it is written for.
func TestOneUserDoesNotReadAnothersNotifications(t *testing.T) {
	pool := openPool(t)
	store := me.New(pool)
	ctx := context.Background()
	_, mine := seedUser(t, pool)
	_, theirs := seedUser(t, pool)
	for _, userID := range []string{mine, theirs} {
		if err := store.Notify(ctx, note(userID, "k")); err != nil {
			t.Fatal(err)
		}
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('app.current_user', $1, true)`, mine); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE gerege_nexus_workspace`); err != nil {
		t.Fatal(err)
	}

	var seen int
	if err := tx.QueryRow(ctx,
		`SELECT count(*) FROM registry.notifications WHERE user_id IN ($1::uuid, $2::uuid)`, mine, theirs).Scan(&seen); err != nil {
		t.Fatal(err)
	}
	if seen != 1 {
		t.Errorf("the person's session sees %d of the two rows; want only their own", seen)
	}
	tag, err := tx.Exec(ctx, `UPDATE registry.notifications SET read_at = NOW() WHERE user_id = $1::uuid`, theirs)
	if err != nil || tag.RowsAffected() != 0 {
		t.Errorf("marking another person's read: %v rows, err %v", tag.RowsAffected(), err)
	}

	// No workspace bound: a person may notify only themselves.
	if _, err := tx.Exec(ctx, `SAVEPOINT s`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx,
		`SELECT registry.notify($1::uuid, 'a', 'forged', 'k', '{"mn":"x"}', '{"mn":"x"}', '')`, theirs); err == nil ||
		!strings.Contains(err.Error(), "only its own person") {
		t.Errorf("a person's session notified somebody else: %v", err)
	}
	if _, err := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT s`); err != nil {
		t.Fatal(err)
	}
	// And cannot write a row directly, even to themselves.
	if _, err := tx.Exec(ctx,
		`INSERT INTO registry.notifications (user_id, app_id, key, kind, title, body)
		 VALUES ($1::uuid, 'a', 'b', 'c', '{"mn":"x"}', '{"mn":"x"}')`, mine); err == nil ||
		!strings.Contains(err.Error(), "permission denied") {
		t.Errorf("the workspace role inserted a notification directly: %v", err)
	}
}

// A message that does not ask to be mailed is the bell's only, even for a
// person with a proven address; the person's screen lists it as such, and
// the kinds they mail with whether they turned them off.
func TestOnlyAMessageThatAsksIsMailed(t *testing.T) {
	pool := openPool(t)
	store := me.New(pool)
	ctx := context.Background()
	_, userID := seedUser(t, pool)
	email := verifyEmail(t, pool, userID)

	signal := note(userID, "found-3")
	signal.Kind, signal.SendEmail = "call-center.stuck-paid", false
	signal.Title = map[string]string{"mn": "3 нэхэмжлэх: төлбөр орсон, PAID болоогүй"}
	if err := store.Notify(ctx, signal); err != nil {
		t.Fatal(err)
	}
	if err := store.Notify(ctx, note(userID, "lease-42")); err != nil {
		t.Fatal(err)
	}
	var state string
	var asked bool
	if err := pool.QueryRow(ctx, `SELECT email_state, send_email FROM registry.notifications
		 WHERE user_id = $1::uuid AND key = 'found-3'`, userID).Scan(&state, &asked); err != nil {
		t.Fatal(err)
	}
	if state != "none" || asked {
		t.Fatalf("a bell-only message is %s (send_email %v); want none", state, asked)
	}
	box := &mailbox{}
	if _, err := store.MailPending(ctx, box.send); err != nil {
		t.Fatal(err)
	}
	if got := box.sent[email]; len(got) != 1 || !strings.HasPrefix(got[0], "Түрээс") {
		t.Fatalf("mailed %q; want the lease notice only", got)
	}

	if err := store.SetEmailMute(ctx, userID, "lease.expiring", true); err != nil {
		t.Fatal(err)
	}
	if err := store.SetEmailMute(ctx, userID, "old.kind", true); err != nil {
		t.Fatal(err)
	}
	kinds, err := store.EmailKinds(ctx, userID, "en")
	if err != nil {
		t.Fatal(err)
	}
	byKind := map[string]me.EmailKind{}
	for _, k := range kinds {
		byKind[k.Kind] = k
	}
	if len(kinds) != 3 ||
		byKind["call-center.stuck-paid"].SendEmail || byKind["call-center.stuck-paid"].Muted ||
		byKind["call-center.stuck-paid"].Title != "3 нэхэмжлэх: төлбөр орсон, PAID болоогүй" ||
		!byKind["lease.expiring"].SendEmail || !byKind["lease.expiring"].Muted || byKind["lease.expiring"].Title != "Your lease is ending" ||
		!byKind["old.kind"].Muted || byKind["old.kind"].Title != "" {
		t.Fatalf("the person's kinds: %+v", kinds)
	}
}
