package migrate

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// A distribution's module, handed to Run, lands as the owner under the history
// the API's startup pass reads — so the API, which cannot run DDL, finds
// nothing left to do — and the API role cannot rewrite that history.
func TestADistributionModuleIsAppliedByTheMigrateStep(t *testing.T) {
	ctx := context.Background()
	dsn := testutil.DSN(t)
	pool := testutil.DB(t)

	// The id's last segment names the history, as appinstall.versionTable
	// derives it: io.gerege.nexus.sso_clients → goose_db_version_sso_clients.
	const appID = "io.example.distribution_brought"
	const history = "goose_db_version_distribution_brought"
	drop := func() {
		_, _ = pool.Exec(ctx, `DROP TABLE IF EXISTS workspace.distribution_brought`)
		_, _ = pool.Exec(ctx, `DROP TABLE IF EXISTS public.distribution_brought`)
		_, _ = pool.Exec(ctx, `DROP TABLE IF EXISTS public.`+history)
	}
	drop() // a previous failed run must not decide this one
	t.Cleanup(drop)

	opts := Options{
		Dir: "../../db/migrations",
		Modules: map[string]fs.FS{appID: fstest.MapFS{
			"00001_create.sql": &fstest.MapFile{Data: []byte(`-- +goose Up
CREATE TABLE distribution_brought (id uuid PRIMARY KEY);
-- +goose Down
DROP TABLE distribution_brought;
`)},
		}},
	}
	if err := Run(ctx, dsn, opts, "up"); err != nil {
		t.Fatalf("migrate up with a distribution module: %v", err)
	}

	var created, recorded bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_tables WHERE tablename = 'distribution_brought')`).Scan(&created); err != nil {
		t.Fatalf("look for the module's table: %v", err)
	}
	if !created {
		t.Fatal("the module's table was not created")
	}
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM public.`+history+` WHERE version_id = 1 AND is_applied)`).Scan(&recorded); err != nil {
		t.Fatalf("read the module's history in public.%s: %v", history, err)
	}
	if !recorded {
		t.Fatalf("public.%s does not record version 1", history)
	}

	// Every role the API runs as loses every write on the new history, as on
	// every other: the login role, and the one dbguard SETs ROLE to (the login
	// role is NOINHERIT, so its own privileges say nothing about the workspace's).
	for _, role := range []string{"gerege_nexus_api", "gerege_nexus_workspace"} {
		var hasRole bool
		if err := pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, role).Scan(&hasRole); err != nil {
			t.Fatalf("look for %s: %v", role, err)
		}
		if !hasRole {
			continue
		}
		var canWrite bool
		if err := pool.QueryRow(ctx,
			`SELECT has_table_privilege($1::name, $2::varchar(128), 'INSERT,UPDATE,DELETE,TRUNCATE')`,
			role, "public."+history).Scan(&canWrite); err != nil {
			t.Fatalf("read %s's privileges on the history: %v", role, err)
		}
		if canWrite {
			t.Errorf("%s can still write public.%s", role, history)
		}
	}

	// A second deploy applies nothing and fails nothing.
	if err := Run(ctx, dsn, opts, "up"); err != nil {
		t.Fatalf("second migrate up: %v", err)
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.`+history).Scan(&rows); err != nil {
		t.Fatalf("count the module's history: %v", err)
	}
	// goose's version-0 row plus version 1, once.
	if rows != 2 {
		t.Errorf("public.%s has %d rows after two runs, want 2", history, rows)
	}
}

// A module listed with no migrations is a build mistake.
func TestAModuleWithNoMigrationsIsRefused(t *testing.T) {
	if _, err := moduleSchemas(map[string]fs.FS{"io.example.nil": nil}); err == nil {
		t.Fatal("a module with nil migrations was accepted")
	}
}
