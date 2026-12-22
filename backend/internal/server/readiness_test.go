package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestSchemaBehindRefusesOnlyAnOlderDatabase(t *testing.T) {
	for _, tc := range []struct {
		binary, database int64
		behind           bool
	}{
		{binary: 90, database: 89, behind: true},
		{binary: 90, database: 0, behind: true},
		{binary: 90, database: 90, behind: false},
		// The release being replaced during a blue/green switch.
		{binary: 89, database: 90, behind: false},
	} {
		if got := schemaBehind(tc.binary, tc.database); got != tc.behind {
			t.Errorf("schemaBehind(%d, %d) = %v, want %v", tc.binary, tc.database, got, tc.behind)
		}
	}
}

func TestLatestMigrationVersionReadsGooseFileNames(t *testing.T) {
	fsys := fstest.MapFS{
		"00001_init.sql":              {},
		"00090_two_slots.sql":         {},
		"00089_before.sql":            {},
		"README.md":                   {},
		"notes_without_version.sql":   {},
		"00100_directory/placeholder": {},
	}
	got, err := latestMigrationVersion(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if got != 90 {
		t.Fatalf("latest version = %d, want 90", got)
	}
	if _, err := latestMigrationVersion(fstest.MapFS{"README.md": {}}); err == nil {
		t.Fatal("a directory with no migrations must not report a version")
	}
}

type fakeRow struct {
	version int64
	err     error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*(dest[0].(*int64)) = r.version
	return nil
}

type fakeQuerier struct {
	row   fakeRow
	calls int
}

func (q *fakeQuerier) QueryRow(context.Context, string, ...any) pgx.Row {
	q.calls++
	return q.row
}

func TestSchemaGate(t *testing.T) {
	ctx := context.Background()

	behind := &schemaGate{binary: 90}
	if err := behind.ready(ctx, &fakeQuerier{row: fakeRow{version: 89}}); !errors.Is(err, errSchemaBehind) {
		t.Fatalf("behind: got %v", err)
	}

	unreadable := &schemaGate{binary: 90}
	if err := unreadable.ready(ctx, &fakeQuerier{row: fakeRow{err: errors.New("relation does not exist")}}); err == nil {
		t.Fatal("an unreadable version table must not be ready")
	}

	ahead := &schemaGate{binary: 89}
	q := &fakeQuerier{row: fakeRow{version: 90}}
	if err := ahead.ready(ctx, q); err != nil {
		t.Fatalf("ahead: got %v", err)
	}
	if err := ahead.ready(ctx, q); err != nil || q.calls != 1 {
		t.Fatalf("a ready answer should be kept: err=%v calls=%d", err, q.calls)
	}

	// A non-owner login role without SELECT on the goose table: the check turns
	// off instead of refusing readiness for ever.
	denied := &schemaGate{binary: 90}
	dq := &fakeQuerier{row: fakeRow{err: &pgconn.PgError{Code: "42501"}}}
	if err := denied.ready(ctx, dq); err != nil {
		t.Fatalf("permission denied must not hold /ready: %v", err)
	}
	if err := denied.ready(ctx, dq); err != nil || dq.calls != 1 {
		t.Fatalf("the check should stay off after 42501: err=%v calls=%d", err, dq.calls)
	}

	var off *schemaGate
	if err := off.ready(ctx, &fakeQuerier{row: fakeRow{err: errors.New("unused")}}); err != nil {
		t.Fatalf("a nil gate is off: %v", err)
	}
	if err := (&schemaGate{}).ready(ctx, &fakeQuerier{row: fakeRow{err: errors.New("unused")}}); err != nil {
		t.Fatalf("a gate with no known release version is off: %v", err)
	}
}

// fakeGuard reports whether a probe has completed.
type fakeGuard bool

func (g fakeGuard) Probed() bool { return bool(g) }

func TestFailClosedWhileIsolationIsPending(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	for _, tc := range []struct {
		name string
		rd   *readiness
		path string
		want int
	}{
		{"pending refuses the API", &readiness{guard: fakeGuard(false)}, "/api/v1/me", http.StatusServiceUnavailable},
		{"pending still answers /ready", &readiness{guard: fakeGuard(false)}, "/ready", http.StatusOK},
		{"pending still answers /health", &readiness{guard: fakeGuard(false)}, "/health", http.StatusOK},
		// Probe finished: either the guard is on, or the database has no
		// policies to enforce (dbguard's documented "left running" state).
		{"probed serves", &readiness{guard: fakeGuard(true)}, "/api/v1/me", http.StatusOK},
		{"no guard serves", &readiness{}, "/api/v1/me", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tc.rd.failClosed(next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if rec.Code != tc.want {
				t.Fatalf("status %d, want %d", rec.Code, tc.want)
			}
		})
	}
}
