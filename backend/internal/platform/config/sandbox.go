/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package config

import "os"

// Sandbox is where developers try the building blocks (internal/domain/sandbox).
type Sandbox struct {
	// URL is where developers call the blocks: SANDBOX_URL/<block>.
	URL string
	// Blocks says where the platform reaches them: messaging=http://host:8080,…
	Blocks string
	// Key is what the blocks know the platform by (BLOCK_ISSUER_KEY there).
	Key string
}

// SandboxFromEnv reads the sandbox's settings. All empty is a deployment
// without one.
func SandboxFromEnv() Sandbox {
	return Sandbox{URL: os.Getenv("SANDBOX_URL"), Blocks: os.Getenv("SANDBOX_BLOCKS"), Key: os.Getenv("SANDBOX_ISSUER_KEY")}
}
