/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/credentials"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
)

// ErrNoSender is a send on a deployment whose gateway sender
// (gerege.email_sender_id) is not set. The gateway refuses a message without
// one, so it is refused here, with a sentence an operator can act on.
var ErrNoSender = errors.New("GEREGE_EMAIL_SENDER_ID is not set, so mail cannot be sent through the Gerege API Gateway")

// Email is one message for the gateway's POST /email/send.
type Email struct {
	To      []string
	Subject string
	// Body is plain text unless HTML is set. The gateway's body is HTML, so
	// plain text is escaped and its line breaks kept (<br>) on the way out.
	Body string
	HTML bool
	// Attachments ride along (a scheduled report's export).
	Attachments []Attachment
}

// Attachment is one file attached to an Email.
type Attachment struct {
	Name string
	Data []byte
}

// senderID is the gateway's sender the platform's mail goes out as, read on
// every send so an operator can set it from /admin without a restart.
func senderID() (int, error) {
	raw := strings.TrimSpace(credentials.Get(credentials.GeregeEmailSenderID))
	if raw == "" {
		return 0, ErrNoSender
	}
	id, err := strconv.Atoi(raw)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("GEREGE_EMAIL_SENDER_ID must be a positive whole number, not %q", raw)
	}
	return id, nil
}

// CanSend reports whether mail can go out: a key and a sender.
func (c *Client) CanSend() bool {
	_, err := senderID()
	return c.Configured() && err == nil
}

// SendEmail sends one message through the gateway.
//
// The gateway answers {"status": "...", "message": "..."}; anything but a 2xx
// with a status other than "error" is a refusal and is returned with its words.
func (c *Client) SendEmail(ctx context.Context, msg Email) error {
	if !c.Configured() {
		return ErrNotConfigured
	}
	sender, err := senderID()
	if err != nil {
		return err
	}
	if len(msg.To) == 0 {
		return errors.New("an e-mail needs at least one recipient")
	}
	request := map[string]any{
		"sender_id": sender,
		"to":        msg.To,
		"subject":   msg.Subject,
		"body":      htmlBody(msg),
	}
	if len(msg.Attachments) > 0 {
		files := make([]map[string]string, len(msg.Attachments))
		for i, a := range msg.Attachments {
			files[i] = map[string]string{"name": a.Name, "data": base64.StdEncoding.EncodeToString(a.Data)}
		}
		request["files"] = files
	}
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	return telemetry.ObserveExternal(ctx, telemetry.SystemGeregeAPI, "send_email",
		func(ctx context.Context) error { return c.postEmail(ctx, body) })
}

// postEmail is the gateway call itself, apart from SendEmail so that what is
// timed is the gateway and not a message refused before it was sent.
func (c *Client) postEmail(ctx context.Context, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/email/send", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("X-API-Key", strings.TrimSpace(c.token()))
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("the Gerege API Gateway could not be reached: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))

	var answer struct {
		Status  string `json:"status"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(payload, &answer)
	if resp.StatusCode/100 != 2 || strings.EqualFold(answer.Status, "error") {
		if answer.Message != "" {
			return fmt.Errorf("the gateway did not send the e-mail (%d): %s", resp.StatusCode, answer.Message)
		}
		return fmt.Errorf("the gateway did not send the e-mail (%d)", resp.StatusCode)
	}
	return nil
}

// htmlBody is the message as the gateway's HTML body.
func htmlBody(msg Email) string {
	if msg.HTML {
		return msg.Body
	}
	return strings.ReplaceAll(html.EscapeString(msg.Body), "\n", "<br>\n")
}
