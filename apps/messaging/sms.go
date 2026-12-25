package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// sms sends through the Gerege API Gateway: POST with X-API-Key and
// {"phone_numbers": [...], "message_value": "...", "sms_type": 1}. A 200 says for
// each number whether the operator took it.
type sms struct {
	url, key string
	client   *http.Client
}

func newSMS(url, key string) *sms {
	return &sms{url: url, key: key, client: &http.Client{Timeout: 15 * time.Second,
		// Following would take the key and the message to a host nobody set.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// A Mongolian mobile number, with or without the country's code.
var mobile = regexp.MustCompile(`^(?:\+?976)?([6-9]\d{7})$`)

func (s *sms) check(r recipient) (recipient, error) {
	found := mobile.FindStringSubmatch(strings.NewReplacer(" ", "", "-", "").Replace(r.Address))
	if found == nil {
		return r, errInvalid("not a Mongolian mobile number")
	}
	if len(r.CC)+len(r.BCC) > 0 {
		return r, errInvalid("an SMS has no copies")
	}
	r.Address = found[1]
	return r, nil
}

func (s *sms) send(ctx context.Context, l letter) error {
	text := l.Content.Body
	if l.Content.Title != "" {
		text = l.Content.Title + "\n" + text
	}
	body, err := json.Marshal(map[string]any{"phone_numbers": []string{l.To.Address}, "message_value": text, "sms_type": 1})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", s.key)
	res, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	switch {
	case res.StatusCode >= 500, res.StatusCode == http.StatusTooManyRequests,
		// The key and the address are ours to put right, and the message waits for that.
		res.StatusCode == http.StatusUnauthorized, res.StatusCode == http.StatusForbidden,
		res.StatusCode >= 300 && res.StatusCode < 400:
		return fmt.Errorf("the SMS gateway answered %d", res.StatusCode)
	case res.StatusCode >= 400:
		return fmt.Errorf("%w: %d", errMessage, res.StatusCode)
	}
	var reply struct {
		Result struct {
			Items []struct {
				IsSent int `json:"is_sent"`
			} `json:"items"`
		} `json:"result"`
	}
	// An answer it cannot read counts as sent: asking again would send twice.
	_ = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&reply)
	for _, item := range reply.Result.Items {
		if item.IsSent != 1 {
			return errRecipient
		}
	}
	return nil
}
