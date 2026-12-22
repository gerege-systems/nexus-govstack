/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package blocksdk

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/netguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// Webhooks follow Standard Webhooks (standardwebhooks.com), so that a receiver
// can use a library it already has: webhook-id is the same in every attempt,
// and webhook-signature is an HMAC-SHA256 over id, timestamp and body.
const (
	headerID        = "webhook-id"
	headerTimestamp = "webhook-timestamp"
	headerSignature = "webhook-signature"

	secretPrefix = "whsec_"
	tolerance    = 5 * time.Minute
	// keepEvents outlasts the retries, so that a receiver still knows an event
	// it had when the last attempt arrives.
	keepEvents = 30 * 24 * time.Hour
)

// waits are between attempts; after the last the delivery has failed, until
// the subscriber asks for it again.
var waits = []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute,
	2 * time.Hour, 6 * time.Hour, 12 * time.Hour, 24 * time.Hour}

// Event is what a webhook carries.
type Event struct {
	ID        string          `json:"-"`
	Type      string          `json:"type"`
	Timestamp time.Time       `json:"timestamp"`
	Data      json.RawMessage `json:"data"`
}

// Publish sends an event to the subscriptions of the client it concerns. It is
// written in tx: a change that is rolled back is never announced, and one that
// is kept always is, even if the block stops in between.
func (b *Block) Publish(ctx context.Context, tx pgx.Tx, clientID, eventType string, data any) error {
	if !slices.Contains(b.opts.Events, eventType) {
		return fmt.Errorf("blocksdk: %q is not one of the block's events", eventType)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("blocksdk: event: %w", err)
	}
	body, err := json.Marshal(Event{Type: eventType, Timestamp: time.Now().UTC(), Data: raw})
	if err != nil {
		return fmt.Errorf("blocksdk: event: %w", err)
	}
	// Without a subscriber there is nothing to keep.
	if _, err := tx.Exec(ctx, `WITH wanted AS (
			SELECT id FROM block_subscriptions WHERE client_id = $1 AND $2 = ANY (events)
		), event AS (
			INSERT INTO block_events (type, body) SELECT $2, $3 WHERE EXISTS (SELECT 1 FROM wanted) RETURNING id
		)
		INSERT INTO block_deliveries (event_id, subscription_id) SELECT event.id, wanted.id FROM event, wanted`,
		clientID, eventType, body); err != nil {
		return fmt.Errorf("blocksdk: publish: %w", err)
	}
	return nil
}

// signingSecret is the secret of one subscription. It is derived and not
// stored, so a copy of the database cannot sign events.
func (b *Block) signingSecret(subscription string) string {
	mac := hmac.New(sha256.New, b.secret)
	mac.Write([]byte("webhook:" + subscription))
	return secretPrefix + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func sign(secret, id string, at int64, body []byte) (string, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, secretPrefix))
	if err != nil || len(key) == 0 {
		return "", errors.New("blocksdk: the webhook secret is not one")
	}
	mac := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(mac, "%s.%d.", id, at)
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil)), nil
}

type delivery struct {
	EventID, SubscriptionID, URL string
	Body                         []byte
	Attempts                     int
}

func (b *Block) startDelivery(ctx context.Context) {
	async.Every(ctx, "block-webhooks", time.Second, b.deliverDue, async.RunFirst())
	async.Every(ctx, "block-sweep", time.Hour, b.sweep, async.RunFirst())
}

