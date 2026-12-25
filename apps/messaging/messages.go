package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
)

const (
	maxRecipients = 5000 // copies are recipients too
	// maxCopies is how many addresses every mail relay takes at once (RFC 5321).
	maxCopies = 100
	// maxAhead is how far away the last round may be, and so the longest that
	// there can be between two.
	maxAhead = 5 * 366 * 24 * time.Hour
	// sameWithin is how soon the same request without a transaction id is
	// taken for the first one, sent again because its answer was lost.
	sameWithin = time.Minute
	// keepUnsent is how long the text of a message that could not be sent
	// waits for somebody to ask for it again.
	keepUnsent = 7 * 24 * time.Hour
	// keepStatus is how long a request's status can be asked for.
	keepStatus = 90 * 24 * time.Hour
)

type messaging struct {
	*blocksdk.Block
	config
}

// errInvalid is a request that cannot be taken; its text is for the caller.
type errInvalid string

func (e errInvalid) Error() string { return string(e) }

var (
	errChannelOff = errors.New("this block has no such channel")
	errTaken      = errors.New("the transaction id was used for another request")
)

// order is what a client asks for, whichever API it came through.
type order struct {
	TransactionID string      `json:"transaction_id"`
	Channel       string      `json:"channel"`
	Type          string      `json:"type"` // regular or emergency
	Sender        sender      `json:"sender"`
	Content       content     `json:"content"`
	Recipients    []recipient `json:"recipients"`
	SendAt        *time.Time  `json:"send_at,omitempty"`
	Repeat        *repeat     `json:"repeat,omitempty"`
}

func (o order) copies() (n int) {
	for _, r := range o.Recipients {
		n += len(r.CC) + len(r.BCC)
	}
	return n
}

type repeat struct {
	EveryMinutes int       `json:"every_minutes"`
	Until        time.Time `json:"until"`
}

// validate normalises o, or says what is wrong with it.
func (m *messaging) validate(o *order, now time.Time) error {
	ch, known := m.channels[o.Channel]
	switch {
	case o.Channel != "email" && o.Channel != "sms":
		return errInvalid("channel must be email or sms")
	case !known:
		return errChannelOff
	case o.Type != "" && o.Type != "regular" && o.Type != "emergency":
		return errInvalid("type must be regular or emergency")
	case len(o.TransactionID) > 200:
		return errInvalid("transaction_id has at most 200 characters")
	case len(o.Recipients) == 0 || len(o.Recipients) > maxRecipients:
		return errInvalid(fmt.Sprintf("a request has between 1 and %d recipients", maxRecipients))
	case strings.TrimSpace(o.Content.Body) == "":
		return errInvalid("the message has no text")
	case o.Channel == "email" && strings.TrimSpace(o.Content.Title) == "":
		return errInvalid("an email needs a title")
	case utf8.RuneCountInString(o.Content.Title) > 500:
		return errInvalid("a title has at most 500 characters")
	case o.Channel == "sms" && utf8.RuneCountInString(o.Content.Title+o.Content.Body) > 1000:
		return errInvalid("an SMS has at most 1000 characters")
	}
	if o.Sender.ReplyTo != "" {
		address, err := plainAddress(o.Sender.ReplyTo)
		if err != nil {
			return errInvalid("reply_to is not an email address")
		}
		o.Sender.ReplyTo = address
	}
	if len(o.Recipients)+o.copies() > maxRecipients {
		return errInvalid(fmt.Sprintf("a request has at most %d recipients, copies among them", maxRecipients))
	}
	for i := range o.Recipients {
		if len(o.Recipients[i].CC)+len(o.Recipients[i].BCC) > maxCopies {
			return errInvalid(fmt.Sprintf("recipient %d: a message has at most %d copies", i+1, maxCopies))
		}
		checked, err := ch.check(o.Recipients[i])
		if err != nil {
			return errInvalid(fmt.Sprintf("recipient %d: %s", i+1, err))
		}
		o.Recipients[i] = checked
	}
	if o.SendAt != nil && o.SendAt.After(now.Add(366*24*time.Hour)) {
		return errInvalid("send_at is more than a year away")
	}
	if r := o.Repeat; r != nil {
		first := now
		if o.SendAt != nil {
			first = *o.SendAt
		}
		if r.EveryMinutes < 1 || r.EveryMinutes > int(maxAhead/time.Minute) || !r.Until.After(first) || r.Until.After(now.Add(maxAhead)) {
			return errInvalid("repeat needs every_minutes of at least 1 and at most five years, and until after the first round and within five years")
		}
	}
	return nil
}

