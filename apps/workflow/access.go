package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/appsdk"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	// headerMediator says through which member of the Information Mediator a
	// request comes: INSTANCE/CLASS/MEMBER/SUBSYSTEM.
	headerMediator = "Information-Mediator-Client"
	// headerPerson is the person at the calling system, by the user name that
	// they were provisioned with.
	headerPerson = "X-WorkflowBB-User"
)

type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

type querier interface {
	execer
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// request is what a handler gets.
type request struct {
	*http.Request
	w     http.ResponseWriter
	by    who
	admin bool
}

func (r request) param(name string) string { return chi.URLParam(r.Request, name) }

func (r request) read(dst any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	return decoded(d, d.Decode(dst))
}

// readLoose is read for GovStack's bodies, which may have more in them.
func (r request) readLoose(dst any) error {
	d := json.NewDecoder(r.Body)
	return decoded(d, d.Decode(dst))
}

func decoded(d *json.Decoder, err error) error {
	if err == nil {
		if _, more := d.Token(); !errors.Is(more, io.EOF) {
			err = errors.New("there is more than one JSON value")
		}
	}
	return badBody(err)
}

func badBody(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return problem{status: http.StatusRequestEntityTooLarge, code: "TOO_LARGE", message: "the body is too large"}
	}
	if err != nil {
		return problem{status: http.StatusBadRequest, code: "INVALID_BODY", message: "the body is not what this address takes: " + strings.TrimPrefix(err.Error(), "json: ")}
	}
	return nil
}

// problem is a request that is answered with what is wrong with it.
type problem struct {
	status        int
	code, message string
	details       any
}

func (p problem) Error() string { return p.message }

func invalid(message string) error {
	return problem{status: http.StatusBadRequest, code: "INVALID", message: message}
}

func conflict(code, message string) error {
	return problem{status: http.StatusConflict, code: code, message: message}
}

func forbidden(message string) error {
	return problem{status: http.StatusForbidden, code: "FORBIDDEN", message: message}
}

func missing(what string) error {
	return problem{status: http.StatusNotFound, code: "NOT_FOUND", message: "no such " + what}
}

// raw is an answer that is not JSON.
type raw struct {
	kind, name string
	body       []byte
}

// status is an answer other than 200.
type status struct {
	code int
	body any
}

// sent is that the handler has answered already.
type sent struct{}

type handler func(r request) (any, error)

func (g *workflow) answer(r request, h handler) {
	out, err := h(r)
	var p problem
	var t thrown
	switch {
	case errors.As(err, &p):
		if p.details == nil {
			blocksdk.Fail(r.w, p.status, p.code, p.message)
			return
		}
		blocksdk.Answer(r.w, p.status, map[string]any{"error": p.message, "code": p.code, "details": p.details})
	case errors.As(err, &t):
		blocksdk.Fail(r.w, http.StatusBadRequest, "PROCESS", t.Error())
	case errors.Is(err, errGone):
		blocksdk.Fail(r.w, http.StatusConflict, "OVER", "it is over already")
	case err != nil:
		blocksdk.Broken(r.w, r.Request, err)
	default:
		switch out := out.(type) {
		case sent:
		case raw:
			head := r.w.Header()
			head.Set("Content-Type", out.kind)
			head.Set("Content-Security-Policy", "default-src 'none'; sandbox")
			head.Set("Content-Disposition", `attachment; filename="`+out.name+`"`)
			_, _ = r.w.Write(out.body)
		case status:
			if out.body == nil {
				r.w.WriteHeader(out.code)
				return
			}
			blocksdk.Answer(r.w, out.code, out.body)
		default:
			blocksdk.Answer(r.w, http.StatusOK, out)
		}
	}
}

// route lets through a system whose key has the permission, and an
// administrator of the workspace that runs the block.
func (g *workflow) route(permission string, h handler) http.HandlerFunc {
	byKey := g.For(permission, func(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
		by := who{actor: c.Actor(), person: strings.TrimSpace(r.Header.Get(headerPerson))}
		member := r.Header.Get(headerMediator)
		if parts := strings.Split(member, "/"); len(parts) == 4 && len(member) <= 500 && utf8.ValidString(member) {
			by.affiliation = strings.Join(parts[:3], "/")
		} else if member != "" {
			blocksdk.Fail(w, http.StatusBadRequest, "INVALID", headerMediator+" is INSTANCE/CLASS/MEMBER/SUBSYSTEM")
			return
		}
		if len(by.person) > 200 || !utf8.ValidString(by.person) {
			blocksdk.Fail(w, http.StatusBadRequest, "INVALID", headerPerson+" is at most 200 characters of UTF-8")
			return
		}
		g.answer(request{r, w, by, false}, h)
	})
	if !g.HasAdmins() {
		return byKey
	}
	byAdmin := g.ForAdmin(func(w http.ResponseWriter, r *http.Request, a appsdk.Caller) {
		g.answer(request{r, w, who{actor: "user:" + a.UserID, person: a.Name}, true}, h)
	})
	return func(w http.ResponseWriter, r *http.Request) {
		if key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); key != "" && !strings.HasPrefix(key, "blk_") {
			byAdmin(w, r)
			return
		}
		byKey(w, r)
	}
}

// inTx runs do in a transaction.
func (g *workflow) inTx(ctx context.Context, do func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, g.DB(), do)
}
