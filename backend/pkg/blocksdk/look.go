package blocksdk

import (
	"crypto/sha256"
	"embed"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
)

// look is what every block's pages share with the platform: look.css, with the
// colours, the typefaces and the parts that pages are made of, and its files.
//
//go:embed look
var look embed.FS

// lookFile serves one of them. They hold nothing of anybody's, so a browser may
// keep the typefaces and pictures for a day. It asks for a style sheet every
// time and gets it again only if it changed: an old one breaks a new page.
func lookFile(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "file")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	if strings.HasSuffix(name, ".css") {
		w.Header().Set("Cache-Control", "no-cache")
		if css, err := look.ReadFile("look/" + name); err == nil {
			w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(css)))
		}
	}
	http.ServeFileFS(w, r, look, "look/"+name)
}