// deliverDue sends what is due until nothing is. Several copies of a block can
// run it at once: a claimed delivery belongs to its claimer for two minutes,
// and is tried again if the claimer died.
func (b *Block) deliverDue(ctx context.Context) error {
	for ctx.Err() == nil {
		rows, err := b.db.Query(ctx, `WITH due AS (
				SELECT event_id, subscription_id FROM block_deliveries
				WHERE delivered_at IS NULL AND failed_at IS NULL AND next_at <= now()
				ORDER BY next_at LIMIT 20 FOR UPDATE SKIP LOCKED
			), claimed AS (
				UPDATE block_deliveries d SET attempts = attempts + 1, next_at = now() + interval '2 minutes'
				FROM due WHERE d.event_id = due.event_id AND d.subscription_id = due.subscription_id
				RETURNING d.event_id, d.subscription_id, d.attempts
			)
			SELECT c.event_id::text, c.subscription_id::text, s.url, e.body, c.attempts
			FROM claimed c JOIN block_events e ON e.id = c.event_id JOIN block_subscriptions s ON s.id = c.subscription_id`)
		if err != nil {
			return err
		}
		due, err := pgx.CollectRows(rows, pgx.RowToStructByPos[delivery])
		if err != nil {
			slog.Error("webhooks could not be read", "error", err)
			return err
		}
		if len(due) == 0 {
			return nil
		}
		var wg sync.WaitGroup
		for _, d := range due {
			wg.Add(1)
			async.Go("block-webhook", func() {
				defer wg.Done()
				b.deliver(ctx, d)
			})
		}
		wg.Wait()
	}
	return nil
}

func (b *Block) deliver(ctx context.Context, d delivery) {
	result, ok := b.send(ctx, d)
	if !ok && ctx.Err() != nil {
		return // stopping: the claim runs out and another copy takes it
	}
	var err error
	switch {
	case ok:
		_, err = b.db.Exec(ctx, `UPDATE block_deliveries SET delivered_at = now(), last_result = $3
			WHERE event_id = $1 AND subscription_id = $2`, d.EventID, d.SubscriptionID, result)
	case d.Attempts > len(waits):
		slog.Warn("a webhook was given up", "event_id", d.EventID, "subscription_id", d.SubscriptionID, "result", result)
		_, err = b.db.Exec(ctx, `UPDATE block_deliveries SET failed_at = now(), last_result = $3
			WHERE event_id = $1 AND subscription_id = $2`, d.EventID, d.SubscriptionID, result)
	default:
		_, err = b.db.Exec(ctx, `UPDATE block_deliveries SET next_at = now() + make_interval(secs => $4), last_result = $3
			WHERE event_id = $1 AND subscription_id = $2`, d.EventID, d.SubscriptionID, result, waits[d.Attempts-1].Seconds())
	}
	if err != nil {
		slog.Error("a webhook's result was not kept", "event_id", d.EventID, "error", err)
	}
}

