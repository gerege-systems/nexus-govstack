/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package reloader

import (
	"maps"
	"slices"
	"sync"
)

// Registry is the other half settings and credentials had each written out:
// every name this build declares, in Go, with its spec.
//
// Registration happens in init functions and package variables, but a module
// constructed later (a distribution's main, a test) may register while a
// request is already reading. The lock makes that safe rather than a rule
// somebody has to remember. The zero value is ready to use.
type Registry[S any] struct {
	mu    sync.RWMutex
	specs map[string]S
}

// Add declares name, reporting false if it already was. Validating the spec is
// the caller's: each store has its own idea of a mistake.
func (r *Registry[S]) Add(name string, spec S) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, taken := r.specs[name]; taken {
		return false
	}
	if r.specs == nil {
		r.specs = map[string]S{}
	}
	r.specs[name] = spec
	return true
}

// Delete forgets name. For tests that register and must clean up after.
func (r *Registry[S]) Delete(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.specs, name)
}

// Len is how many names are declared, for sizing.
func (r *Registry[S]) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.specs)
}

// Lookup returns a declared spec.
func (r *Registry[S]) Lookup(name string) (S, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	spec, known := r.specs[name]
	return spec, known
}

// All returns every declared spec, ordered by name.
func (r *Registry[S]) All() []S {
	r.mu.RLock()
	defer r.mu.RUnlock()
	specs := make([]S, 0, len(r.specs))
	for _, name := range slices.Sorted(maps.Keys(r.specs)) {
		specs = append(specs, r.specs[name])
	}
	return specs
}
