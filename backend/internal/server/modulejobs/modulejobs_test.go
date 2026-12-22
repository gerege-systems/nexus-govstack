/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package modulejobs

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/flags"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// testPool is one replica's pool. Two calls are two replicas: separate pools,
// separate connections, separate advisory-lock sessions.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testutil.DB(t)
	return pool
}

func testJob(t *testing.T, pool *pgxpool.Pool, run func(context.Context) error) job {
	t.Helper()
	appID := fmt.Sprintf("jobtest-%d", time.Now().UnixNano())
	jobs, err := validate(appID, []nexus.Job{{Name: "sweep", Every: time.Minute, Run: run}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM platform.module_jobs WHERE job = $1`, jobs[0].key)
	})
	return jobs[0]
}

func lastStatus(t *testing.T, pool *pgxpool.Pool, j job) (status, detail string) {
	t.Helper()
	if err := pool.QueryRow(context.Background(),
		`SELECT last_status, last_error FROM platform.module_jobs WHERE job = $1`, j.key).Scan(&status, &detail); err != nil {
		t.Fatal(err)
	}
	return status, detail
}

// The acceptance criterion: two replicas ticking the same job run it once per
// period — whether they tick at the same instant or one after the other.
func TestTwoReplicasRunAJobOncePerPeriod(t *testing.T) {
	replicaA, replicaB := testPool(t), testPool(t)
	var runs atomic.Int32
	j := testJob(t, replicaA, func(context.Context) error {
		runs.Add(1)
		time.Sleep(100 * time.Millisecond)
		return nil
	})
	ctx := context.Background()

	const periods = 5
	for period := 1; period <= periods; period++ {
		// A new period: the last start is a period ago.
		if _, err := replicaA.Exec(ctx,
			`UPDATE platform.module_jobs SET last_started_at = now() - interval '1 hour' WHERE job = $1`, j.key); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		for _, pool := range []*pgxpool.Pool{replicaA, replicaB} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				tick(ctx, pool, j)
			}()
		}
		close(start)
		wg.Wait()
		// And a replica whose ticker fires later in the same period.
		if tick(ctx, replicaB, j) {
			t.Fatalf("period %d: a late replica ran the job again", period)
		}
		if got := runs.Load(); got != int32(period) {
			t.Fatalf("after %d periods the job ran %d times", period, got)
		}
	}
	if status, _ := lastStatus(t, replicaA, j); status != "OK" {
		t.Fatalf("status %q, want OK", status)
	}
}

func TestAKillSwitchSkipsTheJob(t *testing.T) {
	pool := testPool(t)
	var runs atomic.Int32
	j := testJob(t, pool, func(context.Context) error { runs.Add(1); return nil })
	ctx := context.Background()

	old := flags.Default
	store := flags.NewStore(pool)
	flags.UseStore(store)
	t.Cleanup(func() { flags.UseStore(old) })

	for _, key := range []string{flags.ModuleKillSwitch(j.appID), flags.JobKillSwitch(j.appID, j.Name)} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO registry.feature_flags (key, description, owner, kind, enabled, rollout)
			 VALUES ($1, 'module job test', 'test', 'kill_switch', TRUE, 100)`, key); err != nil {
			t.Fatal(err)
		}
		if err := store.Load(ctx); err != nil {
			t.Fatal(err)
		}
		if tick(ctx, pool, j) {
			t.Fatalf("%s is on and the job ran", key)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM registry.feature_flags WHERE key = $1`, key); err != nil {
			t.Fatal(err)
		}
		if err := store.Load(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if runs.Load() != 0 {
		t.Fatalf("the job ran %d times with a switch on", runs.Load())
	}
	if !tick(ctx, pool, j) || runs.Load() != 1 {
		t.Fatal("with the switches off the job did not run")
	}
}

func TestATimeoutCancelsTheRun(t *testing.T) {
	pool := testPool(t)
	j := testJob(t, pool, func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	j.Timeout = 50 * time.Millisecond

	started := time.Now()
	if !tick(context.Background(), pool, j) {
		t.Fatal("the job did not run")
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("the run took %s; the timeout did not cancel it", elapsed)
	}
	if status, _ := lastStatus(t, pool, j); status != "TIMEOUT" {
		t.Fatalf("status %q, want TIMEOUT", status)
	}
}

func TestAPanicIsRecovered(t *testing.T) {
	pool := testPool(t)
	j := testJob(t, pool, func(context.Context) error { panic("boom") })

	if !tick(context.Background(), pool, j) {
		t.Fatal("the job did not run")
	}
	if status, detail := lastStatus(t, pool, j); status != "PANIC" || detail != "panic: boom" {
		t.Fatalf("status %q detail %q, want PANIC and the panic value", status, detail)
	}
}

func TestValidate(t *testing.T) {
	run := func(context.Context) error { return nil }
	for _, bad := range [][]nexus.Job{
		{{Name: "", Every: time.Hour, Run: run}},
		{{Name: "Bad Name", Every: time.Hour, Run: run}},
		{{Name: "fast", Every: 30 * time.Second, Run: run}},
		{{Name: "norun", Every: time.Hour}},
		{{Name: "twice", Every: time.Hour, Run: run}, {Name: "twice", Every: 2 * time.Hour, Run: run}},
	} {
		if _, err := validate("app", bad); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}

	jobs, err := validate("app", []nexus.Job{
		{Name: "hourly", Every: time.Hour, Run: run},
		{Name: "tight", Every: time.Minute, Timeout: time.Hour, Run: run},
	})
	if err != nil {
		t.Fatal(err)
	}
	if jobs[0].key != "app/hourly" || jobs[0].Timeout != time.Minute {
		t.Errorf("hourly: key %q timeout %s, want app/hourly and the one-minute default", jobs[0].key, jobs[0].Timeout)
	}
	if jobs[1].Timeout != 54*time.Second {
		t.Errorf("tight: timeout %s, want it held to nine tenths of a minute", jobs[1].Timeout)
	}
	if jobs[0].lockKey == jobs[1].lockKey {
		t.Error("two jobs share a lock key")
	}
}
