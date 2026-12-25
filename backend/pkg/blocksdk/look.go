package blocksdk

import (
	"embed"
	"net/http"

	"github.com/go-chi/chi/v5"
)

// look is what every block's pages share with the platform: look.css, with the
// colours, the typefaces and the parts that pages are made of, and its files.
//
//go:embed look
var look embed.FS

// lookFile serves one of them. They change only with the block, and hold
// nothing of anybody's, so a browser may keep them for a day.
func lookFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeFileFS(w, r, look, "look/"+chi.URLParam(r, "file"))
}
