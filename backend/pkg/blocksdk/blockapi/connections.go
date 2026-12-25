/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package blockapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
)

// A connection is another system that the block calls, by a name. Its headers
// have the keys, and are shown to nobody.

var (
	connectionName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,99}$`)
	headerName     = regexp.MustCompile(`^[A-Za-z0-9-]{1,100}$`)
)

// MaxAnswer is how much of another system's answer is read.
const MaxAnswer = 1 << 20

// ConnectionRoutes adds /v1/connections for whoever has the permission.
func (a API) ConnectionRoutes(permission string) {
	a.Router.Get("/v1/connections", a.Route(permission, a.listConnections))
	a.Router.Put("/v1/connections/{name}", a.Route(permission, a.saveConnection))
	a.Router.Delete("/v1/connections/{name}", a.Route(permission, a.deleteConnection))
}

func (a API) listConnections(r Request) (any, error) {
	rows, err := a.DB().Query(r.Context(), `SELECT name, description, url, headers, changed_by, changed_at FROM connections ORDER BY name`)
	if err != nil {
		return nil, err
	}
	type answer struct {
		Name        string    `json:"name"`
		Description string    `json:"description"`
		URL         string    `json:"url"`
		Headers     []string  `json:"headers"` // only their names
		ChangedBy   string    `json:"changedBy"`
		ChangedAt   time.Time `json:"changedAt"`
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (answer, error) {
		c := answer{Headers: []string{}}
		var sealed []byte
		if err := row.Scan(&c.Name, &c.Description, &c.URL, &sealed, &c.ChangedBy, &c.ChangedAt); err != nil {
			return c, err
		}
		headers := map[string]string{}
		err := a.Unseal(sealed, "connection:"+c.Name, &headers)
		for name := range headers {
			c.Headers = append(c.Headers, name)
		}
		slices.Sort(c.Headers)
		return c, err
	})
	return map[string]any{"connections": all}, err
}

func (a API) saveConnection(r Request) (any, error) {
	name := r.Param("name")
	var in struct {
		Description string            `json:"description"`
		URL         string            `json:"url"`
		Headers     map[string]string `json:"headers"` // those from before stay, when it is left out
	}
	if err := r.Read(&in); err != nil {
		return nil, err
	}
	u, err := url.Parse(in.URL)
	switch {
	case !connectionName.MatchString(name):
		return nil, Invalid("the name is Latin letters, digits, dots, hyphens and underscores")
	case err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && (u.Scheme != "http" || !blocksdk.ForTests()):
		return nil, Invalid("url is an https address, without a user or a query")
	case len(in.Headers) > 30:
		return nil, Invalid("there are at most 30 headers")
	}
	for h, v := range in.Headers {
		if !headerName.MatchString(h) || len(v) > 8000 || strings.ContainsAny(v, "\r\n\x00") {
			return nil, Invalid(h + " is not a header, or its value is not valid")
		}
	}
	err = a.InTx(r.Context(), func(tx pgx.Tx) error {
		sealed := a.Seal([]byte(`{}`), "connection:"+name)
		if in.Headers != nil {
			sealed = a.Seal(Encode(in.Headers), "connection:"+name)
		}
		// Two who make the same one at once wait for each other: a row that is
		// not there yet cannot be locked.
		if _, err := tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "connection:"+name); err != nil {
			return err
		}
		var old string
		err := tx.QueryRow(r.Context(), `SELECT url FROM connections WHERE name = $1 FOR UPDATE`, name).Scan(&old)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		// Keys go to the address that they were given for.
		if err == nil && in.Headers == nil {
			if o, _ := url.Parse(old); o == nil || o.Host != u.Host {
				return Invalid("the address is of another system: give its headers too")
			}
		}
		if _, err := tx.Exec(r.Context(), `INSERT INTO connections (name, description, url, headers, changed_by) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (name) DO UPDATE SET description = $2, url = $3, headers = CASE WHEN $6 THEN $4 ELSE connections.headers END, changed_by = $5, changed_at = now()`,
			name, in.Description, strings.TrimRight(in.URL, "/"), sealed, r.By.Actor, in.Headers != nil); err != nil {
			return err
		}
		return blocksdk.Audit(r.Context(), tx, blocksdk.Entry{Actor: r.By.Actor, Action: "connection.saved", Target: name})
	})
	return map[string]any{"name": name}, err
}

func (a API) deleteConnection(r Request) (any, error) {
	return Status{Code: http.StatusNoContent}, a.InTx(r.Context(), func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `DELETE FROM connections WHERE name = $1`, r.Param("name"))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return Missing("connection")
		}
		return blocksdk.Audit(r.Context(), tx, blocksdk.Entry{Actor: r.By.Actor, Action: "connection.deleted", Target: r.Param("name")})
	})
}

// Call is one request to a connection.
type Call struct {
	Connection, Method, Path string
	Headers                  map[string]string
	Body                     any // sent when HasBody
	HasBody                  bool
	Timeout                  time.Duration
	// ID goes along as the Idempotency-Key, so that a system which is called
	// twice can tell.
	ID string
}

// CallError is a call that did not succeed. Code is NO_CONNECTION, CALL,
// CALL_FAILED or HTTP_ and the status.
type CallError struct{ Code, Message string }

func (e CallError) Error() string { return e.Code + ": " + e.Message }

// Do makes the call. It answers the status and the body: what JSON it is, or
// its text.
func (a API) Do(ctx context.Context, c Call) (int, any, error) {
	var address string
	var sealed []byte
	err := a.DB().QueryRow(ctx, `SELECT url, headers FROM connections WHERE name = $1`, c.Connection).Scan(&address, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, CallError{"NO_CONNECTION", "there is no connection " + c.Connection}
	}
	if err != nil {
		return 0, nil, err
	}
	headers := map[string]string{}
	if err := a.Unseal(sealed, "connection:"+c.Connection, &headers); err != nil {
		return 0, nil, err
	}
	if !strings.HasPrefix(c.Path, "/") {
		return 0, nil, CallError{"CALL", "the path does not begin with /"}
	}
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	var body io.Reader
	if c.HasBody {
		body = bytes.NewReader(Encode(c.Body))
	}
	req, err := http.NewRequestWithContext(ctx, c.Method, address+c.Path, body)
	if err != nil {
		return 0, nil, CallError{"CALL", "the address is not valid"}
	}
	for name, v := range c.Headers {
		req.Header.Set(name, v)
	}
	for name, v := range headers { // these are not for the caller to change
		req.Header.Set(name, v)
	}
	if c.HasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Idempotency-Key", c.ID)
	client := *a.HTTP()
	client.Timeout = 0 // the context has the call's own
	res, err := client.Do(req)
	if err != nil {
		// Without the address, whose path may have somebody's number in it.
		var wrapped *url.Error
		if errors.As(err, &wrapped) {
			err = wrapped.Err
		}
		slog.WarnContext(ctx, "a call failed", "connection", c.Connection, "error", err)
		return 0, nil, CallError{"CALL_FAILED", c.Connection + " does not answer"}
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, MaxAnswer+1))
	if err != nil {
		return 0, nil, CallError{"CALL_FAILED", c.Connection + " did not finish its answer"}
	}
	if len(raw) > MaxAnswer {
		return 0, nil, CallError{"CALL", c.Connection + " answered more than 1 MB"}
	}
	var answer any
	if len(raw) > 0 && json.Unmarshal(raw, &answer) != nil {
		answer = strings.ToValidUTF8(string(raw), "")
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return res.StatusCode, answer, CallError{fmt.Sprintf("HTTP_%d", res.StatusCode), fmt.Sprintf("%s answered %d", c.Connection, res.StatusCode)}
	}
	return res.StatusCode, answer, nil
}

func disposition(name string) string {
	return mime.FormatMediaType("attachment", map[string]string{"filename": name})
}
