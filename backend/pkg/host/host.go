/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package host runs a Gerege Nexus platform with a distribution's own
// modules. It is the public door to internal/server, which assembles the
// process; a distribution's main calls Run and nothing else.
package host

import "github.com/gerege-systems/nexus-govstack/backend/internal/server"

// Options is what a distribution varies: its modules, its default apps and
// its version. Everything else is read from the environment.
type Options = server.Options

// Run starts the platform and blocks until it is asked to stop.
func Run(opts Options) error { return server.Run(opts) }
