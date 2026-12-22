package apps

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestModuleMigrationsRunWithoutTheRequestStatementTimeout(t *testing.T) {
	pool, err := pgxpool.ParseConfig("postgres://u:p@localhost:5432/db")
	if err != nil {
		t.Fatal(err)
	}
	pool.ConnConfig.RuntimeParams["statement_timeout"] = "15000"
	pool.ConnConfig.RuntimeParams["timezone"] = "Asia/Ulaanbaatar"

	got := migrationConnConfig(pool)
	if got.RuntimeParams["statement_timeout"] != "0" {
		t.Fatalf("statement_timeout = %q, want 0", got.RuntimeParams["statement_timeout"])
	}
	if got.RuntimeParams["lock_timeout"] != migrationLockTimeout {
		t.Fatalf("lock_timeout = %q, want %q", got.RuntimeParams["lock_timeout"], migrationLockTimeout)
	}
	if got.RuntimeParams["timezone"] != "Asia/Ulaanbaatar" || got.Host != "localhost" {
		t.Fatalf("the rest of the pool's configuration was not kept: %+v", got.RuntimeParams)
	}
	if pool.ConnConfig.RuntimeParams["statement_timeout"] != "15000" {
		t.Fatal("the pool's own configuration was changed")
	}
	if _, set := pool.ConnConfig.RuntimeParams["lock_timeout"]; set {
		t.Fatal("lock_timeout leaked into the pool's configuration")
	}
}
