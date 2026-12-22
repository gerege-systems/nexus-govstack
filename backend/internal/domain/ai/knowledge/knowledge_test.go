package knowledge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const root = "../../../../.."

// The shipped pack is what the checkout says now: a doc, a route or a
// setting changed without `go run ./cmd/knowledge-pack` fails here, so the assistant
// never answers from a stale copy.
func TestThePackIsTheCheckoutsKnowledge(t *testing.T) {
	if _, err := os.Stat(filepath.Join(root, "docs")); err != nil {
		t.Skip("no docs beside this module (a distribution's build)")
	}
	built, err := Build(root)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(built)
	got, _ := json.Marshal(Chunks())
	if string(want) != string(got) {
		t.Fatalf("pack.json is stale (%d passages built, %d shipped): run `go run ./cmd/knowledge-pack` in backend/", len(built), len(Chunks()))
	}
}

// Questions a person asks find the passage that answers them.
func TestSearchFindsTheAnswer(t *testing.T) {
	for _, c := range []struct{ query, want string }{
		{"Token Hub холбох", "Token Hub"},
		{"PDF гарын үсэг зурах", "гарын үсэг"},
		{"workspace гэж юу вэ нэр томьёо", "workspace"},
		{"oauth client бүртгэл", "oauth-client"},
		{"platform.access_mode тохиргоо", "platform.access_mode"},
	} {
		hits := Search(c.query, 4)
		if len(hits) == 0 {
			t.Errorf("%q found nothing", c.query)
			continue
		}
		found := false
		for _, h := range hits {
			if strings.Contains(strings.ToLower(h.Title+" "+h.Content), strings.ToLower(c.want)) {
				found = true
			}
		}
		if !found {
			t.Errorf("%q: no passage mentions %q (first: %s)", c.query, c.want, hits[0].Title)
		}
	}
	if Search("а", 4) != nil {
		t.Error("a query of no words found something")
	}
}
