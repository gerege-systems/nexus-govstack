package async

import (
	"context"
	"log/slog"
	"runtime/debug"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Option adjusts when a periodic job runs. The set is what the platform's own
// loops needed when they moved here, and nothing else.
type Option func(*periodic)

// RunFirst runs the job once straight away and then on its schedule. Without
// it the first run is one wait in, as with a bare ticker.
func RunFirst() Option { return func(p *periodic) { p.runFirst = true } }

// Every runs fn every interval until ctx is cancelled.
//
// It is how a periodic job is written. The loop written by hand — Go around a
// ticker — is recovered once, around the whole loop: a panic in one iteration
// is one log line, and after it the job is gone for the life of the process
// with nothing saying so. Here each run is recovered on its own. A panic is
// logged with its stack, counted, and the job runs again at its next tick.
//
// The job is started with Go, so Wait drains it, and it returns as soon as ctx
// is cancelled rather than at its next tick. Runs never overlap: there is one
// goroutine, and ticks that fall inside a run that is still going collapse into
// one run straight after it, as they do with a time.Ticker.
//
// fn gets ctx as it is. A run that has to be bounded takes its own timeout
// from it. What fn returns is counted, not logged — the job says what went
// wrong in its own words — and Jobs reports the counts under name, which must
// be a constant of the binary: it becomes a metric label.
func Every(ctx context.Context, name string, interval time.Duration, fn func(context.Context) error, opts ...Option) {
	if interval <= 0 {
		panic("async.Every: non-positive interval for " + name)
	}
	running.start(ctx, newPeriodic(name, interval, nil, fn, opts))
}

// EveryFunc is Every for a job whose wait is not one fixed interval: a period
// an operator can change while the process runs, or a time of day. wait is
// asked before each wait, after the run before it has finished.
//
// wait runs on the job's goroutine outside the recovery fn has, so it should
// be arithmetic and nothing else.
func EveryFunc(ctx context.Context, name string, wait func() time.Duration, fn func(context.Context) error, opts ...Option) {
	running.start(ctx, newPeriodic(name, 0, wait, fn, opts))
}

// periodic is one job started with Every or EveryFunc.
type periodic struct {
	name     string
	fn       func(context.Context) error
	interval time.Duration        // Every: the ticker's period
	wait     func() time.Duration // EveryFunc: the wait before each run
	runFirst bool
	stats    *jobStats
}

func newPeriodic(name string, interval time.Duration, wait func() time.Duration, fn func(context.Context) error, opts []Option) *periodic {
	p := &periodic{name: name, fn: fn, interval: interval, wait: wait, stats: statsFor(name)}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

func (g *group) start(ctx context.Context, p *periodic) {
	g.goTracked(p.name, func() { p.loop(ctx) })
}

func (p *periodic) loop(ctx context.Context) {
	if !p.runFirst && !sleep(ctx, p.firstWait()) {
		return
	}
	if p.wait != nil {
		for ctx.Err() == nil {
			p.runOnce(ctx)
			if !sleep(ctx, p.wait()) {
				return
			}
		}
		return
	}
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		p.runOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (p *periodic) firstWait() time.Duration {
	switch {
	case p.wait != nil:
		return p.wait()
	default:
		return p.interval
	}
}

// runOnce is one run, with the recovery that keeps the next one coming.
func (p *periodic) runOnce(ctx context.Context) {
	defer func() {
		if recovered := recover(); recovered != nil {
			p.stats.panics.Add(1)
			slog.Error("periodic task panicked; it runs again on its schedule",
				"task", p.name, "panic", recovered, "stack", string(debug.Stack()))
		}
	}()
	if err := p.fn(ctx); err != nil {
		// A run cut short by shutdown did not fail.
		if ctx.Err() == nil {
			p.stats.errors.Add(1)
		}
		return
	}
	p.stats.ok.Add(1)
	p.stats.lastSuccess.Store(time.Now().UnixNano())
}

// sleep waits d and reports whether it did: false means ctx ended first.
func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// jobStats is what one job name has done since the process started. Jobs
// started under the same name share it.
type jobStats struct {
	ok, errors, panics atomic.Uint64
	lastSuccess        atomic.Int64 // Unix nanoseconds; zero before the first
}

var jobs struct {
	mu     sync.Mutex
	byName map[string]*jobStats
}

func statsFor(name string) *jobStats {
	jobs.mu.Lock()
	defer jobs.mu.Unlock()
	if stats, ok := jobs.byName[name]; ok {
		return stats
	}
	if jobs.byName == nil {
		jobs.byName = make(map[string]*jobStats)
	}
	stats := &jobStats{}
	jobs.byName[name] = stats
	return stats
}

// JobStat is what one periodic job has done since the process started.
type JobStat struct {
	Name string
	// OK, Errors and Panics count the runs that have finished, by how: fn
	// returned nil, returned an error, or panicked.
	OK, Errors, Panics uint64
	// LastSuccess is when a run last returned nil. It is the zero time until
	// one has.
	LastSuccess time.Time
}

// Jobs reports every job started with Every or EveryFunc, by name. A job is
// listed from the moment it is started, before its first run.
//
// It lives here and is exported by telemetry at scrape time, rather than being
// a metric this package writes, because telemetry already depends on this
// package.
func Jobs() []JobStat {
	jobs.mu.Lock()
	defer jobs.mu.Unlock()
	out := make([]JobStat, 0, len(jobs.byName))
	for name, stats := range jobs.byName {
		stat := JobStat{Name: name, OK: stats.ok.Load(), Errors: stats.errors.Load(), Panics: stats.panics.Load()}
		if last := stats.lastSuccess.Load(); last != 0 {
			stat.LastSuccess = time.Unix(0, last)
		}
		out = append(out, stat)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
