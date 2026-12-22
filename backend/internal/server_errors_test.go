/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package internal_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// A 500 that does not say why.
//
// The access log records that a request answered 500 and on which route; error
// tracking sees panics. Neither knows the cause, so a handler that answers 500
// and drops the error leaves an incident that can only be diagnosed by
// reproducing it. A third of the 500s in this tree were written that way —
// one line shorter than the right one, and identical to it in every review.
//
// The rule, measured on the syntax tree of every non-test file under
// internal/ and pkg/:
//
//	a statement that names a 500 (http.StatusInternalServerError, or a bare
//	500 handed to an Error/JSON/WriteHeader call) must come after a slog call
//	at Warn or above in the same block
//
// httpx.ServerError(w, r, err, message) is the one-line way to satisfy it: it
// logs against the request and answers, and names no status at the call site.
//
// What it cannot see: a 500 that arrives through a variable (a status computed
// elsewhere), and the other 5xx. It is a ratchet for the common shape, not a
// proof.

// silentServerErrors are the places that name a 500 without logging beside it,
// each with the reason. Keyed by file (relative to backend/) and function. An
// entry nobody needs any more fails the test until it is deleted.
var silentServerErrors = map[string]string{
	"internal/platform/telemetry/logging.go: RequestLogger": "a comparison, not an answer: the access log choosing its own level",
	"pkg/nexustest/http.go: Handler":                        "the test kit: the cause goes to t.Errorf, which fails the test",
	"internal/platform/httpx/httpx.go: ServerError":         "the helper itself: LogFailure logs first, at Info only when the client went away",
	"pkg/blocksdk/http.go: Broken":                          "a block's ServerError, with a code in the answer: LogFailure logs first",
}

func TestEveryServerErrorSaysWhy(t *testing.T) {
	fset := token.NewFileSet()
	found := map[string][]string{}

	for _, root := range []string{".", filepath.Join("..", "pkg")} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			// Relative to backend/, whichever root this file came from: the
			// test runs in backend/internal.
			name := filepath.ToSlash(filepath.Join("internal", path))

			var stack []ast.Node
			ast.Inspect(file, func(n ast.Node) bool {
				if n == nil {
					stack = stack[:len(stack)-1]
					return true
				}
				stack = append(stack, n)
				if names500(stack) && !loggedInBlock(stack) {
					key := name + ": " + enclosingFunc(stack)
					found[key] = append(found[key], fmt.Sprintf("%s:%d", name, fset.Position(n.Pos()).Line))
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}

	var unexplained []string
	for key, places := range found {
		if _, ok := silentServerErrors[key]; !ok {
			unexplained = append(unexplained, places...)
		}
	}
	sort.Strings(unexplained)
	if len(unexplained) > 0 {
		t.Errorf("these answer 500 without logging why:\n  %s\n"+
			"Use httpx.ServerError(w, r, err, message) — it logs the error against the request and "+
			"answers exactly as httpx.Error(w, 500, message) does — or put a slog.ErrorContext(r.Context(), …) "+
			"before the answer when the response is not a plain {\"error\": message}. Log the error, never "+
			"the request's token, password, code or address.",
			strings.Join(unexplained, "\n  "))
	}

	var stale []string
	for key := range silentServerErrors {
		if len(found[key]) == 0 {
			stale = append(stale, key)
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Errorf("silentServerErrors lists places that no longer answer 500 silently; delete them:\n  %s",
			strings.Join(stale, "\n  "))
	}
}

// names500 reports whether the node on top of the stack is a 500 being named.
func names500(stack []ast.Node) bool {
	switch v := stack[len(stack)-1].(type) {
	case *ast.SelectorExpr:
		pkg, ok := v.X.(*ast.Ident)
		return ok && pkg.Name == "http" && v.Sel.Name == "StatusInternalServerError"
	case *ast.BasicLit:
		if v.Kind != token.INT || v.Value != "500" || len(stack) < 2 {
			return false
		}
		// Only as a call's argument, and only to something that answers: 500
		// is also a row limit and a number of milliseconds.
		call, ok := stack[len(stack)-2].(*ast.CallExpr)
		if !ok {
			return false
		}
		callee := calleeName(call)
		return strings.Contains(callee, "Error") || strings.Contains(callee, "JSON") || strings.Contains(callee, "WriteHeader")
	}
	return false
}

// loggedInBlock reports whether an earlier statement of the block holding the
// 500 is a slog call at Warn or above. The block is the innermost one — a
// branch — so a log line in another branch does not count.
func loggedInBlock(stack []ast.Node) bool {
	for i := len(stack) - 1; i >= 1; i-- {
		stmt, ok := stack[i].(ast.Stmt)
		if !ok {
			continue
		}
		var list []ast.Stmt
		switch parent := stack[i-1].(type) {
		case *ast.BlockStmt:
			list = parent.List
		case *ast.CaseClause:
			list = parent.Body
		case *ast.CommClause:
			list = parent.Body
		default:
			continue
		}
		for _, earlier := range list {
			if earlier == stmt {
				return false
			}
			if expr, ok := earlier.(*ast.ExprStmt); ok {
				if call, ok := expr.X.(*ast.CallExpr); ok {
					switch calleeName(call) {
					case "slog.Error", "slog.ErrorContext", "slog.Warn", "slog.WarnContext":
						return true
					}
				}
			}
		}
		return false
	}
	return false
}

func calleeName(call *ast.CallExpr) string {
	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr:
		if x, ok := fn.X.(*ast.Ident); ok {
			return x.Name + "." + fn.Sel.Name
		}
		return fn.Sel.Name
	case *ast.Ident:
		return fn.Name
	}
	return ""
}

func enclosingFunc(stack []ast.Node) string {
	for i := len(stack) - 1; i >= 0; i-- {
		if decl, ok := stack[i].(*ast.FuncDecl); ok {
			return decl.Name.Name
		}
	}
	return "(package level)"
}
