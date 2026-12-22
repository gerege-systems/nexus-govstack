/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package flow ties an e-ID session to the client that started it, and lets
// it be finished once.
//
// The session id is not a secret. It is drawn into the QR code
// (`sessionId=…&vc=…`), carried in the callback link, and visible to anybody
// who can see the screen. Every endpoint that turns a COMPLETE session into
// something — a sign-in, a linked identity, a finished binding, an operator
// session — used to ask for nothing more than that id, so whoever read it off a
// screen could finish the citizen's approval as their own. The cookie that was
// meant to prevent it was only checked for browsers, and a client that does not
// send Sec-Fetch-Site (curl) was waved through.
//
// So starting a session now mints a flow token: 32 random bytes the id does not
// reveal. A browser keeps it in an HttpOnly cookie and changes nothing; a
// native client, which keeps no cookies, receives it as `flow_token` in the
// start response and echoes it on the poll. Only its SHA-256 is stored
// (registry.eid_flows, migration 00118), and the first finish consumes the row
// atomically, so the same approval never opens two sessions — however many
// tabs, replicas or attackers poll it.
//
// Every e-ID flow imports this package — a sign-in, a profile link, a binding —
// because they are the same problem: a QR session opened, checked and
// finished once.
package flow

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// CookieName is the browser's copy of the flow token.
const CookieName = "gerege_eid_flow"

// TTL outlasts an e-ID session (the CA keeps one alive for minutes, and the
// relying party's own record for fifteen) and nothing more.
const TTL = 15 * time.Minute

// Outcome is what a finish attempt found.
type Outcome string

const (
	// Consumed: this call spent the flow; the caller may act on the session.
	Consumed Outcome = "ok"
	// Spent: the token matches, but somebody already finished with it — the
	// other tab of the same browser, usually, which is signed in already.
	Spent Outcome = "spent"
	// Unbound: no token, the wrong token, or none that is still alive.
	Unbound Outcome = "unbound"
)

// Querier is the part of a pool the store uses.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Store opens and consumes flows. An interface so a handler test can answer
// without a database.
type Store interface {
	// Open mints a token for sessionID and records its digest.
	Open(ctx context.Context, sessionID string) (string, error)
	// Consume spends the flow when token is the one Open returned.
	Consume(ctx context.Context, sessionID, token string) (Outcome, error)
	// Check asks whether a token still holds a flow, without spending it:
	// Held when token is the one Open returned and the flow is neither spent
	// nor expired; Spent and Unbound as Consume would.
	//
	// The finish spends the flow only once the CA says COMPLETE, so every poll
	// before that asked the CA about a session id anybody can read off the QR
	// code — and read its state back. A poll now shows its token first.
	Check(ctx context.Context, sessionID, token string) (Outcome, error)
	// Reopen gives a spent flow back. A finish spends the flow before it signs
	// anybody in, so that two polls cannot both do it; when what follows the
	// spend fails for a reason of ours — a database blip while resolving the
	// account or writing the session — the citizen's approval must not be
	// burnt with it.
	Reopen(ctx context.Context, sessionID, token string) error
}

// Held: the token matches a live flow nobody has finished yet. Only Check
// answers it; the caller may ask the CA about the session.
const Held Outcome = "held"

// NewStore keeps flows in registry.eid_flows.
func NewStore(db Querier) Store { return dbStore{db: db} }

type dbStore struct{ db Querier }

// ErrNoDatabase is a store built without a pool, which can bind nothing.
var ErrNoDatabase = errors.New("eidflow: no database")

func (s dbStore) Open(ctx context.Context, sessionID string) (string, error) {
	if s.db == nil {
		return "", ErrNoDatabase
	}
	if sessionID = strings.TrimSpace(sessionID); sessionID == "" || len(sessionID) > 64 {
		return "", fmt.Errorf("eidflow: unusable session id")
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("eidflow: mint a token: %w", err)
	}
	token := hex.EncodeToString(buf)
	// The expiry is the database's clock plus TTL: the three functions that
	// read it back compare it with the database's clock_timestamp().
	var opened bool
	if err := s.db.QueryRow(ctx,
		`SELECT registry.eid_flow_open($1::varchar(64), $2::varchar(64), NOW() + $3::interval)`,
		sessionID, secrethash.Hex(token), TTL.String()).Scan(&opened); err != nil {
		return "", fmt.Errorf("eidflow: record the flow: %w", err)
	}
	if !opened {
		// A CA session id is never reused, so this is somebody trying to
		// attach a token to a session another client already holds.
		return "", fmt.Errorf("eidflow: the session is already bound")
	}
	return token, nil
}

func (s dbStore) Consume(ctx context.Context, sessionID, token string) (Outcome, error) {
	if s.db == nil {
		return Unbound, ErrNoDatabase
	}
	sessionID, token = strings.TrimSpace(sessionID), strings.TrimSpace(token)
	if sessionID == "" || len(sessionID) > 64 || token == "" {
		return Unbound, nil
	}
	var outcome string
	if err := s.db.QueryRow(ctx,
		`SELECT registry.eid_flow_consume($1::varchar(64), $2::varchar(64))`,
		sessionID, secrethash.Hex(token)).Scan(&outcome); err != nil {
		return Unbound, fmt.Errorf("eidflow: consume the flow: %w", err)
	}
	return Outcome(outcome), nil
}

func (s dbStore) Check(ctx context.Context, sessionID, token string) (Outcome, error) {
	if s.db == nil {
		return Unbound, ErrNoDatabase
	}
	sessionID, token = strings.TrimSpace(sessionID), strings.TrimSpace(token)
	if sessionID == "" || len(sessionID) > 64 || token == "" {
		return Unbound, nil
	}
	var outcome string
	if err := s.db.QueryRow(ctx,
		`SELECT registry.eid_flow_check($1::varchar(64), $2::varchar(64))`,
		sessionID, secrethash.Hex(token)).Scan(&outcome); err != nil {
		return Unbound, fmt.Errorf("eidflow: check the flow: %w", err)
	}
	return Outcome(outcome), nil
}

