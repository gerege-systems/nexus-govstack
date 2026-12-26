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

// places are the parts of the web a platform can be made of, in the order the
// header has them: the first one is its front page.
var places = []string{"assistant", "apps", "keys"}

// Places says which of them this platform shows (PLATFORM_PLACES, such as
// "keys" for one where developers take trial keys and nothing else). Unset is
// the assistant and the apps. It is what people see, not who may do what: the
// API answers the same everywhere.
func Places() []string {
	asked := strings.FieldsFunc(os.Getenv("PLATFORM_PLACES"), func(r rune) bool { return r == ',' || r == ' ' })
	shown := []string{}
	for _, place := range places {
		for _, name := range asked {
			if name == place {
				shown = append(shown, place)
				break
			}
		}
	}
	if len(shown) == 0 {
		return []string{"assistant", "apps"}
	}
	return shown
}

// DocsURL is where this platform's documents are (DOCS_URL), an https address
// or a path here; empty, or anything else, is a platform without that link.
func DocsURL() string {
	at := strings.TrimSpace(os.Getenv("DOCS_URL"))
	if strings.HasPrefix(at, "https://") || strings.HasPrefix(at, "/") && !strings.HasPrefix(at, "//") {
		return at
	}
	return ""
}
