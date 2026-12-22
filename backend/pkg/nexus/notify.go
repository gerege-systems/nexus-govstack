/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Telling a person something happened.
//
// Not PersonFeed. A feed item is the state of one request and is rewritten as
// the request moves; a notification is a message — "the contract is waiting
// for your signature", "the registry answered" — that arrives once, is read and
// stays read. The bell in the workspace header lists them, and when this
// deployment has a mail relay and the person a verified address they have not
// muted this kind for, it is also mailed to them once.
//
// # Idempotent by construction
//
// (UserID, App, Key) identifies the message. The second call with the same
// three is a no-op that returns nil — not an update, and not a second mail —
// so a module can call Notify from a retried job, from both replicas, or every
// time a nightly check finds the same expiring lease, and the person hears
// about it once. Choose the key so that it names the event: "lease-42-expires-
// 2026-11", not a random id.
type Notifier interface {
	Notify(ctx context.Context, n Notification) error
}

// Notification is one message to one person.
type Notification struct {
	// UserID is the person's account on this deployment.
	UserID string
	// App is the sending module's id. With Key it is the idempotency key: two
	// modules cannot collide on a key neither of them knows the other uses.
	App string
	// Key names the event. Required.
	Key string
	// Kind is the module's own word for what sort of message this is
	// ("lease.expiring"). It is what a person mutes e-mail by, so one kind per
	// thing somebody might want to stop hearing about.
	Kind string
	// Title and Body are by locale, and "mn" is required: it is what a person
	// whose language is missing is shown.
	Title map[string]string
	Body  map[string]string
	// Link is where clicking the message goes: a path on this site
	// ("/apps/lease/42"), never an address somewhere else. Optional.
	Link string
	// SendEmail mails the message as well as ringing the bell — to a person
	// whose address is proven and who has not turned this Kind's mail off.
	// Without it the message is the bell's only (migration 00171): a module
	// says which of its messages are news worth a mailbox, rather than every
	// signal of the work — a check that runs every few minutes — going there.
	SendEmail bool
}

// The limits Validate holds. Exported as numbers nowhere: they are the
// database's CHECKs too (migration 00149), and a module that hits one has a
// message that is not a notification any more.
const (
	notificationTitleMax = 200
	notificationBodyMax  = 2000
	notificationKeyMax   = 200
	notificationLinkMax  = 2048
)

var notificationKind = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ErrNotificationInvalid wraps every refusal Validate gives.
var ErrNotificationInvalid = errors.New("nexus: invalid notification")

// Validate reports what is wrong with n, before anything is stored.
func (n Notification) Validate() error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrNotificationInvalid, fmt.Sprintf(format, args...))
	}
	if strings.TrimSpace(n.UserID) == "" {
		return fail("UserID is required")
	}
	if !notificationKind.MatchString(n.App) {
		return fail("App must be a module id")
	}
	if n.Key == "" || len(n.Key) > notificationKeyMax {
		return fail("Key is required and at most %d bytes", notificationKeyMax)
	}
	if !notificationKind.MatchString(n.Kind) {
		return fail("Kind must be lower-case letters, digits, '.', '_' or '-', at most 64")
	}
	for field, texts := range map[string]map[string]string{"Title": n.Title, "Body": n.Body} {
		limit := notificationTitleMax
		if field == "Body" {
			limit = notificationBodyMax
		}
		if strings.TrimSpace(texts["mn"]) == "" {
			return fail("%s needs an \"mn\" text", field)
		}
		for locale, text := range texts {
			if !slices.Contains(SupportedLocales, locale) {
				return fail("%s has a text in %q, which is not a supported locale", field, locale)
			}
			if utf8.RuneCountInString(text) > limit {
				return fail("%s in %q is longer than %d characters", field, locale, limit)
			}
		}
	}
	if err := ValidateNotificationLink(n.Link); err != nil {
		return fail("%v", err)
	}
	return nil
}

// ValidateNotificationLink accepts "" or a path on this site.
//
// The rule is the open-redirect rule, because that is what a link in a
// notification is: a module chooses it, and a person clicks it trusting that it
// came from here. "//evil.mn" and "/\evil.mn" are paths to a reader of this
// function and hosts to a browser, so both are refused, as is anything a
// browser would strip and then read differently.
func ValidateNotificationLink(link string) error {
	if link == "" {
		return nil
	}
	if len(link) > notificationLinkMax {
		return fmt.Errorf("link is longer than %d bytes", notificationLinkMax)
	}
	if !strings.HasPrefix(link, "/") || strings.HasPrefix(link, "//") || strings.HasPrefix(link, "/\\") {
		return errors.New("link must be a path on this site, starting with a single /")
	}
	for _, r := range link {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '\\' {
			return errors.New("link must not contain spaces, control characters or backslashes")
		}
	}
	parsed, err := url.Parse(link)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" || parsed.User != nil {
		return errors.New("link must be a path on this site")
	}
	return nil
}

// KindAsk marks a notification that asks something of the person — to sign,
// to accept an invitation — rather than only telling them: a Kind of "ask" or
// one starting "ask." ("ask.sign"). The person's «Ирсэн» lists those; the rest
// are the bell's alone (docs/REQUESTS.md).
const KindAsk = "ask"

// Notify sends n through this deployment's Notifier, after Validate.
func Notify(ctx context.Context, n Notification) error {
	if err := n.Validate(); err != nil {
		return err
	}
	notifier, err := Capability[Notifier]()
	if err != nil {
		return err
	}
	return notifier.Notify(ctx, n)
}
