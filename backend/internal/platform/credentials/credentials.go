/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package credentials holds the keys a deployment reaches other systems with,
// so that setting one does not mean editing a file on a server.
//
// It is the deliberate other half of internal/platform/settings. That package
// refuses to hold a secret — there is no secret Kind, and Register panics on a
// key that merely reads like one — and the reason it gives is sound: an
// interface that can edit a credential is an interface that can point this
// platform at somebody else's database. Nothing here weakens that. What is
// here instead is the same problem answered with the protections the answer
// actually needs, kept away from the settings table so that neither set of
// rules has to be loosened to accommodate the other:
//
//   - **Sealed at rest.** A value is AES-256-GCM before it reaches a column,
//     under the deployment's own key. A database backup is not a list of
//     somebody's API keys, and a deployment with no key configured cannot save
//     one at all rather than saving it in the clear.
//   - **Write-only.** No route returns a value, and this package offers no way
//     to ask for one over HTTP. What a screen may see is a name, a
//     description, whether it is set, where the value came from and the last
//     four characters — enough to tell two keys apart and to know a rotation
//     landed, and not enough to use.
//   - **Every name declared in Go.** As with settings, the table holds values
//     and never names: a row nothing registered is ignored, so writing to the
//     table directly cannot introduce a credential the code would then use.
//   - **The environment still wins by default.** A deployment that sets the
//     variable and never sets one in /admin behaves exactly as it did. A value
//     an administrator stores takes precedence, because somebody chose it more
//     recently and more deliberately — the same rule settings follows.
package credentials

import (
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/reloader"
)

// Spec declares one credential.
type Spec struct {
	// Name is what the admin API and the table call it: dotted, lower case.
	Name string `json:"name"`
	// Env is the variable it falls back to, and the one a deployment that
	// never sets one in /admin keeps using.
	Env string `json:"env"`
	// Description is shown beside the field. Say what stops working without
	// it, because that is what the operator is trying to decide.
	Description string `json:"description"`
	// Docs is where the key is obtained, when there is somewhere to send
	// somebody. Empty for a credential this ecosystem issues by hand.
	Docs string `json:"docs,omitempty"`
}

// registry is every credential this build knows about, guarded for the same
// reason settings' is: registration is init-time by convention, not by force.
var registry reloader.Registry[Spec]

// Register declares a credential. It panics on a mistake, because every call is
// a package variable or an init: a build that would silently ignore a
// credential is worse than one that will not start.
func Register(spec Spec) {
	name := strings.TrimSpace(spec.Name)
	switch {
	case name == "":
		panic("credentials: a credential needs a name")
	case strings.TrimSpace(spec.Env) == "":
		panic("credentials: " + name + " needs the environment variable it falls back to")
	}
	if !registry.Add(name, spec) {
		panic("credentials: " + name + " is registered twice")
	}
}

// registryLen is how many credentials are registered, for sizing.
func registryLen() int { return registry.Len() }

// Lookup returns a registered spec.
func Lookup(name string) (Spec, bool) { return registry.Lookup(name) }

// All returns every registered credential, by name.
func All() []Spec { return registry.All() }

// hint is the last four characters of a value, which is what a screen may show.
//
// Four, and only of something long enough that four does not give it away: a
// six-character secret shown four characters at a time is a secret with two
// characters left to guess.
func hint(value string) string {
	runes := []rune(value)
	if len(runes) < 12 {
		return ""
	}
	return string(runes[len(runes)-4:])
}
