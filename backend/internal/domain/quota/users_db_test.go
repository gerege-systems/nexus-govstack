package quota

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// Two people joining a hard-limited workspace at the same moment: the
// second check waits for the first join to commit and then sees it, so the
// last free place is given once. Before the check moved into the joining
// transaction, both read the same count and both joined.
func TestTwoJoinsCannotBothTakeTheLastPlace(t *testing.T) {
	ctx := context.Background()
	pool := testutil.DB(t)

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	var workspaceID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`,
		"quota-"+suffix).Scan(&workspaceID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id=$1`, workspaceID)
	})
	users := make([]string, 2)
	for i := range users {
		if err := pool.QueryRow(ctx,
			`INSERT INTO registry.users (email, password_hash, name) VALUES ($1,'x','q') RETURNING id::text`,
			"quota-"+suffix+string(rune('a'+i))+"@example.mn").Scan(&users[i]); err != nil {
			t.Fatal(err)
		}
		id := users[i]
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, id) })
	}
	var members int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM workspace.members WHERE workspace_id=$1::uuid`, workspaceID).Scan(&members); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO registry.workspace_quotas (workspace_id, max_users, enforcement) VALUES ($1::uuid, $2, 'hard')`,
		workspaceID, members+1); err != nil {
		t.Fatal(err)
	}

	join := func(userID string) (func() error, error) {
		tx, err := pool.Begin(ctx)
		if err != nil {
			return nil, err
		}
		if err := Users(ctx, tx, workspaceID); err != nil {
			_ = tx.Rollback(ctx)
			return nil, err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid, $2::uuid)`, workspaceID, userID); err != nil {
			_ = tx.Rollback(ctx)
			return nil, err
		}
		return func() error { return tx.Commit(ctx) }, nil
	}

	commitFirst, err := join(users[0])
	if err != nil {
		t.Fatalf("the first join was refused: %v", err)
	}
	second := make(chan error, 1)
	go func() {
		commit, err := join(users[1])
		if err == nil {
			err = commit()
		}
		second <- err
	}()
	time.Sleep(200 * time.Millisecond) // the second is now waiting, or has already overshot
	if err := commitFirst(); err != nil {
		t.Fatal(err)
	}
	if err := <-second; !errors.Is(err, ErrExceeded) {
		t.Fatalf("the second join took a place that was already gone: %v", err)
	}
}
