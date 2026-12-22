package me_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// openWorkspace is a team workspace, named after its slug.
func openWorkspace(t *testing.T, pool *pgxpool.Pool) (id, slug string) {
	t.Helper()
	slug = "org-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`,
		slug).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id=$1`, id) })
	return id, slug
}
