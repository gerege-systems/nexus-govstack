package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
)

// The API of GovStack's Messaging specification (api/swagger.yaml), as its own
// tests call it. The two do not agree everywhere: the document names the
// headers apiKey and requestUid, the tests send api_key and requestUID. Both
// are taken. A request that is not right is answered 405, which is what both
// say, though it is not what 405 means.

// govstack lets through a request whose key is in GovStack's header.
func (m *messaging) govstack(permission string, next func(http.ResponseWriter, *http.Request, blocksdk.Client)) http.HandlerFunc {
	inside := m.For(permission, next)
	return func(w http.ResponseWriter, r *http.Request) {
		key := first(r.Header.Get("api_key"), r.Header.Get("apiKey"))
		if key == "" {
			invalidInput(w, "the header api_key is needed")
			return
		}
		r.Header.Set("Authorization", "Bearer "+key)
		inside(w, r)
	}
}

func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func invalidInput(w http.ResponseWriter, message string) {
	blocksdk.Fail(w, http.StatusMethodNotAllowed, "INVALID_INPUT", message)
}

// requestUID and requestUid are one header to HTTP, where case means nothing.
func requestUID(r *http.Request) string { return r.Header.Get("requestUID") }

type govRecipient struct {
	Email    string `json:"email"`
	EmailCC  string `json:"emailCC"`
	EmailBCC string `json:"emailBCC"`
	Name     string `json:"name"`
	// Batch is a JSON array of {"recipientInfo": {…}} in base64.
	Batch string `json:"batchEmailAsBase64"`
}

func (g govRecipient) recipient() recipient {
	r := recipient{Address: g.Email, Name: g.Name}
	if g.EmailCC != "" {
		r.CC = []string{g.EmailCC}
	}
	if g.EmailBCC != "" {
		r.BCC = []string{g.EmailBCC}
	}
	return r
}

// sendEmail is both /send/email/single and /send/email/batch. Each takes
// either form of recipientInfo, because GovStack's tests send both to both.
func (m *messaging) sendEmail(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	// callback in the body is where replies go in GovStack's drawing. Here a
	// client subscribes to message.reply instead (docs/BLOCKS.md), signed and
	// retried, so the address is not called.
	var body struct {
		Sender struct {
			Organisation string `json:"organisationName"`
			Email        string `json:"email"`
			ReplyTo      string `json:"replyTo"`
			Name         string `json:"name"`
		} `json:"senderInfo"`
		Recipient govRecipient `json:"recipientInfo"`
		Content   struct {
			Encoding string `json:"encoding"`
			Title    string `json:"title"`
			Content  string `json:"content"`
		} `json:"emailContent"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		invalidInput(w, "the body is not the JSON this address takes")
		return
	}
	if e := body.Content.Encoding; e != "" && !strings.EqualFold(e, "UTF-8") {
		invalidInput(w, "only UTF-8 is taken")
		return
	}
	o := order{Channel: "email",
		Sender:  sender{Name: first(body.Sender.Name, body.Sender.Organisation), ReplyTo: first(body.Sender.ReplyTo, body.Sender.Email)},
		Content: content{Title: body.Content.Title, Body: body.Content.Content}}
	if body.Recipient.Batch == "" {
		o.Recipients = []recipient{body.Recipient.recipient()}
	} else {
		var batch []struct {
			Recipient govRecipient `json:"recipientInfo"`
		}
		raw, err := base64.StdEncoding.DecodeString(body.Recipient.Batch)
		if err != nil || json.Unmarshal(raw, &batch) != nil {
			invalidInput(w, "batchEmailAsBase64 is not a JSON list of recipients in base64")
			return
		}
		for _, one := range batch {
			o.Recipients = append(o.Recipients, one.Recipient.recipient())
		}
	}
	id, _, err := m.accept(r.Context(), c, o)
	if !accepted(w, r, err, http.StatusMethodNotAllowed) {
		return
	}
	blocksdk.Answer(w, http.StatusOK, map[string]string{
		"response": `Request successfully accepted. Use "requestUID" to track its status.`, "requestUID": id, "requestUid": id})
}

// emailStatus answers with the numbers of the states asked for, each under the
// name it was asked by.
func (m *messaging) emailStatus(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	uid, query := requestUID(r), r.URL.Query()
	names := strings.Split(strings.Join(append(query["status[]"], query["status"]...), ","), ",")
	if uid == "" || strings.Join(names, "") == "" {
		invalidInput(w, "the header requestUID and at least one status are needed")
		return
	}
	s, found, err := m.status(r.Context(), c, uid)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	if !found {
		blocksdk.Fail(w, http.StatusNotFound, "NOT_FOUND", "no such request")
		return
	}
	counts := map[string]int{"scheduled": s.Scheduled, "processing": s.Processing, "deferred": s.Deferred,
		"bounced": s.Bounced, "notsent": s.NotSent, "delivered": s.Delivered}
	out := map[string]int{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		n, known := counts[strings.ToLower(strings.NewReplacer("_", "", " ", "").Replace(name))]
		if !known {
			invalidInput(w, "status is one of scheduled, processing, deferred, bounced, not_sent and delivered")
			return
		}
		out[name] = n
	}
	blocksdk.Answer(w, http.StatusOK, out)
}

// emailReply takes a person's reply to a message, from the system that reads
// the mailbox, and passes it to the client that sent the message.
func (m *messaging) emailReply(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	var body struct {
		Meta    string `json:"meta"`
		Content string `json:"content"`
	}
	uid := requestUID(r)
	if json.NewDecoder(r.Body).Decode(&body) != nil || uid == "" || body.Content == "" {
		invalidInput(w, "the header requestUID and a body with content are needed")
		return
	}
	if _, err := base64.StdEncoding.DecodeString(body.Content); err != nil {
		invalidInput(w, "content is in base64")
		return
	}
	errUnknown := errors.New("no such request")
	err := pgx.BeginFunc(r.Context(), m.DB(), func(tx pgx.Tx) error {
		var transaction string
		err := tx.QueryRow(r.Context(), `SELECT transaction_id FROM requests WHERE id::text = $1 AND client_id = $2`, uid, c.ID).Scan(&transaction)
		if errors.Is(err, pgx.ErrNoRows) {
			return errUnknown
		}
		if err != nil {
			return err
		}
		if err := blocksdk.Audit(r.Context(), tx, blocksdk.Entry{Actor: c.Actor(), Action: "message.reply", Target: "request:" + uid}); err != nil {
			return err
		}
		return m.Publish(r.Context(), tx, c.ID, eventReply, map[string]string{"id": uid, "transaction_id": transaction, "meta": body.Meta, "content": body.Content})
	})
	switch {
	case errors.Is(err, errUnknown):
		blocksdk.Fail(w, http.StatusNotFound, "NOT_FOUND", "no such request")
	case err != nil:
		blocksdk.Broken(w, r, err)
	default:
		blocksdk.Answer(w, http.StatusOK, map[string]string{"response": "Request successfully accepted"})
	}
}
