/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The bell: what modules told this person, and the one mail each may send.
 */

package me

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// Notify is nexus.Notifier. One statement; registry.notify (migrations 00149,
// 00171) is what decides who may write to whom, which workspace it is
// from, and whether it is to be mailed. A second call with the same key is not an error.
func (s *Store) Notify(ctx context.Context, n nexus.Notification) error {
	if err := n.Validate(); err != nil {
		return err
	}
	title, _ := json.Marshal(n.Title)
	body, _ := json.Marshal(n.Body)
	if _, err := s.db.Exec(ctx,
		`SELECT registry.notify($1::uuid, $2::text, $3::text, $4::text, $5::jsonb, $6::jsonb, $7::text, $8::boolean)`,
		n.UserID, n.App, n.Key, n.Kind, title, body, n.Link, n.SendEmail); err != nil {
		return fmt.Errorf("notify %s: %w", n.UserID, err)
	}
	return nil
}

// AsNotifier is the adapter the plane provides.
func AsNotifier(s *Store) nexus.Notifier { return s }

// Notification is one row as the bell shows it, already in the reader's
// language.
type Notification struct {
	ID  string `json:"id"`
	App string `json:"app"`
	// Sender is the workspace that sent it, by name; empty when the
	// platform or the person's own app did (docs/REQUESTS.md: a request says
	// where it came from).
	Sender    string  `json:"sender,omitempty"`
	Kind      string  `json:"kind"`
	Title     string  `json:"title"`
	Body      string  `json:"body"`
	Link      string  `json:"link"`
	CreatedAt string  `json:"created_at"`
	ReadAt    *string `json:"read_at"`
}

