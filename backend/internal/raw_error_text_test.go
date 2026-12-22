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

// An error's own words in an answer.
//
// err.Error() is whatever the failing layer chose to say: PostgreSQL names the
// table and the constraint, an HTTP client names the host it could not reach,
// a provider says what it thinks of our credentials. None of that is the
// caller's to read, and a handler that hands it over is one line shorter than
// the right one. The right one logs the error and answers in words this
// codebase wrote (httpx.ServerError for a 500, a fixed sentence otherwise).
//
// The rule, measured on the syntax tree of every non-test file under
// internal/ and pkg/:
//
//   - a call that writes the response (responseWriters) must not be given
//     err.Error(), anywhere in its arguments;
//   - a call that builds a refusal whose words are sent as written
//     (refusalConstructors) must not be given err.Error(), nor err itself as
//     an argument — that is the same text arriving through a %v.
//
// "err" is the variable literally named err. A refusal held in a variable of
// its own — a sentinel (ErrSlugTaken.Error()), or a typed refusal taken out
// with errors.As (visible.Error(), invalid.Error()) — is words somebody wrote
// for the caller and passes; so the fix for a hit is usually to name the
// sentinel instead of the error that matched it.
//
// What it cannot see: an error's text that reaches an answer through a
// variable, a struct field or a helper not listed here. Like
// TestEveryServerErrorSaysWhy, it is a ratchet for the common shape.

// responseWriters are the calls whose arguments become the answer.
var responseWriters = map[string]bool{
	"httpx.Error": true, "httpx.ErrorCode": true, "httpx.JSON": true,
	"nexus.Error": true, "nexus.ErrorCode": true, "nexus.JSON": true,
	"http.Error": true, "http.Redirect": true,
	"writeOAuthError": true,
}

// refusalConstructors build an error whose message a handler sends verbatim.
var refusalConstructors = map[string]bool{
	"invalid": true, "badRequest": true,
	"Invalid": true, "Conflict": true, "NotFound": true,
	"operator.Invalid": true, "operator.Conflict": true, "operator.NotFound": true,
	"BadRequest": true, "ai.BadRequest": true,
	"NewSignInError": true, "auth.NewSignInError": true,
}

// errorTextInAnswers are the places that do hand err's text to the caller,
// each with why that text is this codebase's own. Keyed by file (relative to
// backend/) and function. An entry nobody needs any more fails the test until
// it is deleted.
var errorTextInAnswers = map[string]string{
	"internal/domain/auth/handlers.go: ReportSessionFailure":       "ErrWorkspaceSuspended with the operator's stated reason, or ErrNotLaunched",
	"internal/domain/emailverify/emailverify.go: NormalizeEmail":   "mailrail.PlainAddress's four fixed refusals of the address the caller typed",
	"internal/domain/me/handlers.go: HandleWorkspaceDeletion":      "ErrNotFounder, ErrAlreadyScheduled",
	"internal/domain/me/failures.go: workFailure":                  "errWorkInvalid, built by invalid() from this package's own sentences — which this test keeps err out of",
	"internal/domain/oauthserver/token.go: grantClientCredentials": "resolveScopes: the scope the client asked for and may not have",
}

func TestNoAnswerCarriesARawErrorText(t *testing.T) {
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
				if call, ok := n.(*ast.CallExpr); ok && carriesErrText(call) {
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
		if _, ok := errorTextInAnswers[key]; !ok {
			unexplained = append(unexplained, places...)
		}
	}
	sort.Strings(unexplained)
	if len(unexplained) > 0 {
		t.Errorf("these hand an error's own text to the caller:\n  %s\n"+
			"Log the error and answer in fixed words: httpx.ServerError(w, r, err, message) for a 500, "+
			"httpx.Error(w, status, \"a sentence written here\") otherwise. Where the error is a refusal "+
			"written for the caller, name it — ErrSomething.Error(), or the typed refusal errors.As gave "+
			"you — instead of err, or list the function in errorTextInAnswers with the reason.",
			strings.Join(unexplained, "\n  "))
	}

	var stale []string
	for key := range errorTextInAnswers {
		if len(found[key]) == 0 {
			stale = append(stale, key)
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Errorf("errorTextInAnswers lists places that no longer hand err's text to the caller; delete them:\n  %s",
			strings.Join(stale, "\n  "))
	}
}

// carriesErrText reports whether a call is one of the listed ones and is given
// the text of the variable named err.
func carriesErrText(call *ast.CallExpr) bool {
	callee := calleeName(call)
	writes, refuses := responseWriters[callee], refusalConstructors[callee]
	if !writes && !refuses {
		return false
	}
	for _, arg := range call.Args {
		if refuses {
			if ident, ok := arg.(*ast.Ident); ok && ident.Name == "err" {
				return true
			}
		}
		if mentionsErrText(arg) {
			return true
		}
	}
	return false
}

// mentionsErrText reports whether an expression contains err.Error().
func mentionsErrText(expr ast.Expr) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 0 {
			return !found
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Error" {
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == "err" {
				found = true
			}
		}
		return !found
	})
	return found
}
