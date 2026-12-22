package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk/blockapi"
	"github.com/jackc/pgx/v5"
)

// Settings are the block's own, for every service.
type Settings struct {
	LogDays   int      `json:"logDays"`   // how long the log is kept
	DraftDays int      `json:"draftDays"` // and a draft that nobody touches
	Payment   *Payment `json:"payment,omitempty"`
	Notify    *Notify  `json:"notify,omitempty"`
	SignIn    *SignIn  `json:"signIn,omitempty"`
}

// Payment is how a payment system is asked for an invoice and whether it was
// paid. What is sent and read are formulas over payment and answer.
type Payment struct {
	Connection string `json:"connection"`
	Path       string `json:"path"`
	Send       []Pair `json:"send"`
	URL        string `json:"url"`       // of the answer: where the applicant pays
	Reference  string `json:"reference"` // of the answer: the invoice's id
	CheckPath  string `json:"checkPath"`
	Paid       string `json:"paid"`             // of the answer: whether it is paid
	Failed     string `json:"failed,omitempty"` // and whether it never will be
}

// Notify is the Messaging block, which tells applicants what became of their
// application.
type Notify struct {
	Connection string `json:"connection"`
	Channel    string `json:"channel"` // email or sms
}

// SignIn is where applicants sign in to the portal: the Identity block, or any
// other OpenID Connect provider that takes private_key_jwt.
type SignIn struct {
	Issuer   string `json:"issuer"`
	ClientID string `json:"clientId"`
	Scope    string `json:"scope,omitempty"`
}

var usual = Settings{LogDays: 365, DraftDays: 90}

func (g *registration) settings(ctx context.Context, db querier) (Settings, error) {
	s := usual
	var raw []byte
	err := db.QueryRow(ctx, `SELECT data FROM settings`).Scan(&raw)
	if none(err) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(raw, &s)
}

func (g *registration) readSettings(r request) (any, error) {
	s, err := g.settings(r.Context(), g.DB())
	if err != nil {
		return nil, err
	}
	out := map[string]any{"settings": s, "address": g.address()}
	if g.address() != "" {
		key, err := g.clientKey(r.Context())
		if err != nil {
			return nil, err
		}
		out["redirectUri"], out["publicKey"] = g.address()+"/portal/callback", key.Public()
	}
	return out, nil
}

func (s *Settings) check() error {
	c := &checker{s: &Service{}, known: map[string]bool{"payment": true}}
	switch {
	case s.LogDays < 30 || s.LogDays > 36500:
		return invalid("the log is kept for 30 days or more")
	case s.DraftDays < 1 || s.DraftDays > 3650:
		return invalid("a draft is kept for 1 to 3650 days")
	}
	if p := s.Payment; p != nil {
		if p.Connection == "" || !strings.HasPrefix(p.Path, "/") || !strings.HasPrefix(p.CheckPath, "/") || p.URL == "" || p.Reference == "" || p.Paid == "" {
			return invalid("a payment system needs its connection, both paths, and where in its answers the address, the reference and the state are")
		}
		for _, v := range slices.Concat(holes(p.Path), holes(p.CheckPath), []string{p.URL, p.Reference, p.Paid, p.Failed}) {
			c.formula("payment", v)
		}
		for _, v := range p.Send {
			c.formula("payment", v.Value)
		}
	}
	if n := s.Notify; n != nil && (n.Connection == "" || n.Channel != "email" && n.Channel != "sms") {
		return invalid("notices need a connection, and go by email or sms")
	}
	if i := s.SignIn; i != nil {
		u, err := url.Parse(i.Issuer)
		if err != nil || u.Host == "" || u.Scheme != "https" && (u.Scheme != "http" || !blockapi.ForTests()) || i.ClientID == "" {
			return invalid("the sign-in needs an issuer with an https address, and the client's id there")
		}
	}
	if len(c.faults) > 0 {
		return invalid(c.faults[0].Message)
	}
	return nil
}

func (g *registration) saveSettings(r request) (any, error) {
	s := usual
	if err := r.Read(&s); err != nil {
		return nil, err
	}
	if err := s.check(); err != nil {
		return nil, err
	}
	if err := g.InTx(r.Context(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `INSERT INTO settings (data, changed_by) VALUES ($1, $2) ON CONFLICT (one) DO UPDATE SET data = $1, changed_by = $2, changed_at = now()`, encode(s), r.By.Actor); err != nil {
			return err
		}
		return audit(r.Context(), tx, r.By, "settings.saved", "settings")
	}); err != nil {
		return nil, err
	}
	return g.readSettings(r)
}

// envAddress is the block's own https address, which certificates and the
// payment system are given.
const envAddress = "REGISTRATION_ADDRESS"

func (g *registration) address() string { return strings.TrimRight(os.Getenv(envAddress), "/") }

// clean takes away what is not kept any longer.
func (g *registration) clean(ctx context.Context) error {
	s, err := g.settings(ctx, g.DB())
	if err != nil {
		return err
	}
	for _, sql := range []string{
		`DELETE FROM sessions WHERE expires_at < now()`,
		`DELETE FROM logins WHERE expires_at < now()`,
		`DELETE FROM documents WHERE application_id IS NULL AND created_at < now() - interval '1 day'`,
		`DELETE FROM applications WHERE trial AND changed_at < now() - interval '7 days'`,
		`DELETE FROM versions v WHERE version = 0 AND published_at < now() - interval '7 days' AND NOT EXISTS (SELECT 1 FROM applications a WHERE a.version_id = v.id)`,
	} {
		if _, err := g.DB().Exec(ctx, sql); err != nil {
			return err
		}
	}
	if _, err := g.DB().Exec(ctx, `DELETE FROM applications WHERE state = 'draft' AND changed_at < now() - make_interval(days => $1)`, s.DraftDays); err != nil {
		return err
	}
	return g.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL registration.expire = 'on'`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM log WHERE at < now() - make_interval(days => $1)`, s.LogDays)
		return err
	})
}

type line struct {
	ID          int64           `json:"id"`
	At          time.Time       `json:"at"`
	Application *string         `json:"application"`
	Service     string          `json:"service"`
	Action      string          `json:"action"`
	Actor       string          `json:"actor"`
	Person      string          `json:"person"`
	Affiliation string          `json:"affiliation"`
	Detail      json.RawMessage `json:"detail"`
}

func (g *registration) lines(ctx context.Context, where string, args ...any) ([]line, error) {
	rows, err := g.DB().Query(ctx, `SELECT id, at, application_id, service, action, actor, person, affiliation, detail FROM log `+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[line])
}

func (g *registration) readLog(r request) (any, error) {
	q := r.URL.Query()
	var before *int64
	if text := q.Get("before"); text != "" {
		n, err := number(text)
		if err != nil {
			return nil, err
		}
		before = &n
	}
	all, err := g.lines(r.Context(), `WHERE ($1::bigint IS NULL OR id < $1) AND ($2 = '' OR application_id::text = $2) AND ($3 = '' OR service = $3) AND ($4 = '' OR action = $4)
		AND ($5 = '' OR person = $5 OR actor = $5) ORDER BY id DESC LIMIT 100`, before, q.Get("application"), q.Get("service"), q.Get("action"), q.Get("person"))
	return map[string]any{"log": all}, err
}

func badGateway(code, message string) error {
	return problem{Status: http.StatusBadGateway, Code: code, Message: message}
}