// Notifications is the person's newest first, `before` an id from the last
// page or "".
//
// The user_id condition is here as well as in the policy. Items leaves it to
// the policy alone; a mark-all-read that relied only on it would, on a
// connection the guard did not bind, mark everybody's.
//
// from, when not "", keeps only what that workspace sent: a workspace
// workspace's «Мэдэгдэл» is its own, not every workspace's the person deals with.
func (s *Store) Notifications(ctx context.Context, userID, locale, before, from string, limit int) ([]Notification, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var cursor, sender any
	if before != "" {
		cursor = before
	}
	if from != "" {
		sender = from
	}
	rows, err := s.db.Query(ctx, `
		SELECT n.id::text, n.app_id, coalesce(t.name, ''), n.kind,
		       coalesce(n.title->>$2, n.title->>'mn'), coalesce(n.body->>$2, n.body->>'mn'),
		       n.link, n.created_at, n.read_at
		  FROM registry.notifications n
		  LEFT JOIN registry.workspaces t ON t.id = n.sender_workspace_id AND t.type = 'team'
		 WHERE n.user_id = $1::uuid
		   AND ($3::uuid IS NULL OR (n.created_at, n.id) <
		        (SELECT c.created_at, c.id FROM registry.notifications c WHERE c.id = $3::uuid AND c.user_id = $1::uuid))
		   AND ($5::uuid IS NULL OR n.sender_workspace_id = $5::uuid)
		 ORDER BY n.created_at DESC, n.id DESC
		 LIMIT $4`, userID, locale, cursor, limit, sender)
	if err != nil {
		return nil, fmt.Errorf("list notifications: %w", err)
	}
	defer rows.Close()
	out := make([]Notification, 0, limit)
	for rows.Next() {
		var item Notification
		var created time.Time
		var read *time.Time
		if err := rows.Scan(&item.ID, &item.App, &item.Sender, &item.Kind, &item.Title, &item.Body,
			&item.Link, &created, &read); err != nil {
			return nil, fmt.Errorf("read a notification: %w", err)
		}
		item.CreatedAt = created.Format(time.RFC3339)
		if read != nil {
			at := read.Format(time.RFC3339)
			item.ReadAt = &at
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// UnreadCount is the number on the bell.
func (s *Store) UnreadCount(ctx context.Context, userID string) (int, error) {
	var count int
	err := s.db.QueryRow(ctx,
		`SELECT count(*) FROM registry.notifications WHERE user_id = $1::uuid AND read_at IS NULL`,
		userID).Scan(&count)
	return count, err
}

// MarkRead marks one, or every unread one when id is "". Marking a read one
// again keeps the first time.
func (s *Store) MarkRead(ctx context.Context, userID, id string) error {
	var target any
	if id != "" {
		target = id
	}
	_, err := s.db.Exec(ctx, `
		UPDATE registry.notifications SET read_at = NOW()
		 WHERE user_id = $1::uuid AND read_at IS NULL AND ($2::uuid IS NULL OR id = $2::uuid)`,
		userID, target)
	return err
}

// EmailMutes is the kinds this person will not be mailed.
func (s *Store) EmailMutes(ctx context.Context, userID string) ([]string, error) {
	rows, err := s.db.Query(ctx,
		`SELECT kind FROM registry.notification_email_mutes WHERE user_id = $1::uuid ORDER BY kind`, userID)
	if err != nil {
		return nil, err
	}
	kinds, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if kinds == nil {
		kinds = []string{}
	}
	return kinds, err
}

// EmailKind is one kind of message this person has had, for the screen
// where they choose which come by e-mail.
type EmailKind struct {
	Kind  string `json:"kind"`
	App   string `json:"app"`
	Title string `json:"title"` // the newest one's, in the reader's language
	// SendEmail is whether the module mails this kind at all
	// (nexus.Notification.SendEmail); a kind it does not is the bell's only,
	// and there is nothing for the person to turn off.
	SendEmail bool `json:"send_email"`
	Muted     bool `json:"muted"`
}

// emailKindsDays is how far back the kinds a person has had are looked for.
const emailKindsDays = 90

// EmailKinds is the kinds this person has had in emailKindsDays, newest
// first, and the ones they turned off before that.
func (s *Store) EmailKinds(ctx context.Context, userID, locale string) ([]EmailKind, error) {
	rows, err := s.db.Query(ctx, `
		SELECT DISTINCT ON (n.kind) n.kind, n.app_id, coalesce(n.title->>$2, n.title->>'mn'),
		       bool_or(n.send_email) OVER (PARTITION BY n.kind), n.created_at
		  FROM registry.notifications n
		 WHERE n.user_id = $1::uuid AND n.created_at > NOW() - make_interval(days => $3)
		 ORDER BY n.kind, n.created_at DESC`, userID, locale, emailKindsDays)
	if err != nil {
		return nil, fmt.Errorf("list notification kinds: %w", err)
	}
	type seen struct {
		EmailKind
		at time.Time
	}
	var had []seen
	for rows.Next() {
		var k seen
		if err := rows.Scan(&k.Kind, &k.App, &k.Title, &k.SendEmail, &k.at); err != nil {
			rows.Close()
			return nil, fmt.Errorf("read a notification kind: %w", err)
		}
		had = append(had, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	muted, err := s.EmailMutes(ctx, userID)
	if err != nil {
		return nil, err
	}
	off := map[string]bool{}
	for _, kind := range muted {
		off[kind] = true
	}
	sort.SliceStable(had, func(i, j int) bool { return had[i].at.After(had[j].at) })
	out := make([]EmailKind, 0, len(had)+len(muted))
	listed := map[string]bool{}
	for _, k := range had {
		k.Muted = off[k.Kind]
		out = append(out, k.EmailKind)
		listed[k.Kind] = true
	}
	for _, kind := range muted {
		if !listed[kind] {
			out = append(out, EmailKind{Kind: kind, SendEmail: true, Muted: true})
		}
	}
	return out, nil
}

// SetEmailMute stops (muted) or resumes mail of one kind. Both are idempotent.
func (s *Store) SetEmailMute(ctx context.Context, userID, kind string, muted bool) error {
	statement := `DELETE FROM registry.notification_email_mutes WHERE user_id = $1::uuid AND kind = $2`
	if muted {
		statement = `INSERT INTO registry.notification_email_mutes (user_id, kind) VALUES ($1::uuid, $2) ON CONFLICT DO NOTHING`
	}
	_, err := s.db.Exec(ctx, statement, userID, kind)
	return err
}

// Mailer sends one plain-text message. The host builds it from the report
// deliverer (the Gerege API Gateway); this package knows nothing of transport.
type Mailer func(ctx context.Context, to, subject, body string) error

// mailWindow is how old a pending mail may be and still go. A deployment that
// gains a relay a month from now should not open by mailing a month of news.
const mailWindow = 24 * time.Hour

// StartMail runs the sweep that mails pending notifications, every minute.
// relay is asked each pass and nil means none is configured: the relay is a
// credential an administrator can set without a restart.
func (s *Store) StartMail(ctx context.Context, relay func() Mailer) {
	async.Every(ctx, "notification-mail", time.Minute, func(ctx context.Context) error {
		if send := relay(); send != nil {
			if _, err := s.MailPending(ctx, send); err != nil && !errors.Is(err, context.Canceled) {
				slog.Warn("notification mail sweep failed", "error", err)
				return err
			}
		}
		return nil
	}, async.RunFirst())
}

// MailPending claims up to a batch of pending mails and sends them, returning
// how many went.
//
// Claimed before sent, in its own statement, so that a retry, a second replica
// or the next tick finds the row 'claimed' and leaves it. The cost is the other
// way round: a process that dies between the claim and the send loses that one
// mail. A notification is also on the bell, so lost beats doubled.
//
// ponytail: one batch of 50 a minute on one goroutine — about 72,000 mails a
// day per replica. A deployment that needs more wants a queue and a provider's
// API rather than a bigger batch here.
func (s *Store) MailPending(ctx context.Context, send Mailer) (int, error) {
	rows, err := s.db.Query(ctx, `
		WITH claimed AS (
		    UPDATE registry.notifications SET email_state = 'claimed'
		     WHERE id IN (SELECT id FROM registry.notifications
		                   WHERE email_state = 'pending' AND created_at > NOW() - make_interval(secs => $1)
		                   ORDER BY created_at
		                   LIMIT 50
		                   FOR UPDATE SKIP LOCKED)
		    RETURNING id, user_id, title, body, link)
		SELECT c.id::text, u.email,
		       coalesce(c.title->>nullif(u.locale, ''), c.title->>'mn'),
		       coalesce(c.body->>nullif(u.locale, ''), c.body->>'mn'),
		       c.link
		  FROM claimed c JOIN registry.users u ON u.id = c.user_id`,
		mailWindow.Seconds())
	if err != nil {
		return 0, fmt.Errorf("claim pending notification mail: %w", err)
	}
	type mail struct{ id, to, subject, body, link string }
	var batch []mail
	for rows.Next() {
		var m mail
		if err := rows.Scan(&m.id, &m.to, &m.subject, &m.body, &m.link); err != nil {
			rows.Close()
			return 0, err
		}
		batch = append(batch, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	origin := config.WebOrigin()
	// Outcomes are recorded on a context that outlives a shutdown, and mails
	// claimed but not attempted go back to 'pending' on an early return, so a
	// database error or a restart mid-batch does not leave them 'claimed'.
	recordCtx := context.WithoutCancel(ctx)
	next := 0
	defer func() {
		if next >= len(batch) {
			return
		}
		ids := make([]string, 0, len(batch)-next)
		for _, m := range batch[next:] {
			ids = append(ids, m.id)
		}
		if _, err := s.db.Exec(recordCtx, `
			UPDATE registry.notifications SET email_state = 'pending'
			 WHERE id = ANY($1::uuid[]) AND email_state = 'claimed'`, ids); err != nil {
			slog.Error("could not release unsent notification mail", "count", len(ids), "error", err)
		}
	}()
	sent := 0
	for i, m := range batch {
		if err := ctx.Err(); err != nil {
			return sent, err
		}
		text := m.body
		if m.link != "" {
			text += "\n\n" + origin + m.link
		}
		state := "sent"
		if err := send(ctx, m.to, m.subject, text); err != nil {
			state = "failed"
			slog.Warn("could not mail a notification", "notification_id", m.id, "error", err)
		} else {
			sent++
		}
		// Attempted: never released back to 'pending', even if recording fails,
		// so a mail that may have gone is not sent twice.
		next = i + 1
		if _, err := s.db.Exec(recordCtx, `
			UPDATE registry.notifications
			   SET email_state = $2::varchar, email_sent_at = CASE WHEN $2::varchar = 'sent' THEN NOW() END
			 WHERE id = $1::uuid`, m.id, state); err != nil {
			return sent, fmt.Errorf("record a notification mail: %w", err)
		}
	}
	return sent, nil
}
