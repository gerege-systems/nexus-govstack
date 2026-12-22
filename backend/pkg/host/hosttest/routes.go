/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package hosttest renders a router's table for a golden-file test.
//
// pkg/host keeps its own route table in testdata/routes.txt; a distribution
// that builds its router from host plus its own modules wants the same check
// over the table it actually serves:
//
//	got := hosttest.RenderRoutes(router)
//	// compare with testdata/routes.txt, rewrite it under -update
package hosttest

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"
)

// Route is one line of the table. Method is "ANY" when the pattern is mounted
// for every method chi routes — r.Handle or r.Mount — which is one fact and was
// ten near-identical lines.
type Route struct {
	Method  string
	Pattern string
}

func (r Route) String() string { return r.Method + " " + r.Pattern }

// Routes walks the router and returns its table, sorted, with all-method
// mounts collapsed to ANY.
func Routes(router chi.Routes) ([]Route, error) {
	methods := map[string]map[string]bool{}
	err := chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if methods[route] == nil {
			methods[route] = map[string]bool{}
		}
		methods[route][method] = true
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk routes: %w", err)
	}
	all := allMethods()
	var out []Route
	for pattern, set := range methods {
		if coversAll(set, all) {
			out = append(out, Route{Method: "ANY", Pattern: pattern})
			continue
		}
		for method := range set {
			out = append(out, Route{Method: method, Pattern: pattern})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out, nil
}

// RenderRoutes is Routes, one route per line, newline-terminated.
func RenderRoutes(router chi.Routes) (string, error) {
	routes, err := Routes(router)
	if err != nil {
		return "", err
	}
	lines := make([]string, len(routes))
	for i, route := range routes {
		lines[i] = route.String()
	}
	return strings.Join(lines, "\n") + "\n", nil
}

// allMethods is what chi mounts a Handle for, asked of chi itself so a chi
// that adds a method does not leave every mount expanded again.
func allMethods() []string {
	probe := chi.NewRouter()
	probe.Handle("/", http.NotFoundHandler())
	var methods []string
	_ = chi.Walk(probe, func(method, _ string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		methods = append(methods, method)
		return nil
	})
	return methods
}

func coversAll(set map[string]bool, all []string) bool {
	if len(all) == 0 || len(set) < len(all) {
		return false
	}
	for _, method := range all {
		if !set[method] {
			return false
		}
	}
	return true
}
