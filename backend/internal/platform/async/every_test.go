package async

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// These tests run on synctest's clock: a minute passes when every goroutine in
// the bubble is waiting for it, so nothing here is a sleep tuned to pass. Each
// job runs in a group of its own, as the tests in async_test.go do.

// stat is the job's row in Jobs. Counters are per process, so a test that is
// run more than once (-count) compares against what it found on the way in.
func stat(name string) JobStat {
	for _, job := range Jobs() {
		if job.Name == name {
			return job
		}
	}
	return JobStat{Name: name}
}

// drained fails the test unless every job in g has returned.
func drained(t *testing.T, g *group) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := g.wait(ctx); err != nil {
		t.Fatalf("the job was still running after its context was cancelled: %v", err)
	}
}

// starts records when each run began, as time since the recorder was made.
type starts struct {
	mu    sync.Mutex
	epoch time.Time
	at    []time.Duration
}

func newStarts() *starts { return &starts{epoch: time.Now()} }

func (s *starts) mark() {
	s.mu.Lock()
	s.at = append(s.at, time.Since(s.epoch))
	s.mu.Unlock()
}

func (s *starts) want(t *testing.T, want ...time.Duration) {
	t.Helper()
	synctest.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Equal(s.at, want) {
		t.Fatalf("runs began at %v, want %v", s.at, want)
	}
}

// The finding this helper exists for: one panicking run used to be the job's
// last.
func TestEveryKeepsRunningAfterAPanic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const name = "test-panic"
		before := stat(name)
		var g group
		ctx, cancel := context.WithCancel(context.Background())
		var runs atomic.Int32
		g.start(ctx, newPeriodic(name, time.Minute, nil, func(context.Context) error {
			if runs.Add(1) == 2 {
				panic("boom")
			}
			return nil
		}, nil))

		time.Sleep(5*time.Minute + time.Second)
		synctest.Wait()
		if got := runs.Load(); got != 5 {
			t.Fatalf("%d runs in five minutes, want 5: the panic in the second stopped the job", got)
		}
		after := stat(name)
		if got := after.Panics - before.Panics; got != 1 {
			t.Errorf("%d panics counted, want 1", got)
		}
		if got := after.OK - before.OK; got != 4 {
			t.Errorf("%d successful runs counted, want 4", got)
		}

		cancel()
		drained(t, &g)
	})
}

func TestEveryStopsWhenItsContextIsCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g group
		ctx, cancel := context.WithCancel(context.Background())
		var runs atomic.Int32
		g.start(ctx, newPeriodic("test-cancel", time.Hour, nil, func(context.Context) error {
			runs.Add(1)
			return nil
		}, []Option{RunFirst()}))
		synctest.Wait()

		// In the middle of an hour's wait. The clock only moves when everything
		// is waiting on it, so a drain that returns without it having moved did
		// not sit out the tick.
		time.Sleep(10 * time.Minute)
		cancelled := time.Now()
		cancel()
		drained(t, &g)
		if !time.Now().Equal(cancelled) {
			t.Fatalf("the job took %s to stop", time.Since(cancelled))
		}

		time.Sleep(3 * time.Hour)
		synctest.Wait()
		if got := runs.Load(); got != 1 {
			t.Fatalf("%d runs, want 1: the job ran after its context was cancelled", got)
		}
	})
}

// A run that outlasts its interval is not joined by a second one, and the
// ticks it missed are one run afterwards, not a burst.
func TestEveryNeverOverlapsItself(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g group
		ctx, cancel := context.WithCancel(context.Background())
		began := newStarts()
		var inFlight, overlaps atomic.Int32
		g.start(ctx, newPeriodic("test-overlap", time.Minute, nil, func(ctx context.Context) error {
			began.mark()
			if inFlight.Add(1) > 1 {
				overlaps.Add(1)
			}
			sleep(ctx, 150*time.Second)
			inFlight.Add(-1)
			return nil
		}, []Option{RunFirst()}))

		time.Sleep(10*time.Minute - time.Second)
		began.want(t, 0, 150*time.Second, 300*time.Second, 450*time.Second)
		if overlaps.Load() != 0 {
			t.Fatal("two runs of the same job were in flight together")
		}

		cancel()
		drained(t, &g)
	})
}

