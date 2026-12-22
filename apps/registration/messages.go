package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk/blockapi"
	"github.com/jackc/pgx/v5"
)

// message is something that an applicant and an office wrote to each other.
type message struct {
	ID            string     `json:"id"`
	FromApplicant bool       `json:"fromApplicant"`
	Author        string     `json:"author"`
	Text          string     `json:"text"`
	CreatedAt     time.Time  `json:"createdAt"`
	ReadAt        *time.Time `json:"readAt"`
}

type messageBody struct {
	Author string `json:"author"`
	Text   string `json:"text"`
}

func (g *registration) messages(ctx context.Context, application string) ([]message, error) {
	rows, err := g.DB().Query(ctx, `SELECT id, from_applicant, body, created_at, read_at FROM messages WHERE application_id = $1 ORDER BY created_at`, application)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (message, error) {
		var m message
		var sealed []byte
		if err := row.Scan(&m.ID, &m.FromApplicant, &sealed, &m.CreatedAt, &m.ReadAt); err != nil {
			return m, err
		}
		var b messageBody
		err := g.Unseal(sealed, "message:"+m.ID, &b)
		m.Author, m.Text = b.Author, b.Text
		return m, err
	})
}

// readBy notes that one side has seen what the other wrote.
func (g *registration) readBy(ctx context.Context, application string, applicant bool) error {
	_, err := g.DB().Exec(ctx, `UPDATE messages SET read_at = now() WHERE application_id = $1 AND from_applicant <> $2 AND read_at IS NULL`, application, applicant)
	return err
}

// write adds a message. One to the applicant also goes out as a notice, which
// says only that there is one.
func (g *registration) write(ctx context.Context, tx pgx.Tx, a *application, fromApplicant bool, author, text string, by who) error {
	if text = strings.TrimSpace(text); text == "" || len(text) > 10_000 {
		return invalid("a message has a text, of at most 10,000 bytes")
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO messages (application_id, from_applicant, body) VALUES ($1, $2, '') RETURNING id`, a.ID, fromApplicant).Scan(&id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE messages SET body = $2 WHERE id = $1`, id, g.Seal(encode(messageBody{author, text}), "message:"+id)); err != nil {
		return err
	}
	if err := g.note(ctx, tx, by, &a.ID, a.service.Key, "message", map[string]any{"message": id, "fromApplicant": fromApplicant}); err != nil {
		return err
	}
	if a.Trial {
		return nil
	}
	data := map[string]any{"message": id, "application": a.ID, "service": a.service.Key, "fromApplicant": fromApplicant}
	if fromApplicant {
		return g.Broadcast(ctx, tx, permProcess, eventMessage, data)
	}
	if client, is := strings.CutPrefix(a.Client, "client:"); is {
		if err := g.Publish(ctx, tx, client, eventMessage, data); err != nil {
			return err
		}
	}
	return g.notice(ctx, tx, a, "message")
}

