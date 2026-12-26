package main

import (
	"slices"
	"strings"
)

// levels are eIDAS's levels of assurance, the weakest first. A client names the
// weakest it takes in acr_values. One that names none gets the highest.
var levels = []string{levelLow, levelSubstantial, levelHigh}

const (
	levelLow         = "low"
	levelSubstantial = "substantial"
	levelHigh        = "high"
)

// enough reports whether what was proven will do where wanted is needed.
func enough(proven, wanted string) bool {
	return slices.Index(levels, proven) >= slices.Index(levels, wanted)
}

// weakest is the lowest level that list names, "" when it names none.
func weakest(list []string) string {
	for _, l := range levels {
		if slices.Contains(list, l) {
			return l
		}
	}
	return ""
}

// level is what this request takes at least. acr_values comes through the
// person's own browser, so it cannot ask for less than the client is registered
// for. byLevel says that the client speaks of levels, and is answered with one;
// the others are answered with GovStack's class, as ever.
func (c *client) level(acrValues string) (level string, byLevel bool) {
	asked, floor := weakest(strings.Fields(acrValues)), weakest(c.acrs)
	if floor == "" {
		floor = levelHigh
	}
	switch {
	case asked == "":
		return levelHigh, false
	case !enough(asked, floor):
		return floor, true
	}
	return asked, true
}