func TestEveryWaitsOneIntervalBeforeItsFirstRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g group
		ctx, cancel := context.WithCancel(context.Background())
		began := newStarts()
		g.start(ctx, newPeriodic("test-tick-first", time.Minute, nil, func(context.Context) error {
			began.mark()
			return nil
		}, nil))

		time.Sleep(time.Minute - time.Nanosecond)
		began.want(t)
		time.Sleep(time.Nanosecond)
		began.want(t, time.Minute)
		time.Sleep(2 * time.Minute)
		began.want(t, time.Minute, 2*time.Minute, 3*time.Minute)

		cancel()
		drained(t, &g)
	})
}

func TestRunFirstRunsBeforeTheFirstWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g group
		ctx, cancel := context.WithCancel(context.Background())
		began := newStarts()
		g.start(ctx, newPeriodic("test-run-first", time.Minute, nil, func(context.Context) error {
			began.mark()
			return nil
		}, []Option{RunFirst()}))

		began.want(t, 0)
		time.Sleep(2 * time.Minute)
		began.want(t, 0, time.Minute, 2*time.Minute)

		cancel()
		drained(t, &g)
	})
}

// EveryFunc asks for the wait every round, and counts it from the end of the
// run before.
func TestEveryFuncAsksForEachWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g group
		ctx, cancel := context.WithCancel(context.Background())
		began := newStarts()
		var asked atomic.Int64
		wait := func() time.Duration { return time.Duration(asked.Add(1)) * 10 * time.Second }
		g.start(ctx, newPeriodic("test-func", 0, wait, func(context.Context) error {
			began.mark()
			time.Sleep(5 * time.Second)
			return nil
		}, nil))

		time.Sleep(time.Minute + 30*time.Second)
		// 10s in; then 20s after that run's end at 15s; then 30s after 40s.
		began.want(t, 10*time.Second, 35*time.Second, 70*time.Second)

		cancel()
		drained(t, &g)
	})
}

func TestJobsReportsHowRunsEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const name = "test-stats"
		var g group
		ctx, cancel := context.WithCancel(context.Background())
		var runs atomic.Int32
		g.start(ctx, newPeriodic(name, time.Minute, nil, func(context.Context) error {
			if runs.Add(1) == 3 {
				return errors.New("the third run fails")
			}
			return nil
		}, nil))

		// Listed from the start, so "never ran" is a row and not an absence.
		before := stat(name)
		if !slices.ContainsFunc(Jobs(), func(job JobStat) bool { return job.Name == name }) {
			t.Fatal("a started job is not in Jobs before its first run")
		}

		time.Sleep(2 * time.Minute)
		synctest.Wait()
		second := time.Now()
		time.Sleep(time.Minute)
		synctest.Wait()

		after := stat(name)
		if ok, failed := after.OK-before.OK, after.Errors-before.Errors; ok != 2 || failed != 1 {
			t.Fatalf("counted %d ok and %d failed, want 2 and 1", ok, failed)
		}
		if !after.LastSuccess.Equal(second) {
			t.Fatalf("last success is %s, want the second run at %s: a failed run moved it", after.LastSuccess, second)
		}

		cancel()
		drained(t, &g)
	})
}

// A run that returns the context's error because the process is going down is
// not a failure of the job.
func TestAShutdownIsNotCountedAsAFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const name = "test-shutdown"
		before := stat(name)
		var g group
		ctx, cancel := context.WithCancel(context.Background())
		g.start(ctx, newPeriodic(name, time.Minute, nil, func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}, []Option{RunFirst()}))
		synctest.Wait()

		cancel()
		drained(t, &g)
		if after := stat(name); after.Errors != before.Errors {
			t.Fatalf("%d failures counted for a run that shutdown interrupted", after.Errors-before.Errors)
		}
	})
}

func TestEveryRefusesANonPositiveInterval(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("Every accepted an interval of zero; a ticker would have panicked inside the job instead")
		}
	}()
	Every(context.Background(), "test-zero", 0, func(context.Context) error { return nil })
}
