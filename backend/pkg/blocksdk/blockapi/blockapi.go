/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package blockapi is what blocks with people in them have in common, on top
// of blocksdk: handlers that answer a value or an error, people and groups that
// an identity management system provisions by SCIM 2.0, and connections to other
// systems.
package blockapi

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/appsdk"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Tables are for blocksdk.Options.Shared: people, groups, members and
// connections.
func Tables() fs.FS {
	sql, _ := fs.Sub(migrations, "migrations")
	return sql
}

// HeaderMediator says through which member of the Information Mediator a
// request comes: INSTANCE/CLASS/MEMBER/SUBSYSTEM.
const HeaderMediator = "Information-Mediator-Client"

// API is a block that answers with Handlers.
type API struct {
	*blocksdk.Block
	// PersonHeader has the person at the calling system, by the user name that
	// they were provisioned with.
	PersonHeader string
	// PeoplePermission is what a key needs for SCIM.
	PeoplePermission string
	// Explain makes a Problem of an error that only this block knows.
	Explain func(error) error
}

// Execer writes to the database.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Querier is a transaction, or the pool.
type Querier interface {
	Execer
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Who does something: a system by its key, the person there and where they are
// from.
type Who struct{ Actor, Person, Affiliation string }

// Request is what a handler gets.
type Request struct {
	*http.Request
	W  http.ResponseWriter
	By Who
	// Admin is an administrator of the workspace that runs the block.
	Admin bool
}

// Param is a part of the address.
func (r Request) Param(name string) string { return chi.URLParam(r.Request, name) }

// Read decodes a JSON body that has nothing dst does not know.
func (r Request) Read(dst any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	return decoded(d, d.Decode(dst))
}

// ReadLoose is Read for the bodies of a standard, which may have more in them.
func (r Request) ReadLoose(dst any) error {
	d := json.NewDecoder(r.Body)
	return decoded(d, d.Decode(dst))
}

func decoded(d *json.Decoder, err error) error {
	if err == nil {
		if _, more := d.Token(); !errors.Is(more, io.EOF) {
			err = errors.New("there is more than one JSON value")
		}
	}
	return BadBody(err)
}

// BadBody is the problem of a body that could not be read; nil when it could.
func BadBody(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return Problem{Status: http.StatusRequestEntityTooLarge, Code: "TOO_LARGE", Message: "the body is too large"}
	}
	if err != nil {
		return Problem{Status: http.StatusBadRequest, Code: "INVALID_BODY", Message: "the body is not what this address takes: " + strings.TrimPrefix(err.Error(), "json: ")}
	}
	return nil
}

// Problem is a request that is answered with what is wrong with it.
type Problem struct {
	Status        int
	Code, Message string
	Details       any
}

func (p Problem) Error() string { return p.Message }

// Invalid is 400.
func Invalid(message string) error {
	return Problem{Status: http.StatusBadRequest, Code: "INVALID", Message: message}
}

// Conflict is 409, with a code of its own.
func Conflict(code, message string) error {
	return Problem{Status: http.StatusConflict, Code: code, Message: message}
}

// Forbidden is 403.
func Forbidden(message string) error {
	return Problem{Status: http.StatusForbidden, Code: "FORBIDDEN", Message: message}
}

// Missing is 404.
func Missing(what string) error {
	return Problem{Status: http.StatusNotFound, Code: "NOT_FOUND", Message: "no such " + what}
}

// Raw is an answer that is not JSON: a file.
type Raw struct {
	Kind, Name string
	Body       []byte
}

// Status is an answer other than 200.
type Status struct {
	Code int
	Body any
}

// Created is 201.
func Created(body any) Status { return Status{http.StatusCreated, body} }

// Accepted is 202.
func Accepted(body any) Status { return Status{http.StatusAccepted, body} }

// Gone is 204.
func Gone() Status { return Status{Code: http.StatusNoContent} }

// File is a Raw.
func File(kind, name string, body []byte) Raw { return Raw{kind, name, body} }

