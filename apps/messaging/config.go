package main

import (
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

// config is the messaging policy: which channels there are, how fast each may
// be used and how often a message is tried.
type config struct {
	channels map[string]channel
	limits   map[string]*rate.Limiter
	// waits are between attempts; after the last the message is not sent.
	waits []time.Duration
}

const (
	defaultWaits = "1,5,30,120,360,1440"
	defaultSMS   = "https://api.gerege.mn/sms/smsb"
)

func configFromEnv(env func(string) string) (config, error) {
	c := config{channels: map[string]channel{}, limits: map[string]*rate.Limiter{}}
	if raw := env("SMTP_URL"); raw != "" {
		e, err := newEmail(raw, env("MAIL_FROM"))
		if err != nil {
			return c, err
		}
		c.channels["email"] = e
	}
	if key := env("SMS_API_KEY"); key != "" {
		address := env("SMS_URL")
		if address == "" {
			address = defaultSMS
		}
		c.channels["sms"] = newSMS(address, key)
	}
	for name, variable := range map[string]string{"email": "EMAIL_PER_SECOND", "sms": "SMS_PER_SECOND"} {
		perSecond := 10
		if raw := env(variable); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				return c, fmt.Errorf("%s must be a positive number, got %q", variable, raw)
			}
			perSecond = n
		}
		c.limits[name] = rate.NewLimiter(rate.Limit(perSecond), perSecond)
	}
	raw := env("RETRY_MINUTES")
	if raw == "" {
		raw = defaultWaits
	}
	for _, part := range strings.Split(raw, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || n < 1 {
			return c, fmt.Errorf("RETRY_MINUTES must be minutes separated by commas, got %q", raw)
		}
		c.waits = append(c.waits, time.Duration(n)*time.Minute)
	}
	return c, nil
}

func newEmail(raw, from string) (*email, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "smtp" && u.Scheme != "smtps") {
		return nil, errors.New("SMTP_URL must be smtp://user:password@host:587 or smtps://user:password@host:465")
	}
	address, err := mail.ParseAddress(from)
	if err != nil {
		return nil, errors.New("MAIL_FROM must be the address messages are sent from")
	}
	e := &email{host: u.Hostname(), port: u.Port(), implicitTLS: u.Scheme == "smtps", from: *address,
		plain: u.Scheme == "smtp" && u.Query().Get("tls") == "off"}
	if e.port == "" {
		e.port = map[bool]string{true: "465", false: "587"}[e.implicitTLS]
	}
	if u.User != nil {
		e.user = u.User.Username()
		e.password, _ = u.User.Password()
	}
	return e, nil
}
