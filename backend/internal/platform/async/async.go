// Package async starts supervised background work.
package async

import (
	"context"
	"log/slog"
	"runtime/debug"
	"sync"
)

// running counts the goroutines started with Go, so a shutdown can wait for
// work already in flight — an audit write, an invalidation publish — before the
// pool it uses is closed underneath it.
var running group

// group tracks goroutines like a sync.WaitGroup, but may be added to while a
// Wait that gave up is still around. A WaitGroup may not: its Wait has to be
// abandoned in a goroutine to honour a deadline, and an Add racing that
// goroutine is a data race and can panic ("WaitGroup is reused before previous
// Wait has returned") — which is what a publish after a timed-out drain did.
type group struct {
	mu sync.Mutex
	n  int
	// idle is closed when n drops to zero and replaced when it rises from zero.
	idle chan struct{}
}

func (g *group) add() {
	g.mu.Lock()
	if g.n == 0 {
		g.idle = make(chan struct{})
	}
	g.n++
	g.mu.Unlock()
}

func (g *group) done() {
	g.mu.Lock()
	g.n--
	if g.n == 0 {
		close(g.idle)
	}
	g.mu.Unlock()
}

func (g *group) goTracked(name string, fn func()) {
	g.add()
	go func() {
		defer g.done()
		run(name, fn)
	}()
}

// wait leaves nothing behind when ctx ends first: it selects on a channel
// rather than parking a goroutine on the counter.
func (g *group) wait(ctx context.Context) error {
	g.mu.Lock()
	if g.n == 0 {
		g.mu.Unlock()
		return nil
	}
	idle := g.idle
	g.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Go starts fn in a goroutine and prevents a panic in background work from
// terminating the process. name must identify the operation in logs.
//
// The goroutine is tracked: Wait blocks until it returns. fn must therefore
// return once its context is cancelled; a loop that lives as long as the
// process and takes no context belongs in Daemon instead.
//
// The recovery is around fn as a whole, so it is not for a job that repeats:
// a panic in one iteration would be its last. That is Every.
func Go(name string, fn func()) {
	running.goTracked(name, fn)
}

// Daemon starts fn like Go but does not track it. It is for sweeps that have
// no context and run for the life of the process, which Wait would otherwise
// sit out to its deadline on every shutdown.
func Daemon(name string, fn func()) {
	go run(name, fn)
}

func run(name string, fn func()) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("background task panicked", "task", name, "panic", recovered, "stack", string(debug.Stack()))
		}
	}()
	fn()
}

// Wait blocks until every goroutine started with Go has returned, or ctx is
// done. It reports ctx's error when it gave up waiting.
func Wait(ctx context.Context) error {
	return running.wait(ctx)
}
