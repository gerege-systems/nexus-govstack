/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package config

import (
	"os"
	"strings"
)

// SetupSecret is what the first administrator's setup code is derived from
// (auth.SetupCode): SSO_DEFAULT_CLIENT_SECRET, which production cannot start
// without. Empty outside production when it is not set.
func SetupSecret() string { return strings.TrimSpace(os.Getenv("SSO_DEFAULT_CLIENT_SECRET")) }