// Reopen clears consumed_at on a flow this token spent and that has not yet
// expired. It never binds a new token or revives an expired flow.
func (s dbStore) Reopen(ctx context.Context, sessionID, token string) error {
	if s.db == nil {
		return ErrNoDatabase
	}
	sessionID, token = strings.TrimSpace(sessionID), strings.TrimSpace(token)
	if sessionID == "" || len(sessionID) > 64 || token == "" {
		return nil
	}
	var reopened bool
	if err := s.db.QueryRow(ctx,
		`SELECT registry.eid_flow_reopen($1::varchar(64), $2::varchar(64))`,
		sessionID, secrethash.Hex(token)).Scan(&reopened); err != nil {
		return fmt.Errorf("eidflow: reopen the flow: %w", err)
	}
	return nil
}

// Sweep removes flows past their time. Nothing can consume an expired one, so
// this only keeps the table small.
func Sweep(ctx context.Context, db Querier) {
	if db == nil {
		return
	}
	if _, err := db.Exec(ctx, `DELETE FROM registry.eid_flows WHERE expires_at < NOW()`); err != nil {
		slog.Warn("could not sweep expired e-ID flows", "error", err)
	}
}

// SetCookie hands a browser its copy. path narrows it to the API that finishes
// flows; SameSite=Lax because the finish is a same-origin fetch.
func SetCookie(w http.ResponseWriter, path, token string) {
	httpx.SetCookie(w, CookieName, token, path, int(TTL.Seconds()))
}

// ClearCookie forgets it once the flow is spent.
func ClearCookie(w http.ResponseWriter, path string) {
	httpx.ClearCookie(w, CookieName, path)
}

// Token is the flow token a finish request carries: the echoed body field when
// the client sent one (a native client), else the cookie (a browser).
func Token(r *http.Request, echoed string) string {
	if echoed = strings.TrimSpace(echoed); echoed != "" {
		return echoed
	}
	if cookie, err := r.Cookie(CookieName); err == nil {
		return strings.TrimSpace(cookie.Value)
	}
	return ""
}

// Refusal is the fixed answer for an outcome other than Consumed. 403 for
// both: the web screens already treat a 403 on a sign-in poll as "maybe the
// other tab finished it" and ask /auth/me before giving up.
func Refusal(outcome Outcome) (int, string) {
	if outcome == Spent {
		return http.StatusForbidden, "this e-ID approval has already been used"
	}
	return http.StatusForbidden, "this e-ID session was started by another client"
}

// RefinishWindow is how long after the first finish the same token may sign the same person in again (migration
// 00242). The first finish's answer carries the session cookie; when that answer never lands — a poll called off as
// its tab hid, a browser iOS suspended, a tab closed — the approval would be burnt with nobody signed in, and the CA
// forgets a session once it has been read. Two minutes covers the return tab e-ID's app opens and the starting tab
// shown again.
const RefinishWindow = 2 * time.Minute

// Finished is whom a flow's first finish signed in, as Refinish reads it back.
type Finished struct {
	UserID      string `json:"user_id"`
	WorkspaceID string `json:"workspace_id"`
	Challenge   string `json:"challenge"`
}

// Refinisher keeps whom a finished flow signed in, so the same token may finish it again within RefinishWindow. A
// separate interface: only a sign-in uses it (a link or a binding is done once), and handler fakes need not grow it.
type Refinisher interface {
	// Record notes whom the flow token's finish signed in. Called once the session is issued.
	Record(ctx context.Context, sessionID, token string, who Finished) error
	// Refinish answers whom the flow signed in when token spent it less than RefinishWindow ago; nil otherwise.
	Refinish(ctx context.Context, sessionID, token string) (*Finished, error)
}

func (s dbStore) Record(ctx context.Context, sessionID, token string, who Finished) error {
	if s.db == nil {
		return ErrNoDatabase
	}
	sessionID, token = strings.TrimSpace(sessionID), strings.TrimSpace(token)
	if sessionID == "" || token == "" {
		return nil
	}
	var recorded bool
	if err := s.db.QueryRow(ctx,
		`SELECT registry.eid_flow_record($1::varchar(64), $2::varchar(64), $3::uuid, $4::uuid, $5::varchar(256))`,
		sessionID, secrethash.Hex(token), who.UserID, who.WorkspaceID, who.Challenge).Scan(&recorded); err != nil {
		return fmt.Errorf("eidflow: record the finish: %w", err)
	}
	return nil
}

func (s dbStore) Refinish(ctx context.Context, sessionID, token string) (*Finished, error) {
	if s.db == nil {
		return nil, ErrNoDatabase
	}
	sessionID, token = strings.TrimSpace(sessionID), strings.TrimSpace(token)
	if sessionID == "" || len(sessionID) > 64 || token == "" {
		return nil, nil
	}
	var raw *string
	if err := s.db.QueryRow(ctx,
		`SELECT registry.eid_flow_refinish($1::varchar(64), $2::varchar(64), $3::interval)::text`,
		sessionID, secrethash.Hex(token), RefinishWindow.String()).Scan(&raw); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("eidflow: read the finish: %w", err)
	}
	if raw == nil {
		return nil, nil
	}
	var who Finished
	if err := json.Unmarshal([]byte(*raw), &who); err != nil {
		return nil, fmt.Errorf("eidflow: read the finish: %w", err)
	}
	if who.UserID == "" || who.WorkspaceID == "" {
		return nil, nil
	}
	return &who, nil
}
