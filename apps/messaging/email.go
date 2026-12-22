package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
)

// email sends through a mail relay (SMTP).
type email struct {
	host, port, user, password string
	implicitTLS                bool // smtps; otherwise STARTTLS
	plain                      bool // ?tls=off, for a relay on the same machine
	from                       mail.Address
}

func plainAddress(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	a, err := mail.ParseAddress(raw)
	if err != nil || a.Address != raw || len(raw) > 320 || strings.ContainsAny(raw, "\r\n") {
		return "", errInvalid("not an email address")
	}
	return raw, nil
}

func (e *email) check(r recipient) (recipient, error) {
	var err error
	if r.Address, err = plainAddress(r.Address); err != nil {
		return r, err
	}
	for _, list := range [][]string{r.CC, r.BCC} {
		for i := range list {
			if list[i], err = plainAddress(list[i]); err != nil {
				return r, err
			}
		}
	}
	return r, nil
}

func (e *email) send(ctx context.Context, l letter) error {
	client, err := e.connect(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()
	if err := client.Mail(e.from.Address); err != nil {
		return refused(err, errMessage)
	}
	if err := client.Rcpt(l.To.Address); err != nil {
		return refused(err, errRecipient)
	}
	// A copy that is refused does not keep the message from its recipient.
	for _, address := range append(append([]string{}, l.To.CC...), l.To.BCC...) {
		if err := client.Rcpt(address); err != nil && !errors.Is(refused(err, errRecipient), errRecipient) {
			return err
		}
	}
	w, err := client.Data()
	if err != nil {
		return refused(err, errMessage)
	}
	if _, err := w.Write(e.compose(l, time.Now())); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return refused(err, errMessage)
	}
	_ = client.Quit() // the relay has the message, whatever it answers to this
	return nil
}

// refused is final when err is a permanent reply (5xx), and err otherwise.
func refused(err, final error) error {
	var reply *textproto.Error
	if errors.As(err, &reply) && reply.Code >= 500 {
		return fmt.Errorf("%w: %d", final, reply.Code) // the text may repeat the address
	}
	return err
}

func (e *email) connect(ctx context.Context) (*smtp.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(e.host, e.port))
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(time.Minute)) // for the whole conversation
	if e.implicitTLS {
		conn = tls.Client(conn, blocksdk.TLSConfig(e.host))
	}
	client, err := smtp.NewClient(conn, e.host)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if !e.implicitTLS && !e.plain {
		// Without it the message would travel in the clear, so it does not travel.
		if err := client.StartTLS(blocksdk.TLSConfig(e.host)); err != nil {
			_ = client.Close()
			return nil, fmt.Errorf("the mail relay does not encrypt: %w", err)
		}
	}
	if e.user != "" {
		if err := client.Auth(smtp.PlainAuth("", e.user, e.password, e.host)); err != nil {
			_ = client.Close()
			return nil, fmt.Errorf("the mail relay refused the sign-in: %w", err)
		}
	}
	return client, nil
}

// compose writes the message. Its Message-ID is the same in every attempt, so
// that a mailbox which got it twice can tell. BCC is in no header.
func (e *email) compose(l letter, now time.Time) []byte {
	var out bytes.Buffer
	header := func(name, value string) { fmt.Fprintf(&out, "%s: %s\r\n", name, value) }
	from := e.from
	if l.Sender.Name != "" {
		from.Name = l.Sender.Name
	}
	header("From", from.String())
	header("To", (&mail.Address{Name: l.To.Name, Address: l.To.Address}).String())
	if len(l.To.CC) > 0 {
		header("Cc", strings.Join(l.To.CC, ", "))
	}
	if l.Sender.ReplyTo != "" {
		header("Reply-To", l.Sender.ReplyTo)
	}
	header("Subject", mime.BEncoding.Encode("utf-8", l.Content.Title))
	header("Date", now.UTC().Format(time.RFC1123Z))
	header("Message-ID", "<"+l.ID+"@"+e.from.Address[strings.LastIndex(e.from.Address, "@")+1:]+">")
	header("Auto-Submitted", "auto-generated")
	header("MIME-Version", "1.0")
	header("Content-Type", "text/plain; charset=utf-8")
	header("Content-Transfer-Encoding", "quoted-printable")
	out.WriteString("\r\n")
	body := quotedprintable.NewWriter(&out)
	_, _ = body.Write([]byte(l.Content.Body))
	_ = body.Close()
	return out.Bytes()
}