// mayWrite is whether one side may write now: who begins is set in the service,
// and whoever was written to may answer.
func (g *registration) mayWrite(ctx context.Context, a *application, applicant bool) (bool, error) {
	if a.State == stateDraft {
		return false, nil
	}
	if applicant && a.service.Messages.Applicant || !applicant && a.service.Messages.Operator {
		return true, nil
	}
	var written bool
	err := g.DB().QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM messages WHERE application_id = $1 AND from_applicant <> $2)`, a.ID, applicant).Scan(&written)
	return written, err
}

// ---- Notices ----

var notices = map[string]map[string][2]string{
	"mn": {
		stateSentBack: {"Өргөдөл засвар хүлээж байна", "Таны {number} дугаартай өргөдлийг ({service}) засуулахаар буцаалаа."},
		statePayment:  {"Төлбөр төлнө үү", "Таны {number} дугаартай өргөдөл ({service}) төлбөр хүлээж байна."},
		stateApproved: {"Өргөдөл шийдэгдлээ", "Таны {number} дугаартай өргөдлийг ({service}) зөвшөөрлөө."},
		stateRejected: {"Өргөдөл шийдэгдлээ", "Таны {number} дугаартай өргөдлийг ({service}) зөвшөөрсөнгүй."},
		"message":     {"Шинэ мессеж", "Таны {number} дугаартай өргөдөлд ({service}) шинэ мессеж ирлээ."},
	},
	"en": {
		stateSentBack: {"Your application needs a correction", "Your application {number} ({service}) was sent back to you to correct."},
		statePayment:  {"There is something to pay", "Your application {number} ({service}) is waiting for a payment."},
		stateApproved: {"Your application was decided", "Your application {number} ({service}) was approved."},
		stateRejected: {"Your application was decided", "Your application {number} ({service}) was not approved."},
		"message":     {"A new message", "There is a new message about your application {number} ({service})."},
	},
}

// notice queues word to the applicant, if there is a way to send it. What it
// says has nothing of the application but its number and the service.
func (g *registration) notice(ctx context.Context, tx pgx.Tx, a *application, about string) error {
	set, err := g.settings(ctx, tx)
	if err != nil || set.Notify == nil {
		return err
	}
	to := a.contact(set.Notify.Channel)
	if to == "" {
		return nil
	}
	lang := a.service.languages()[0]
	texts := notices[lang]
	if texts == nil {
		texts = notices["en"]
	}
	number := ""
	if a.Number != nil {
		number = *a.Number
	}
	put := strings.NewReplacer("{number}", number, "{service}", a.service.title(a.service.Name))
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO notices (application_id, body) VALUES ($1, '') RETURNING id`, a.ID).Scan(&id); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE notices SET body = $2 WHERE id = $1`, id, g.Seal(encode([]string{to, put.Replace(texts[about][0]), put.Replace(texts[about][1])}), "notice:"+id))
	return err
}

// contact is where to write to the applicant: the first such field that they
// filled in, or what the sign-in says.
func (a *application) contact(channel string) string {
	kind, claim := "email", "email"
	if channel == "sms" {
		kind, claim = "phone", "phone_number"
	}
	found := ""
	for _, c := range a.service.Screens {
		each(c.Elements, func(e *Element) {
			if v, _ := a.Values[e.ID].(string); found == "" && e.Type == kind {
				found = strings.TrimSpace(v)
			}
		})
	}
	if found == "" {
		found, _ = a.Claims[claim].(string)
	}
	return found
}

// sendNotices hands them to the Messaging block, which sees to the rest.
func (g *registration) sendNotices(ctx context.Context) error {
	set, err := g.settings(ctx, g.DB())
	if err != nil || set.Notify == nil {
		return err
	}
	for range 50 {
		var id string
		var sealed []byte
		var attempts int
		err := g.DB().QueryRow(ctx, `UPDATE notices SET attempts = attempts + 1, next_at = now() + interval '2 minutes' * (attempts + 1)
			WHERE id = (SELECT id FROM notices WHERE next_at <= now() ORDER BY next_at LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING id, body, attempts`).Scan(&id, &sealed, &attempts)
		if none(err) {
			return nil
		}
		if err != nil {
			return err
		}
		plain, err := g.Open(sealed, "notice:"+id)
		if err != nil {
			return err
		}
		var parts []string
		if err := json.Unmarshal(plain, &parts); err != nil || len(parts) != 3 {
			return errors.New("a notice is damaged")
		}
		_, _, err = g.Do(ctx, blockapi.Call{Connection: set.Notify.Connection, Method: "POST", Path: "/v1/messages", HasBody: true, Timeout: 20 * time.Second, ID: id,
			Body: map[string]any{"transaction_id": id, "channel": set.Notify.Channel, "content": map[string]any{"title": parts[1], "body": parts[2]}, "recipients": []any{map[string]any{"address": parts[0]}}}})
		var failed blockapi.CallError
		if err != nil && !errors.As(err, &failed) {
			return err
		}
		if err == nil || attempts >= 10 {
			if _, err := g.DB().Exec(ctx, `DELETE FROM notices WHERE id = $1`, id); err != nil {
				return err
			}
		}
	}
	return nil
}
