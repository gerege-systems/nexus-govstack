/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package internal_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Background work starts in one place.
//
// internal/platform/async is where a goroutine gets the two things a bare `go`
// does not have: a recover, so a panic in background work is a log line rather
// than the end of the process, and a place in the count that shutdown waits on
// before the pool is closed underneath it. The rule was a convention until four
// goroutines were found outside it — the first stamp of a signing ceremony
// among them, running a PDF library over a citizen's upload — so it is a test
// now: a `go` statement in non-test code anywhere in this module, other than in
// that package, fails here.
//
// Test files are left alone: a test that panics should fail loudly, and its
// goroutines end with it.

// asyncPackage is the one directory that may start a goroutine itself.
const asyncPackage = "internal/platform/async"

// bareGoroutines are the `go` statements that are meant, as "file: function"
// from the module root, each with why async.Go does not fit.
//
// An entry here should feel like a decision. One that no longer matches a `go`
// statement fails the test too, so the list cannot outlive its reasons.
var bareGoroutines = map[string]string{
	"internal/platform/eid/sign/pdf.go: boundedPDFWork": "the recover is its own and is the point: the panic has to reach the " +
		"waiting caller as that request's error, which async's log-and-drop cannot do; and it is abandoned on a timeout " +
		"by design, so shutdown must not wait on it (its callers are the ones tracked)",
}

func TestGoroutinesStartThroughAsync(t *testing.T) {
	found := map[string]token.Position{}
	inspectNonTestCode(t, func(key string, node ast.Node, at token.Position) {
		if _, ok := node.(*ast.GoStmt); ok {
			found[key] = at
		}
	})
	reportUnlisted(t, found, bareGoroutines, "starts a goroutine itself",
		"starts a goroutine with a bare `go`.\nStart it with async.Go — or async.Daemon for a "+
			"sweep with no context that lives as long as the process — so that a panic in it is logged instead of "+
			"ending the process and shutdown waits for it. If neither fits, say why in bareGoroutines.")
}

// A periodic job is not written by hand either.
//
// async.Go recovers once, around everything it was given. Around a ticker loop
// that is one panic in one iteration, one log line, and the job gone for the
// life of the process — a session purge, a stamp retry, a deletion sweep — with
// nothing saying so. async.Every recovers each run and counts it, so a ticker
// in non-test code outside that package fails here.
//
// A ticker is what this can see cheaply, and what nearly every such loop was
// written with. A loop that waits on time.After or time.Sleep is not seen —
// those calls are in every retry and backoff — so the two that remain are named
// here instead: security.IPRateLimiter.cleanupVisitors (an async.Daemon, for
// the reason given for memo below) and cmd/package-runner's main (the
// process's own foreground loop: a panic ends the process, loudly, and its
// supervisor starts it again).

// handWrittenTickers are the tickers that are meant, as "file: function" from
// the module root, each with why async.Every does not fit. As with
// bareGoroutines, an entry that no longer matches a ticker fails the test.
var handWrittenTickers = map[string]string{
	"internal/platform/live/live.go: Handler": "not a job: one request's heartbeat, a comment written into its own " +
		"open stream so a proxy keeps it; it ends with the request",
	"internal/platform/dbguard/dbguard.go: ProbeUntilEnabled": "not a job: it probes until the guard is on and then " +
		"returns, and Every has no way to end a job from inside it",
	"internal/platform/cache/memo/memo.go: sweepForever": "an async.Daemon, one per cache, with no context to stop it: " +
		"Every is tracked, so every shutdown would wait out its drain deadline on it; and the sweep is a map delete " +
		"under a lock, with nothing in it to recover from",
	"internal/server/modulejobs/modulejobs.go: Start": "what Every was modelled on: each run of a module's job is " +
		"already recovered, bounded, counted (module_job_runs_total) and recorded in platform.module_jobs, and most " +
		"ticks are another replica's turn rather than a run",
}

func TestPeriodicJobsRunThroughAsyncEvery(t *testing.T) {
	found := map[string]token.Position{}
	inspectNonTestCode(t, func(key string, node ast.Node, at token.Position) {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return
		}
		fn, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || (fn.Sel.Name != "NewTicker" && fn.Sel.Name != "Tick") {
			return
		}
		if pkg, ok := fn.X.(*ast.Ident); ok && pkg.Name == "time" {
			found[key] = at
		}
	})
	reportUnlisted(t, found, handWrittenTickers, "keeps a ticker of its own",
		"makes a ticker.\nRun the job with async.Every — or async.EveryFunc when the wait is not one fixed "+
			"interval — so that a panic in one run does not end the job and its last success is exported. "+
			"If neither fits, say why in handWrittenTickers.")
}

// inspectNonTestCode calls visit for every node of every non-test file in the
// module outside internal/platform/async, with the "file: function" it is in.
func inspectNonTestCode(t *testing.T, visit func(key string, node ast.Node, at token.Position)) {
	t.Helper()
	root := ".." // the module root: this test runs in backend/internal
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err //nolint:wrapcheck // walk errors are reported as they are
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err //nolint:wrapcheck
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			if entry.Name() == "testdata" || rel == asyncPackage {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err //nolint:wrapcheck
		}
		for _, decl := range file.Decls {
			// A function literal in a package-level var has no function to be named after.
			name := "(package level)"
			if fn, ok := decl.(*ast.FuncDecl); ok {
				name = fn.Name.Name
			}
			ast.Inspect(decl, func(node ast.Node) bool {
				if node != nil {
					visit(rel+": "+name, node, fset.Position(node.Pos()))
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk the module: %v", err)
	}
}

// reportUnlisted fails for every key found that meant does not list, and for
// every entry of meant that nothing matches any more.
func reportUnlisted(t *testing.T, found map[string]token.Position, meant map[string]string, kept, broken string) {
	t.Helper()
	keys := make([]string, 0, len(found))
	for key := range found {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if reason, ok := meant[key]; ok {
			t.Logf("%s %s — %s", key, kept, reason)
			continue
		}
		t.Errorf("%s (line %d) %s", key, found[key].Line, broken)
	}
	for key := range meant {
		if _, still := found[key]; !still {
			t.Errorf("the allow-list names %q, which nothing matches any more; delete the entry", key)
		}
	}
}