// accept puts o in the queue and returns its id. The same request again gets
// the same id, and created is false.
func (m *messaging) accept(ctx context.Context, c blocksdk.Client, o order) (id string, created bool, err error) {
	now := time.Now()
	if err := m.validate(&o, now); err != nil {
		return "", false, err
	}
	plain, err := json.Marshal(o)
	if err != nil {
		return "", false, err
	}
	hash := m.Fingerprint(append([]byte(c.ID+"\n"), plain...))
	id = uuid.NewString()
	next, priority := now, 1
	if o.SendAt != nil && o.SendAt.After(now) {
		next = *o.SendAt
	}
	if o.Type == "emergency" {
		priority = 0
	}
	var every *int64
	var until *time.Time
	if o.Repeat != nil {
		seconds := int64(o.Repeat.EveryMinutes) * 60
		every, until = &seconds, &o.Repeat.Until
	}
	err = pgx.BeginFunc(ctx, m.DB(), func(tx pgx.Tx) error {
		// Two copies of one request at the same moment wait for each other here.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, c.ID+"\n"+o.TransactionID+"\n"+base64.StdEncoding.EncodeToString(hash)); err != nil {
			return err
		}
		if o.TransactionID == "" {
			var first string
			err := tx.QueryRow(ctx, `SELECT id::text FROM requests WHERE client_id = $1 AND hash = $2 AND transaction_id = ''
				AND created_at > $3 ORDER BY created_at DESC LIMIT 1`, c.ID, hash, now.Add(-sameWithin)).Scan(&first)
			if err == nil {
				id = first
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		tag, err := tx.Exec(ctx, `INSERT INTO requests (id, client_id, transaction_id, hash, channel, priority, recipients, sealed, next_at, repeat_seconds, repeat_until)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) ON CONFLICT DO NOTHING`,
			id, c.ID, o.TransactionID, hash, o.Channel, priority, len(o.Recipients), m.Seal(plain, "request:"+id), next, every, until)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			var same bool
			if err := tx.QueryRow(ctx, `SELECT id::text, hash = $3 FROM requests WHERE client_id = $1 AND transaction_id = $2`,
				c.ID, o.TransactionID, hash).Scan(&id, &same); err != nil {
				return err
			}
			if !same {
				return errTaken
			}
			return nil
		}
		created = true
		return blocksdk.Audit(ctx, tx, blocksdk.Entry{Actor: c.Actor(), Action: "message.accept", Target: "request:" + id,
			Detail: map[string]any{"channel": o.Channel, "priority": priority, "recipients": len(o.Recipients), "copies": o.copies()}})
	})
	return id, created, err
}

// prepareDue turns the requests that are due into messages, one for each
// recipient, emergencies first.
func (m *messaging) prepareDue(ctx context.Context) error {
	for ctx.Err() == nil {
		done, err := m.prepareOne(ctx)
		if err != nil {
			slog.Error("a request could not be prepared", "error", err)
			return err
		}
		if done {
			return nil
		}
	}
	return nil
}

// prepareOne takes the first request that is due. One that cannot be prepared
// must not keep the others from it, so it is put off.
func (m *messaging) prepareOne(ctx context.Context) (done bool, err error) {
	id, done, err := m.prepareFirst(ctx)
	if err == nil || id == "" || ctx.Err() != nil {
		return done, err
	}
	slog.Error("a request could not be prepared", "request_id", id, "error", err)
	_, err = m.DB().Exec(ctx, `UPDATE requests SET next_at = now() + interval '1 minute' WHERE id = $1 AND next_at <= now()`, id)
	return false, err
}