// Sent is that the handler has answered already.
type Sent struct{}

// Handler answers a value, sent as JSON, or an error.
type Handler func(r Request) (any, error)

// Answer runs h and answers with what it gives.
func (a API) Answer(r Request, h Handler) {
	out, err := h(r)
	var p Problem
	if err != nil && a.Explain != nil && !errors.As(err, &p) {
		err = a.Explain(err)
	}
	switch {
	case errors.As(err, &p):
		if p.Details == nil {
			blocksdk.Fail(r.W, p.Status, p.Code, p.Message)
			return
		}
		blocksdk.Answer(r.W, p.Status, map[string]any{"error": p.Message, "code": p.Code, "details": p.Details})
	case err != nil:
		blocksdk.Broken(r.W, r.Request, err)
	default:
		switch out := out.(type) {
		case Sent:
		case Raw:
			head := r.W.Header()
			head.Set("Content-Type", out.Kind)
			head.Set("Content-Security-Policy", "default-src 'none'; sandbox")
			head.Set("Content-Disposition", disposition(out.Name))
			_, _ = r.W.Write(out.Body)
		case Status:
			if out.Body == nil {
				r.W.WriteHeader(out.Code)
				return
			}
			blocksdk.Answer(r.W, out.Code, out.Body)
		default:
			blocksdk.Answer(r.W, http.StatusOK, out)
		}
	}
}

// Route lets through a system whose key has the permission, and an
// administrator of the workspace that runs the block.
func (a API) Route(permission string, h Handler) http.HandlerFunc {
	return a.route(permission, h, false)
}

// RouteMembers is Route that also lets through any other member of the
// workspace. They are the person provisioned under their e-mail address.
func (a API) RouteMembers(permission string, h Handler) http.HandlerFunc {
	return a.route(permission, h, true)
}

func (a API) route(permission string, h Handler, members bool) http.HandlerFunc {
	byKey := a.For(permission, func(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
		by := Who{Actor: c.Actor(), Person: strings.TrimSpace(r.Header.Get(a.PersonHeader))}
		member := r.Header.Get(HeaderMediator)
		if parts := strings.Split(member, "/"); len(parts) == 4 && len(member) <= 500 && utf8.ValidString(member) {
			by.Affiliation = strings.Join(parts[:3], "/")
		} else if member != "" {
			blocksdk.Fail(w, http.StatusBadRequest, "INVALID", HeaderMediator+" is INSTANCE/CLASS/MEMBER/SUBSYSTEM")
			return
		}
		if len(by.Person) > 200 || !utf8.ValidString(by.Person) {
			blocksdk.Fail(w, http.StatusBadRequest, "INVALID", a.PersonHeader+" is at most 200 characters of UTF-8")
			return
		}
		a.Answer(Request{r, w, by, false}, h)
	})
	if !a.HasAdmins() {
		return byKey
	}
	signedIn := func(w http.ResponseWriter, r *http.Request, c appsdk.Caller) {
		by := Who{Actor: "user:" + c.UserID, Person: c.Name}
		if !c.IsAdmin() {
			by.Person = c.Email
		}
		a.Answer(Request{r, w, by, c.IsAdmin()}, h)
	}
	atPlatform := a.ForAdmin(signedIn)
	if members {
		atPlatform = a.ForMember(signedIn)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); key != "" && !strings.HasPrefix(key, "blk_") {
			atPlatform(w, r)
			return
		}
		byKey(w, r)
	}
}

// InTx runs do in a transaction.
func (a API) InTx(ctx context.Context, do func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, a.DB(), do)
}

// Unseal reads into dst what Encode made and Seal sealed.
func (a API) Unseal(sealed []byte, about string, dst any) error {
	plain, err := a.Open(sealed, about)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(plain, dst); err != nil {
		return fmt.Errorf("blockapi: what was sealed for %s: %w", about, err)
	}
	return nil
}

// Encode is v as JSON. v is something that was JSON before.
func Encode(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
