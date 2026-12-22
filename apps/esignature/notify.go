package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
)

// contact is where a person is told what came of a signature.
type contact struct {
	Channel  string `json:"channel"`
	Address  string `json:"address"`
	Language string `json:"language,omitempty"`
}

// reachable checks where somebody wants to be told, and answers the request when
// it cannot be done.
func (e *esignature) reachable(w http.ResponseWriter, c *contact) bool {
	switch {
	case c == nil:
		return true
	case !e.messaging.set():
		blocksdk.Fail(w, http.StatusUnprocessableEntity, "NO_MESSAGING", "this block was not given a Messaging block, so nobody can be notified: leave notify out")
		return false
	case c.Channel != "email" && c.Channel != "sms" || c.Address == "" || len(c.Address) > 320 || c.Language != "" && texts[c.Language] == nil:
		invalid(w, "notify has a channel (email or sms), an address, and maybe a language (mn or en)")
		return false
	}
	return true
}

type notice struct {
	To     contact `json:"to"`
	Client string  `json:"client"`
	Title  string  `json:"title"`
	Kind   string  `json:"kind"`
	Status string  `json:"status"`
}

// notify leaves word for the person, at the address of the request or the one
// they registered.
func (e *esignature) notify(ctx context.Context, tx pgx.Tx, q *request, status string) error {
	to := q.order.Contact
	if to == nil && e.messaging.set() {
		var person string
		var sealed []byte
		err := tx.QueryRow(ctx, `SELECT id::text, contact_sealed FROM people WHERE national_print = $1 AND contact_sealed IS NOT NULL`, e.print(q.order.Individual)).Scan(&person, &sealed)
		if err == nil {
			to = &contact{}
			err = e.openJSON(sealed, "contact:"+person, to)
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	if to == nil {
		return nil
	}
	sealed, err := e.sealJSON(notice{*to, q.clientName, q.order.Title, q.kind, status}, "notice")
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO notices (sealed) VALUES ($1)`, sealed)
	}
	return err
}

func (n notice) message() (title, body string) {
	t := texts[first(n.To.Language, "mn")]
	about := n.Client
	if n.Title != "" {
		about += ": " + n.Title
	}
	key := "said-" + n.Status
	if n.Kind == kindCertificate {
		key = "certificate-" + map[bool]string{true: "signed", false: "failed"}[n.Status == "signed"]
	}
	return t["subject"], about + "\n" + t[key]
}

// sendNotices gives the Messaging block what is waiting. It takes the same
// notice twice for one, by its id.
func (e *esignature) sendNotices(ctx context.Context) error {
	if !e.messaging.set() {
		return nil
	}
	rows, err := e.DB().Query(ctx, `UPDATE notices SET tries = tries + 1, next_at = now() + make_interval(secs => least(600, 5 * 2 ^ least(tries, 10))) WHERE id IN (
			SELECT id FROM notices WHERE next_at <= now() ORDER BY next_at LIMIT 20 FOR UPDATE SKIP LOCKED)
		RETURNING id::text, sealed, created_at`)
	if err != nil {
		return err
	}
	type waitingNotice struct {
		ID      string
		Sealed  []byte
		Created time.Time
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[waitingNotice])
	if err != nil {
		return err
	}
	for _, n := range all {
		var what notice
		if err := e.openJSON(n.Sealed, "notice", &what); err != nil {
			return err
		}
		title, text := what.message()
		content := map[string]string{"body": text}
		if what.To.Channel == "email" {
			content["title"] = title
		}
		body, err := json.Marshal(map[string]any{"transaction_id": "esignature-" + n.ID, "channel": what.To.Channel, "type": "regular", "content": content,
			"recipients": []map[string]string{{"address": what.To.Address}}})
		if err != nil {
			return err
		}
		status, err := e.messaging.call(ctx, "/v1/messages", "application/json", string(body), nil)
		done := err == nil && status < 300
		// What the Messaging block does not take now it will not take later.
		final := err == nil && (status == http.StatusBadRequest || status == http.StatusConflict || status == http.StatusUnprocessableEntity)
		if !done {
			slog.ErrorContext(ctx, "a notice about a signature was not sent", "status", status, "error", err, "given_up", final)
		}
		if done || final || time.Since(n.Created) > 24*time.Hour {
			if _, err := e.DB().Exec(ctx, `DELETE FROM notices WHERE id = $1`, n.ID); err != nil {
				return err
			}
		}
	}
	return nil
}