func (m *messaging) prepareFirst(ctx context.Context) (id string, done bool, err error) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("preparing a request panicked", "request_id", id, "panic", p, "stack", string(debug.Stack()))
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	err = pgx.BeginFunc(ctx, m.DB(), func(tx pgx.Tx) error {
		var channel string
		var priority int
		var sealed []byte
		var at, now time.Time
		var every *int64
		var until *time.Time
		err := tx.QueryRow(ctx, `SELECT id::text, channel, priority, sealed, next_at, now(), repeat_seconds, repeat_until FROM requests
			WHERE next_at <= now() ORDER BY priority, next_at LIMIT 1 FOR UPDATE SKIP LOCKED`).
			Scan(&id, &channel, &priority, &sealed, &at, &now, &every, &until)
		if errors.Is(err, pgx.ErrNoRows) {
			done = true
			return nil
		}
		if err != nil {
			return err
		}
		plain, err := m.Open(sealed, "request:"+id)
		if err != nil {
			return err
		}
		var o order
		if err := json.Unmarshal(plain, &o); err != nil {
			return err
		}
		rows := make([][]any, 0, len(o.Recipients))
		for _, to := range o.Recipients {
			messageID := uuid.New()
			body, err := json.Marshal(letter{To: to, Sender: o.Sender, Content: o.Content})
			if err != nil {
				return err
			}
			rows = append(rows, []any{messageID, uuid.MustParse(id), channel, int16(priority), m.Fingerprint([]byte(to.Address)), m.Seal(body, "message:"+messageID.String())})
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"messages"},
			[]string{"id", "request_id", "channel", "priority", "destination", "sealed"}, pgx.CopyFromRows(rows)); err != nil {
			return err
		}
		// The next round keeps to the timetable, and rounds that were missed
		// while the block was down are not made up for all at once. What is due
		// goes by the database's clock, and so does this: by a clock behind it
		// the round just made would be due again, over and over.
		if every != nil && *every <= int64(maxAhead/time.Second) {
			step := time.Duration(*every) * time.Second
			for !at.After(now) {
				at = at.Add(step * (1 + max(0, now.Sub(at)/step-1)))
			}
			if !at.After(*until) {
				_, err = tx.Exec(ctx, `UPDATE requests SET next_at = $2 WHERE id = $1`, id, at)
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE requests SET next_at = NULL, sealed = NULL WHERE id = $1`, id)
		return err
	})
	return id, done, err
}

type claimed struct {
	ID, RequestID, ClientID, TransactionID string
	Destination, Sealed                    []byte
	Attempts                               int
}

// sender is the work of one channel: what is due, emergencies first and then
// in the order they came, no faster than the channel allows. Several copies of
// the block share it. A claimed message is its claimer's for five minutes.
func (m *messaging) sender(channel string) func(context.Context) error {
	return func(ctx context.Context) error {
		for ctx.Err() == nil {
			rows, err := m.DB().Query(ctx, `WITH due AS (
					SELECT id FROM messages WHERE channel = $1 AND state IN ('processing', 'deferred') AND next_at <= now()
					ORDER BY priority, next_at LIMIT 10 FOR UPDATE SKIP LOCKED
				), mine AS (
					UPDATE messages m SET attempts = attempts + 1, next_at = now() + interval '5 minutes'
					FROM due WHERE m.id = due.id RETURNING m.*
				)
				SELECT mine.id::text, r.id::text, r.client_id::text, r.transaction_id, mine.destination, mine.sealed, mine.attempts
				FROM mine JOIN requests r ON r.id = mine.request_id`, channel)
			if err != nil {
				return err
			}
			due, err := pgx.CollectRows(rows, pgx.RowToStructByPos[claimed])
			if err != nil {
				return err
			}
			if len(due) == 0 {
				return nil
			}
			var wg sync.WaitGroup
			for _, c := range due {
				if err := m.limits[channel].Wait(ctx); err != nil {
					break // stopping; what was not reached is taken when its claim runs out
				}
				wg.Go(func() { m.attempt(ctx, channel, c) })
			}
			wg.Wait()
		}
		return nil
	}
}

func (m *messaging) attempt(ctx context.Context, channel string, c claimed) {
	plain, err := m.Open(c.Sealed, "message:"+c.ID)
	l := letter{}
	if err == nil {
		err = json.Unmarshal(plain, &l)
	}
	if err != nil {
		err = fmt.Errorf("%w: it cannot be read", errMessage)
	} else {
		l.ID = c.ID
		err = m.channels[channel].send(ctx, l)
	}
	if err != nil && ctx.Err() != nil {
		return
	}
	state, event, reason := "delivered", eventDelivered, ""
	var next time.Time
	switch {
	case err == nil:
	case errors.Is(err, errRecipient):
		state, event, reason = "bounced", eventBounced, err.Error()
	case errors.Is(err, errMessage):
		state, event, reason = "not_sent", eventNotSent, err.Error()
	case c.Attempts > len(m.waits):
		state, event, reason = "not_sent", eventNotSent, "every attempt failed"
	default:
		state, event, reason = "deferred", "", "the provider did not answer or asked to wait"
		next = time.Now().Add(m.waits[c.Attempts-1])
	}
	if err != nil {
		slog.Warn("a message was not sent", "message_id", c.ID, "channel", channel, "state", state, "attempt", c.Attempts, "error", err)
	}
	if err := m.record(context.WithoutCancel(ctx), channel, c, state, event, reason, next); err != nil {
		slog.Error("a message's result was not kept", "message_id", c.ID, "error", err)
	}
}

// record keeps what became of an attempt, its audit entry and its event
// together. A message that arrived, or never can, loses its text here; one
// that was not sent keeps it for keepUnsent.
func (m *messaging) record(ctx context.Context, channel string, c claimed, state, event, reason string, next time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return pgx.BeginFunc(ctx, m.DB(), func(tx pgx.Tx) error {
		var err error
		if event == "" {
			_, err = tx.Exec(ctx, `UPDATE messages SET state = $2, reason = $3, next_at = $4 WHERE id = $1`, c.ID, state, reason, next)
		} else {
			_, err = tx.Exec(ctx, `UPDATE messages SET state = $2, reason = $3, finished_at = now(),
				sealed = CASE WHEN $2 = 'not_sent' THEN sealed END WHERE id = $1`, c.ID, state, reason)
		}
		if err != nil {
			return err
		}
		if err := blocksdk.Audit(ctx, tx, blocksdk.Entry{Actor: "channel:" + channel, Action: "message." + state, Target: "message:" + c.ID,
			Detail: map[string]any{"request": c.RequestID, "source": c.ClientID, "destination": base64.RawURLEncoding.EncodeToString(c.Destination[:12]), "attempt": c.Attempts}}); err != nil {
			return err
		}
		if event == "" {
			return nil
		}
		return m.Publish(ctx, tx, c.ClientID, event, map[string]string{"id": c.RequestID, "transaction_id": c.TransactionID, "message_id": c.ID, "reason": reason})
	})
}

// status is what became of a request: how many of its messages are where.
type status struct {
	ID            string     `json:"id"`
	TransactionID string     `json:"transaction_id"`
	Channel       string     `json:"channel"`
	CreatedAt     time.Time  `json:"created_at"`
	NextAt        *time.Time `json:"next_at"`
	CancelledAt   *time.Time `json:"cancelled_at"`
	Scheduled     int        `json:"scheduled"`
	Processing    int        `json:"processing"`
	Deferred      int        `json:"deferred"`
	Bounced       int        `json:"bounced"`
	NotSent       int        `json:"not_sent"`
	Delivered     int        `json:"delivered"`
}

func (m *messaging) status(ctx context.Context, c blocksdk.Client, id string) (status, bool, error) {
	rows, err := m.DB().Query(ctx, `SELECT r.id::text, r.transaction_id, r.channel, r.created_at, r.next_at, r.cancelled_at,
			CASE WHEN r.next_at IS NULL THEN 0 ELSE r.recipients END,
			count(*) FILTER (WHERE m.state = 'processing'), count(*) FILTER (WHERE m.state = 'deferred'),
			count(*) FILTER (WHERE m.state = 'bounced'), count(*) FILTER (WHERE m.state = 'not_sent'),
			count(*) FILTER (WHERE m.state = 'delivered')
		FROM requests r LEFT JOIN messages m ON m.request_id = r.id
		WHERE r.id::text = $1 AND r.client_id = $2 GROUP BY r.id`, id, c.ID)
	if err != nil {
		return status{}, false, err
	}
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[status])
	if err != nil || len(found) == 0 {
		return status{}, false, err
	}
	return found[0], true, nil
}

// stop cancels the rounds still to come, and again puts what could not be sent
// back in the queue. Each says how many messages it touched.
func (m *messaging) stop(ctx context.Context, c blocksdk.Client, id string) (n int64, err error) {
	return m.change(ctx, c, id, "message.cancel", `UPDATE requests SET next_at = NULL, sealed = NULL, cancelled_at = now()
		WHERE id::text = $1 AND client_id = $2 AND next_at IS NOT NULL`)
}

func (m *messaging) again(ctx context.Context, c blocksdk.Client, id string) (n int64, err error) {
	return m.change(ctx, c, id, "message.resend", `UPDATE messages SET state = 'processing', attempts = 0, next_at = now(), finished_at = NULL, reason = ''
		FROM requests r WHERE r.id = request_id AND r.id::text = $1 AND r.client_id = $2 AND state = 'not_sent' AND messages.sealed IS NOT NULL`)
}

func (m *messaging) change(ctx context.Context, c blocksdk.Client, id, action, sql string) (n int64, err error) {
	err = pgx.BeginFunc(ctx, m.DB(), func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, sql, id, c.ID)
		if n = tag.RowsAffected(); err != nil || n == 0 {
			return err
		}
		return blocksdk.Audit(ctx, tx, blocksdk.Entry{Actor: c.Actor(), Action: action, Target: "request:" + id})
	})
	return n, err
}

func (m *messaging) sweep(ctx context.Context) error {
	if _, err := m.DB().Exec(ctx, `UPDATE messages SET sealed = NULL WHERE state = 'not_sent' AND sealed IS NOT NULL AND finished_at < $1`,
		time.Now().Add(-keepUnsent)); err != nil {
		return err
	}
	_, err := m.DB().Exec(ctx, `DELETE FROM requests r WHERE created_at < $1 AND next_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.request_id = r.id AND (m.finished_at IS NULL OR m.finished_at >= $1))`,
		time.Now().Add(-keepStatus))
	return err
}
