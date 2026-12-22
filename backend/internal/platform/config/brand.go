package config

import (
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
)

// defaultBrandName is what this platform calls itself when nobody has said
// otherwise. It is a default rather than a constant used directly: a name
// written into the code is a name the image carries, and an image that carries
// its own name cannot be deployed under somebody else's.
const defaultBrandName = "Gerege Nexus"

// defaultBrandShortName is the default brand as a person says it in a sentence.
const defaultBrandShortName = "Nexus"

// BrandName is the product name a deployment answers to.
//
// The same argument as SelfOrigin's, one level up. An address baked into a
// build ties the image to one host; a *name* baked into a build ties it to one
// customer, and Level 1 of the ecosystem strategy — one image, a different
// .env, a hundred deployments — needs neither to be true. So the name is read
// from the environment, and the value here is only what an unset variable
// means.
//
// BRAND_NAME is read by the browser app as well (frontends/modern/src/shared/brand.ts). The
// two are halves of one setting: a deployment that renames only one of them has
// a sign-in screen and an e-ID prompt that disagree about which product the
// person is standing in front of.
//
// What the backend does with it is small and deliberate. This is an API, so
// almost nothing it emits is prose; the two places the name reaches a human are
// the message shown when linking a verified e-ID identity fails, and the relying
// party name e-ID puts in front of the citizen when it asks them to
// approve a request. Everything else visible is the browser app's.
func BrandName() string {
	// A platform setting now (settings.BrandName), so a deployment can be
	// renamed from /admin. The setting reads the same variable when
	// nobody has: what changed is that somebody can, not where the value comes
	// from on a deployment whose administrator never sets it.
	if name := strings.TrimSpace(settings.Get(settings.BrandName)); name != "" {
		return name
	}
	return defaultBrandName
}

// BrandShortName is the name as a person says it in a sentence: «send it to
// Nexus». The short form belongs to the default brand alone; a deployment
// under its own name is spoken by that name, whole. The browser app's page
// that quotes the sentence (frontends/modern/src/shared/brand.ts, spokenName) makes
// the same split, so the word a person is told to say is one the MCP tool's
// description (internal/domain/me/received.go) tells the assistant to
// listen for.
func BrandShortName() string {
	if name := BrandName(); name != defaultBrandName {
		return name
	}
	return defaultBrandShortName
}
