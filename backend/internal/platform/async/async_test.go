package async

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWaitReturnsOnceTrackedWorkFinishes(t *testing.T) {
	var g group
	release := make(chan struct{})
	g.goTracked("test-task", func() { <-release })

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := g.wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait returned %v while a task was still running", err)
	}

	close(release)
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	if err := g.wait(ctx2); err != nil {
		t.Fatalf("wait after the task finished: %v", err)
	}
}

// A drain that timed out must not make the next Go unsafe: with a WaitGroup
// this raced (and could panic) because the abandoned Wait was still parked.
func TestGoAfterATimedOutWaitIsSafe(t *testing.T) {
	var g group
	release := make(chan struct{})
	g.goTracked("slow", func() { <-release })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	if err := g.wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait returned %v while a task was still running", err)
	}

	for range 50 {
		g.goTracked("late", func() {})
	}
	close(release)
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	if err := g.wait(ctx2); err != nil {
		t.Fatalf("wait after late work: %v", err)
	}

	// And the group is reusable from zero.
	g.goTracked("again", func() {})
	if err := g.wait(ctx2); err != nil {
		t.Fatalf("wait after reuse: %v", err)
	}
}

func TestAPanicStillReleasesTheWait(t *testing.T) {
	var g group
	g.goTracked("panicking-task", func() { panic("boom") })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := g.wait(ctx); err != nil {
		t.Fatalf("a panicking task kept wait blocked: %v", err)
	}
}

func TestDaemonIsNotWaitedFor(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	Daemon("forever", func() { <-block })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := Wait(ctx); err != nil {
		t.Fatalf("Wait blocked on a daemon: %v", err)
	}
}
