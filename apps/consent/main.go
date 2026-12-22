// Command consent is the Consent building block: what an organisation asks
// people's data for, who agreed to it and when, and the proof of both.
// README.en.md says how to run it.
package main

import (
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
)

//go:embed migrations/*.sql
var migrations embed.FS

//go:embed web
var web embed.FS

//go:embed openapi.json
var openAPI []byte

const (
	permConfig = "consent.config"
	permRecord = "consent.record"
	permVerify = "consent.verify"
	permAudit  = "consent.audit"

	eventAgreement = "data-agreement.changed"
	eventRecord    = "consent-record.changed"
	eventNotify    = "individuals.notify"
)

func options() blocksdk.Options {
	sql, _ := fs.Sub(migrations, "migrations")
	tab, _ := fs.Sub(web, "web")
	return blocksdk.Options{
		ID:          "mn.gerege.consent",
		Permissions: []string{permConfig, permRecord, permVerify, permAudit},
		Events:      []string{eventAgreement, eventRecord, eventNotify},
		Migrations:  sql,
		OpenAPI:     openAPI,
		Web:         tab,
	}
}

func main() {
	roots, err := rootsFromFile(os.Getenv("SIGNATURE_CA_FILE"))
	if err != nil {
		slog.Error("consent cannot start", "error", err)
		os.Exit(1)
	}
	blocksdk.Main(options(), func(b *blocksdk.Block) { setup(b, roots) })
}

// setup adds the block's routes and its work to b. The paths are GovStack's,
// with the slash at the end; the ones that are this block's own are marked so
// in openapi.json.
func setup(b *blocksdk.Block, roots *roots) *consent {
	c := &consent{Block: b, roots: roots}
	get := func(path, permission string, h handler) { b.Router.Get(path, c.route(permission, h)) }
	post := func(path, permission string, h handler) { b.Router.Post(path, c.route(permission, h)) }
	put := func(path, permission string, h handler) { b.Router.Put(path, c.route(permission, h)) }
	remove := func(path, permission string, h handler) { b.Router.Delete(path, c.route(permission, h)) }

	post("/config/policy/", permConfig, c.createPolicy)
	get("/config/policy/{id}/", permConfig, c.readPolicy)
	put("/config/policy/{id}/", permConfig, c.updatePolicy)
	remove("/config/policy/{id}/", permConfig, c.deletePolicy)
	get("/config/policy/{id}/revisions/", permConfig, c.policyRevisions)
	get("/config/policies/", permConfig, c.listPolicies)
	post("/config/data-agreement/", permConfig, c.createAgreement)
	get("/config/data-agreement/{id}/", permConfig, c.readAgreement)
	put("/config/data-agreement/{id}/", permConfig, c.updateAgreement)
	remove("/config/data-agreement/{id}/", permConfig, c.terminateAgreement)
	get("/config/data-agreements/", permConfig, c.listAgreements)
	post("/config/individual/", permConfig, c.createIndividual)
	get("/config/individual/{id}/", permConfig, c.readIndividual)
	get("/config/individuals/", permConfig, c.listIndividuals)
	post("/config/webhook/", blocksdk.PermWebhooks, c.saveWebhook)
	get("/config/webhook/{id}/", blocksdk.PermWebhooks, c.readWebhook)
	put("/config/webhook/{id}/", blocksdk.PermWebhooks, c.saveWebhook)
	remove("/config/webhook/{id}/", blocksdk.PermWebhooks, c.deleteWebhook)
	get("/config/webhooks/", blocksdk.PermWebhooks, c.listWebhooks)

	post("/service/individual/", permRecord, c.createIndividual)
	get("/service/individual/{id}/", permRecord, c.readIndividual)
	put("/service/individual/{id}/", permRecord, c.updateIndividual)
	get("/service/individuals/", permRecord, c.listIndividuals)
	get("/service/individual/notification/", permRecord, c.readNotification)
	put("/service/individual/notification/", permRecord, c.setNotification)
	get("/service/data-agreement/{id}/", permRecord, c.readPublishedAgreement)
	get("/service/policy/{id}/", permRecord, c.readPolicy)

	get("/service/verification/data-agreements/", permVerify, c.verifyAgreements)
	get("/service/verification/consent-records/", permVerify, c.verifyRecords)
	get("/service/verification/consent-record/{id}/", permVerify, c.verifyRecord)

	post("/service/individual/record/data-agreement/{id}/", permRecord, c.agreeTo)
	get("/service/individual/record/data-agreement/{id}/", permRecord, c.currentRecord)
	get("/service/individual/record/data-agreement/{id}/all/", permRecord, c.agreementRecords)
	post("/service/individual/record/consent-record/draft/", permRecord, c.draftRecord)
	post("/service/individual/record/consent-record/", permRecord, c.createSigned)
	get("/service/individual/record/consent-record/", permRecord, c.currentRecords)
	put("/service/individual/record/consent-record/{id}/", permRecord, c.updateRecord)
	post("/service/individual/record/consent-record/{id}/signature/", permRecord, c.prepareSignature)
	put("/service/individual/record/consent-record/{id}/signature/", permRecord, c.addSignature)
	remove("/service/individual/record/", permRecord, c.forget)

	get("/audit/consent-records/", permAudit, c.auditRecords)
	get("/audit/consent-record/{id}/", permAudit, c.auditRecord)
	get("/audit/data-agreements/", permAudit, c.auditAgreements)
	get("/audit/data-agreement/{id}/", permAudit, c.readAgreement)
	get("/audit/revisions/", permAudit, c.auditRevisions)
	get("/audit/verification/", permAudit, c.auditChain)
	post("/audit/verification/", permAudit, c.auditShared)
	get("/audit/keys/", permAudit, c.auditKeys)

	b.Every("consent-notify", 5*time.Second, c.notifyDue)
	return c
}

