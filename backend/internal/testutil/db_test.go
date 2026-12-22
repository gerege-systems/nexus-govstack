/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package testutil

import (
	"runtime"
	"strings"
	"testing"
)

// recorder stands in for *testing.T: it notes a Skip or a Fatal and stops the
// goroutine the way testing does, so the code after the call never runs.
type recorder struct {
	testing.TB
	skipped, failed string
	cleanups        []func()
}

func (r *recorder) Helper()           {}
func (r *recorder) Cleanup(f func())  { r.cleanups = append(r.cleanups, f) }
func (r *recorder) Skip(args ...any)  { r.skipped = sprint(args); runtime.Goexit() }
func (r *recorder) Fatal(args ...any) { r.failed = sprint(args); runtime.Goexit() }

func sprint(args []any) string {
	var b strings.Builder
	for _, a := range args {
		if s, ok := a.(string); ok {
			b.WriteString(s)
		}
	}
	return b.String()
}

// run calls f with a recorder on its own goroutine and returns the recorder.
func run(f func(testing.TB)) *recorder {
	r := &recorder{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f(r)
	}()
	<-done
	for _, c := range r.cleanups {
		c()
	}
	return r
}

func TestDSNSkipsWhenUnset(t *testing.T) {
	t.Setenv("TEST_DATABASE_URL", "")
	t.Setenv("TEST_DATABASE_REQUIRED", "")
	r := run(func(tb testing.TB) { DSN(tb) })
	if r.skipped == "" || r.failed != "" {
		t.Fatalf("skipped=%q failed=%q, want a skip and no failure", r.skipped, r.failed)
	}
}

func TestDSNFailsWhenRequiredAndUnset(t *testing.T) {
	t.Setenv("TEST_DATABASE_URL", "")
	t.Setenv("TEST_DATABASE_REQUIRED", "1")
	r := run(func(tb testing.TB) { DSN(tb) })
	if r.failed == "" || !strings.Contains(r.failed, "TEST_DATABASE_URL") {
		t.Fatalf("failed=%q, want a failure naming TEST_DATABASE_URL", r.failed)
	}
}

func TestDSNReturnsTheURL(t *testing.T) {
	t.Setenv("TEST_DATABASE_URL", "postgres://x")
	t.Setenv("TEST_DATABASE_REQUIRED", "")
	var got string
	r := run(func(tb testing.TB) { got = DSN(tb) })
	if got != "postgres://x" || r.skipped != "" || r.failed != "" {
		t.Fatalf("DSN = %q (skipped=%q failed=%q), want postgres://x and neither", got, r.skipped, r.failed)
	}
}

func TestDBFailsWhenRequiredAndUnreachable(t *testing.T) {
	t.Setenv("TEST_DATABASE_URL", "postgres://u:p@127.0.0.1:1/x?sslmode=disable&connect_timeout=2")
	t.Setenv("TEST_DATABASE_REQUIRED", "1")
	r := run(func(tb testing.TB) { DB(tb) })
	if r.failed == "" {
		t.Fatalf("skipped=%q, want a failure for an unreachable required database", r.skipped)
	}
}

func TestSkipFailsWhenRequired(t *testing.T) {
	t.Setenv("TEST_DATABASE_REQUIRED", "1")
	r := run(func(tb testing.TB) { Skip(tb, "row-level isolation is not installed") })
	if r.failed != "row-level isolation is not installed" || r.skipped != "" {
		t.Fatalf("skipped=%q failed=%q, want the message as a failure", r.skipped, r.failed)
	}
}

func TestSkipSkipsOtherwise(t *testing.T) {
	t.Setenv("TEST_DATABASE_REQUIRED", "")
	r := run(func(tb testing.TB) { Skip(tb, "row-level isolation is not installed") })
	if r.skipped == "" || r.failed != "" {
		t.Fatalf("skipped=%q failed=%q, want a skip", r.skipped, r.failed)
	}
}
