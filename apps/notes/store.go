package main

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MaxBody is the longest note: the column's length.
const MaxBody = 4000

// ErrEmpty and ErrTooLong are a note the store refuses.
var (
	ErrEmpty   = errors.New("a note needs some text")
	ErrTooLong = errors.New("a note is at most 4000 characters")
)

// Note is one note. Notes are a person's own in a workspace, as conversations
// are on the platform: every query names both.
type Note struct {
	ID        string    `json:"id"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

// Owner is whose notes: the platform's answer, never the browser's word.
type Owner struct{ Workspace, User string }

type store struct{ db *pgxpool.Pool }

func (s store) list(ctx context.Context, o Owner, limit int) ([]Note, error) {
	rows, err := s.db.Query(ctx, `SELECT id::text, body, created_at FROM notes
		WHERE workspace_id = $1 AND user_id = $2 ORDER BY created_at DESC LIMIT $3`, o.Workspace, o.User, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Note])
}

func (s store) add(ctx context.Context, o Owner, body string) (Note, error) {
	body = strings.TrimSpace(body)
	switch {
	case body == "":
		return Note{}, ErrEmpty
	case utf8.RuneCountInString(body) > MaxBody:
		return Note{}, ErrTooLong
	}
	var n Note
	err := s.db.QueryRow(ctx, `INSERT INTO notes (workspace_id, user_id, body) VALUES ($1, $2, $3)
		RETURNING id::text, body, created_at`, o.Workspace, o.User, body).Scan(&n.ID, &n.Body, &n.CreatedAt)
	return n, err
}

// remove reports whether the person had such a note.
func (s store) remove(ctx context.Context, o Owner, id string) (bool, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM notes WHERE id::text = $1 AND workspace_id = $2 AND user_id = $3`, id, o.Workspace, o.User)
	return tag.RowsAffected() == 1, err
}