// send makes one attempt. What it says of a failure is shown to the
// subscriber, so it is a status or a fixed phrase and never the answer's text.
func (b *Block) send(ctx context.Context, d delivery) (string, bool) {
	at := time.Now().Unix()
	signature, err := sign(b.signingSecret(d.SubscriptionID), d.EventID, at, d.Body)
	if err != nil {
		return "not signed", false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.URL, bytes.NewReader(d.Body))
	if err != nil {
		return "invalid address", false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", b.opts.ID)
	req.Header.Set(headerID, d.EventID)
	req.Header.Set(headerTimestamp, strconv.FormatInt(at, 10))
	req.Header.Set(headerSignature, signature)
	res, err := b.http.Do(req)
	if err != nil {
		// Without the address, which may carry a token of the subscriber's.
		var wrapped *url.Error
		if errors.As(err, &wrapped) {
			err = wrapped.Err
		}
		slog.Info("a webhook did not arrive", "event_id", d.EventID, "subscription_id", d.SubscriptionID, "error", err)
		return "no connection", false
	}
	defer func() { _ = res.Body.Close() }()
	_, _ = io.CopyN(io.Discard, res.Body, 64<<10) // so that the connection can be used again
	return strconv.Itoa(res.StatusCode), res.StatusCode >= 200 && res.StatusCode < 300
}

func (b *Block) sweep(ctx context.Context) error {
	old := time.Now().Add(-keepEvents)
	if _, err := b.db.Exec(ctx, `DELETE FROM block_events WHERE created_at < $1`, old); err != nil {
		return err
	}
	_, err := b.db.Exec(ctx, `DELETE FROM block_received WHERE at < $1`, old)
	return err
}

// VerifyWebhook checks a webhook's signature and age.
func VerifyWebhook(secret string, h http.Header, body []byte, now time.Time) (Event, error) {
	id := h.Get(headerID)
	at, err := strconv.ParseInt(h.Get(headerTimestamp), 10, 64)
	if err != nil || id == "" {
		return Event{}, errors.New("blocksdk: not a webhook")
	}
	if age := now.Sub(time.Unix(at, 0)); age > tolerance || age < -tolerance {
		return Event{}, errors.New("blocksdk: the webhook is too old, or the clocks differ")
	}
	want, err := sign(secret, id, at, body)
	if err != nil {
		return Event{}, err
	}
	// There can be several while the sender changes its secret.
	if !slices.ContainsFunc(strings.Fields(h.Get(headerSignature)), func(got string) bool {
		return hmac.Equal([]byte(got), []byte(want))
	}) {
		return Event{}, errors.New("blocksdk: the webhook's signature is wrong")
	}
	e := Event{ID: id}
	if err := json.Unmarshal(body, &e); err != nil {
		return Event{}, fmt.Errorf("blocksdk: the webhook's body: %w", err)
	}
	return e, nil
}

// Receive takes another block's webhooks. source names that block, and secret
// is the subscription's. handle runs in the transaction that remembers the
// event: one that arrives again after handle succeeded is answered 204 and not
// handled, and one that handle failed is sent again by its block.
func (b *Block) Receive(source, secret string, handle func(ctx context.Context, tx pgx.Tx, e Event) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			Fail(w, http.StatusBadRequest, "INVALID_BODY", "the body could not be read")
			return
		}
		e, err := VerifyWebhook(secret, r.Header, body, time.Now())
		if err != nil {
			slog.WarnContext(r.Context(), "a webhook was refused", "source", source, "reason", err.Error(), "log_type", telemetry.LogTypeSecurity)
			Fail(w, http.StatusUnauthorized, "UNAUTHORIZED", "the signature does not match")
			return
		}
		if err := pgx.BeginFunc(r.Context(), b.db, func(tx pgx.Tx) error {
			tag, err := tx.Exec(r.Context(), `INSERT INTO block_received (source, id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, source, e.ID)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			return handle(r.Context(), tx, e)
		}); err != nil {
			Broken(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// Subscription is where a client wants its events sent.
type Subscription struct {
	ID        string    `json:"id"`
	URL       string    `json:"url"`
	Events    []string  `json:"events"`
	CreatedAt time.Time `json:"created_at"`
}

func webhookURL(raw string) error {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || len(raw) > 2000:
		return errInvalid("url is not an address a webhook can be sent to")
	// Plain http is for a private network that the operator opened.
	case u.Scheme == "https", u.Scheme == "http" && netguard.AllowPrivate():
		return nil
	}
	return errInvalid("url must be https")
}

func (b *Block) webhookRoutes(r chi.Router) {
	r.Get("/webhooks", b.For(PermWebhooks, func(w http.ResponseWriter, r *http.Request, c Client) {
		rows, err := b.db.Query(r.Context(), `SELECT id::text, url, events, created_at FROM block_subscriptions
			WHERE client_id = $1 ORDER BY created_at`, c.ID)
		if err != nil {
			Broken(w, r, err)
			return
		}
		all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Subscription])
		if err != nil {
			Broken(w, r, err)
			return
		}
		Answer(w, http.StatusOK, map[string]any{"webhooks": all})
	}))
	r.Post("/webhooks", b.For(PermWebhooks, b.subscribe))
	r.Delete("/webhooks/{id}", b.For(PermWebhooks, func(w http.ResponseWriter, r *http.Request, c Client) {
		id, found := chi.URLParam(r, "id"), false
		if err := pgx.BeginFunc(r.Context(), b.db, func(tx pgx.Tx) error {
			tag, err := tx.Exec(r.Context(), `DELETE FROM block_subscriptions WHERE id::text = $1 AND client_id = $2`, id, c.ID)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			found = true
			return Audit(r.Context(), tx, Entry{Actor: c.Actor(), Action: "webhook.remove", Target: "webhook:" + id})
		}); err != nil {
			Broken(w, r, err)
			return
		}
		if !found {
			Fail(w, http.StatusNotFound, "NOT_FOUND", "no such webhook")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	r.Get("/webhooks/{id}/deliveries", b.For(PermWebhooks, b.deliveries))
	r.Post("/webhooks/{id}/retry", b.For(PermWebhooks, func(w http.ResponseWriter, r *http.Request, c Client) {
		tag, err := b.db.Exec(r.Context(), `UPDATE block_deliveries d SET failed_at = NULL, attempts = 0, next_at = now()
			FROM block_subscriptions s
			WHERE s.id = d.subscription_id AND s.id::text = $1 AND s.client_id = $2 AND d.failed_at IS NOT NULL`,
			chi.URLParam(r, "id"), c.ID)
		if err != nil {
			Broken(w, r, err)
			return
		}
		Answer(w, http.StatusAccepted, map[string]any{"retried": tag.RowsAffected()})
	}))
}

func (b *Block) subscribe(w http.ResponseWriter, r *http.Request, c Client) {
	var body struct {
		URL    string   `json:"url"`
		Events []string `json:"events"`
	}
	if !Read(w, r, &body) {
		return
	}
	err := webhookURL(body.URL)
	if len(body.Events) == 0 && err == nil {
		err = errInvalid("events needs at least one of: " + strings.Join(b.opts.Events, ", "))
	}
	for _, e := range body.Events {
		if err == nil && !slices.Contains(b.opts.Events, e) {
			err = errInvalid(fmt.Sprintf("no event %q; there are: %s", e, strings.Join(b.opts.Events, ", ")))
		}
	}
	if err != nil {
		Fail(w, http.StatusBadRequest, "INVALID_WEBHOOK", err.Error())
		return
	}
	var s Subscription
	if err := pgx.BeginFunc(r.Context(), b.db, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `INSERT INTO block_subscriptions (client_id, url, events) VALUES ($1, $2, $3)
			RETURNING id::text, url, events, created_at`, c.ID, body.URL, body.Events)
		if err != nil {
			return err
		}
		if s, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Subscription]); err != nil {
			return err
		}
		return Audit(r.Context(), tx, Entry{Actor: c.Actor(), Action: "webhook.add", Target: "webhook:" + s.ID, Detail: map[string]any{"events": s.Events}})
	}); err != nil {
		Broken(w, r, err)
		return
	}
	Answer(w, http.StatusCreated, struct {
		Subscription
		Secret string `json:"secret"`
	}{s, b.signingSecret(s.ID)})
}

func (b *Block) deliveries(w http.ResponseWriter, r *http.Request, c Client) {
	type row struct {
		EventID     string     `json:"event_id"`
		Type        string     `json:"type"`
		CreatedAt   time.Time  `json:"created_at"`
		Attempts    int        `json:"attempts"`
		LastResult  string     `json:"last_result"`
		DeliveredAt *time.Time `json:"delivered_at"`
		FailedAt    *time.Time `json:"failed_at"`
	}
	rows, err := b.db.Query(r.Context(), `SELECT e.id::text, e.type, e.created_at, d.attempts, d.last_result, d.delivered_at, d.failed_at
		FROM block_deliveries d JOIN block_events e ON e.id = d.event_id JOIN block_subscriptions s ON s.id = d.subscription_id
		WHERE s.id::text = $1 AND s.client_id = $2 ORDER BY e.created_at DESC LIMIT 100`, chi.URLParam(r, "id"), c.ID)
	if err != nil {
		Broken(w, r, err)
		return
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		Broken(w, r, err)
		return
	}
	Answer(w, http.StatusOK, map[string]any{"deliveries": all})
}
