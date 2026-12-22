package audit_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
)

// A best-effort row that cannot be stored is counted under its event, because
// the chain cannot show it: the chain is over the rows that exist. No database
// needed — a pool that cannot connect is the failure.
func TestARowThatCannotBeStoredIsCounted(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/db")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	audit.UseDatabase(pool)
	t.Cleanup(func() { audit.UseDatabase(nil) })

	const event = "test.audit_unstored"
	before := auditFailures(t, event)
	audit.Record(context.Background(), audit.NoWorkspace, audit.Anonymous, event, "unit_test", nil)
	if moved := auditFailures(t, event) - before; moved != 1 {
		t.Fatalf("audit_record_failures_total{event=%q} moved by %v for one lost row, want 1", event, moved)
	}

	// No database at all is the log line as the whole record, not a loss.
	audit.UseDatabase(nil)
	audit.Record(context.Background(), audit.NoWorkspace, audit.Anonymous, event, "unit_test", nil)
	if moved := auditFailures(t, event) - before; moved != 1 {
		t.Fatalf("audit_record_failures_total{event=%q} moved by %v with no database, want it to stay at 1", event, moved)
	}
}

// auditFailures reads audit_record_failures_total for one event; zero before
// the first.
func auditFailures(t *testing.T, event string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != "audit_record_failures_total" {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, pair := range metric.GetLabel() {
				if pair.GetName() == "event" && pair.GetValue() == event {
					return metric.GetCounter().GetValue()
				}
			}
		}
	}
	return 0
}
