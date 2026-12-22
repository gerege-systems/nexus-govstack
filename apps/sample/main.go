// Command sample is a building block with nothing in it yet: what
// apps/new-block.sh copies. Its one resource, a record, shows how a block
// keeps each client's data apart, audits a change and announces it.
package main

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

//go:embed migrations/*.sql
var migrations embed.FS

//go:embed web
var web embed.FS

//go:embed openapi.json
var openAPI []byte

// What a key of this block can be allowed, and what the block announces.
const (
	permRead  = "records.read"
	permWrite = "records.write"

	eventCreated = "record.created"
)

func options() blocksdk.Options {
	sql, _ := fs.Sub(migrations, "migrations")
	tab, _ := fs.Sub(web, "web")
	return blocksdk.Options{
		ID:          "mn.gerege.sample",
		Permissions: []string{permRead, permWrite},
		Events:      []string{eventCreated},
		Migrations:  sql,
		OpenAPI:     openAPI,
		Web:         tab,
	}
}

func main() { blocksdk.Main(options(), routes) }

func routes(b *blocksdk.Block) {
	a := api{b}
	b.Router.Get("/v1/records", b.For(permRead, a.list))
	b.Router.Post("/v1/records", b.For(permWrite, a.create))
	b.Router.Get("/v1/records/{id}", b.For(permRead, a.get))
}

type api struct{ *blocksdk.Block }

// Record belongs to the client that made it: every query names the client.
type Record struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"created_at"`
}

const columns = `id::text, title, created_at`

func (a api) list(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	rows, err := a.DB().Query(r.Context(), `SELECT `+columns+` FROM records WHERE client_id = $1 ORDER BY created_at DESC LIMIT 100`, c.ID)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Record])
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusOK, map[string]any{"records": all})
}

func (a api) get(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	rows, err := a.DB().Query(r.Context(), `SELECT `+columns+` FROM records WHERE id::text = $1 AND client_id = $2`, chi.URLParam(r, "id"), c.ID)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Record])
	switch {
	case err != nil:
		blocksdk.Broken(w, r, err)
	case len(found) == 0:
		blocksdk.Fail(w, http.StatusNotFound, "NOT_FOUND", "no such record")
	default:
		blocksdk.Answer(w, http.StatusOK, found[0])
	}
}

func (a api) create(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	var body struct {
		Title string `json:"title"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	title := strings.TrimSpace(body.Title)
	if title == "" || utf8.RuneCountInString(title) > 200 {
		blocksdk.Fail(w, http.StatusBadRequest, "INVALID_TITLE", "title must have between 1 and 200 characters")
		return
	}
	var made Record
	// The record, its audit entry and its event are kept together or not at all.
	if err := pgx.BeginFunc(r.Context(), a.DB(), func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `INSERT INTO records (client_id, title) VALUES ($1, $2) RETURNING `+columns, c.ID, title).
			Scan(&made.ID, &made.Title, &made.CreatedAt); err != nil {
			return err
		}
		if err := blocksdk.Audit(r.Context(), tx, blocksdk.Entry{Actor: c.Actor(), Action: "record.create", Target: "record:" + made.ID}); err != nil {
			return err
		}
		return a.Publish(r.Context(), tx, c.ID, eventCreated, map[string]string{"id": made.ID})
	}); err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusCreated, made)
}