type consent struct {
	*blocksdk.Block
	roots *roots
}

// caller is who a request is from: the system whose key it has, and the person
// there who asked for it, when the system says.
type caller struct {
	blocksdk.Client
	user string
}

// name is the caller as a revision names it.
func (c caller) name() string {
	name := c.Name + " (" + c.Actor() + ")"
	if c.user != "" {
		name = c.user + ", " + name
	}
	return name
}

// entry is the caller's line of the audit log.
func (c caller) entry(action, target string, detail map[string]any) blocksdk.Entry {
	if detail == nil {
		detail = map[string]any{}
	}
	if c.user != "" {
		detail["user"] = c.user
	}
	return blocksdk.Entry{Actor: c.Actor(), Action: action, Target: target, Detail: detail}
}

// problem is a request that is answered with what is wrong with it.
type problem struct {
	status        int
	code, message string
}

func (p problem) Error() string { return p.message }

func invalid(message string) error {
	return problem{http.StatusBadRequest, "INVALID", message}
}

func conflict(code, message string) error { return problem{http.StatusConflict, code, message} }

func missing(what string) error {
	return problem{http.StatusNotFound, "NOT_FOUND", "no such " + what}
}

// errAnswered is a request whose answer was already written.
var errAnswered = errors.New("answered")

// request is what a handler gets.
type request struct {
	*http.Request
	w http.ResponseWriter
	caller
}

func (r request) read(dst any) error {
	if !blocksdk.Read(r.w, r.Request, dst) {
		return errAnswered
	}
	return nil
}

type handler func(r request) (any, error)

const (
	headerIndividual = "X-ConsentBB-IndividualId"
	headerUser       = "X-ConsentBB-User"
)

func (c *consent) route(permission string, h handler) http.HandlerFunc {
	return c.For(permission, func(w http.ResponseWriter, r *http.Request, client blocksdk.Client) {
		user, err := userOf(r)
		var answer any
		if err == nil {
			answer, err = h(request{r, w, caller{client, user}})
		}
		var p problem
		switch {
		case err == nil:
			blocksdk.Answer(w, http.StatusOK, answer)
		case errors.Is(err, errAnswered):
		case errors.As(err, &p):
			blocksdk.Fail(w, p.status, p.code, p.message)
		default:
			blocksdk.Broken(w, r, err)
		}
	})
}
