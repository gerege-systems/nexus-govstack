// Command esignature is the E-Signature building block: other systems have a
// document or a hash signed by a person, with the person's own certificate on
// their phone, and check signatures. README.en.md says how to run it.
package main

import (
	"context"
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
)

//go:embed migrations/*.sql
var migrations embed.FS

//go:embed web
var web embed.FS

//go:embed page
var page embed.FS

//go:embed openapi.json
var openAPI []byte

const (
	permSign         = "esignature.sign"
	permCertificates = "esignature.certificates"
	permVerify       = "esignature.verify"
	permAudit        = "esignature.audit"

	eventSigned    = "signature.signed"
	eventNotSigned = "signature.not_signed"
)

func options() blocksdk.Options {
	sql, _ := fs.Sub(migrations, "migrations")
	tab, _ := fs.Sub(web, "web")
	return blocksdk.Options{
		ID:          "mn.gerege.esignature",
		Permissions: []string{permSign, permCertificates, permVerify, permAudit},
		Events:      []string{eventSigned, eventNotSigned},
		Migrations:  sql,
		OpenAPI:     openAPI,
		Web:         tab,
		MaxBody: func(r *http.Request) int64 {
			if strings.HasPrefix(r.URL.Path, "/v1/documents") {
				return maxDocument*4/3 + blocksdk.MaxBody // in base64
			}
			return blocksdk.MaxBody
		},
	}
}

func main() {
	s, err := settingsFromEnv()
	// The key command needs only the database.
	if err != nil && len(os.Args) == 1 {
		slog.Error("esignature cannot start", "error", err)
		os.Exit(1)
	}
	blocksdk.Main(options(), func(b *blocksdk.Block) { setup(b, s) })
}

type esignature struct {
	*blocksdk.Block
	settings
}

func setup(b *blocksdk.Block, s settings) *esignature {
	e := &esignature{Block: b, settings: s}
	r := b.Router

	// GovStack's API, with its spelling.
	r.Get("/v1/token/pseodonym/{pseudonym}", b.For(permSign, e.pseudonymToken))
	r.Post("/v1/sign/pseudonym", b.For(permSign, e.signPseudonym))
	r.Post("/v1/sign/onetime", b.For(permSign, e.signOnetime))
	r.Get("/v1/sign/response/{signatureId}", b.For(permSign, e.signResponse))
	r.Get("/v1/sign/interactivePseudonym", e.interactive)
	r.Post("/v1/cert/create", b.For(permCertificates, e.createCertificate))
	r.Get("/v1/cert/list", b.For(permCertificates, e.listCertificates))
	r.Patch("/v1/cert/{certificateId}", b.For(permCertificates, e.updateCertificate))
	r.Get("/v1/audit/log", e.auditLog)

	// What GovStack leaves to the block.
	r.Get("/v1/sign/interactivePseudonym/{file}", e.pageFile)
	r.Post("/v1/sign/interactivePseudonym/start", e.startOnPage)
	r.Post("/v1/sign/interactivePseudonym/status", e.statusOnPage)
	r.Get("/v1/callbacks", b.For(permSign, e.listCallbacks))
	r.Post("/v1/callbacks", b.For(permSign, e.addCallback))
	r.Post("/v1/callbacks/remove", b.For(permSign, e.removeCallback))
	r.Post("/v1/documents", b.For(permSign, e.createDocument))
	r.Get("/v1/documents/{id}", b.For(permSign, e.readDocument))
	r.Get("/v1/documents/{id}/file", b.For(permSign, e.downloadDocument))
	r.Post("/v1/documents/verify", b.For(permVerify, e.verifyDocument))
	r.Post("/v1/signatures/verify", b.For(permVerify, e.verifySignature))
	r.Get("/v1/audit/proof/{signatureId}", b.For(permAudit, e.auditProof))
	r.Get("/v1/audit/chain", b.For(permAudit, e.auditChain))

	b.Every("esignature-follow", time.Second, e.follow)
	// Apart from the others: a slow time stamp keeps nobody's phone waiting.
	b.Every("esignature-finish", time.Second, e.finishDue)
	b.Every("esignature-notices", time.Second, e.sendNotices)
	b.Every("esignature-clean", time.Hour, e.clean)
	return e
}

// clean takes away what is no longer needed: the documents above all. The log
// stays.
func (e *esignature) clean(ctx context.Context) error {
	_, err := e.DB().Exec(ctx, `DELETE FROM requests WHERE finished_at < now() - make_interval(days => $1)`, e.keepDays)
	return err
}

func invalid(w http.ResponseWriter, why string) {
	blocksdk.Fail(w, http.StatusBadRequest, "INVALID", why)
}

func missing(w http.ResponseWriter, what string) {
	blocksdk.Fail(w, http.StatusNotFound, "NOT_FOUND", "no such "+what)
}
