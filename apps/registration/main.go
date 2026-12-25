// Command registration is the Registration building block: services that people
// apply for, drawn without writing code, the portal where they apply, and the
// desks where their applications are processed. README.en.md says how to run it.
package main

import (
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"
	_ "time/tzdata" // the container has no zones of its own

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk/blockapi"
)

//go:embed migrations/*.sql
var migrations embed.FS

//go:embed web
var web embed.FS

//go:embed portal
var portal embed.FS

//go:embed openapi.json
var openAPI []byte

const (
	permDesign     = "registration.design"
	permApply      = "registration.apply"
	permProcess    = "registration.process"
	permManage     = "registration.manage"
	permPeople     = "registration.people"
	permStatistics = "registration.statistics"

	eventApplication = "application.changed"
	eventMessage     = "message.created"
	eventTask        = "task.created"
)

func options() blocksdk.Options {
	sql, _ := fs.Sub(migrations, "migrations")
	tab, _ := fs.Sub(web, "web")
	return blocksdk.Options{
		ID:          "mn.gerege.registration",
		Permissions: []string{permDesign, permApply, permProcess, permManage, permPeople, permStatistics},
		Events:      []string{eventApplication, eventMessage, eventTask},
		Shared:      blockapi.Tables(),
		Migrations:  sql,
		OpenAPI:     openAPI,
		Web:         tab,
		MaxBody:     maxBody,
	}
}

// maxBody is more where files come in, which are a third larger in base64.
func maxBody(r *http.Request) int64 {
	switch {
	case r.Method != http.MethodPost && r.Method != http.MethodPut:
	case strings.HasSuffix(r.URL.Path, "/documents"), strings.HasSuffix(r.URL.Path, "/scan"):
		return maxFileMB<<20/3*4 + 64<<10
	case strings.HasPrefix(r.URL.Path, "/v1/services"), strings.HasPrefix(r.URL.Path, "/v1/pictures"), strings.HasPrefix(r.URL.Path, "/v1/catalogs"),
		r.URL.Path == "/v1/check", r.URL.Path == "/v1/preview", r.URL.Path == "/v1/print":
		return 4 << 20
	}
	return blocksdk.MaxBody
}

func main() {
	if name := os.Getenv("REGISTRATION_TIME_ZONE"); name != "" {
		z, err := time.LoadLocation(name)
		if err != nil {
			slog.Error("REGISTRATION_TIME_ZONE is a name like Asia/Ulaanbaatar", "error", err)
			os.Exit(1)
		}
		zone = z
	}
	blocksdk.Main(options(), func(b *blocksdk.Block) { setup(b) })
}

func setup(b *blocksdk.Block) *registration {
	g := &registration{API: blockapi.API{Block: b, PersonHeader: headerPerson, PeoplePermission: permPeople, Explain: explain}, models: models{all: map[string]*Service{}}, scans: make(chan struct{}, scansAtOnce), paces: paces{by: map[string]*pace{}}}
	r := b.Router
	with := func(permission string) func(method, path string, h handler) {
		return func(method, path string, h handler) { r.Method(method, path, g.Route(permission, h)) }
	}
	design, apply, manage := with(permDesign), with(permApply), with(permManage)
	process := with(permProcess)
	either := func(method, path string, h handler) { r.Method(method, path, g.eitherRoute(h)) }

	// GovStack's API.
	either("GET", "/services", g.govListServices)
	either("GET", "/services/{serviceId}", g.govService)
	either("GET", "/services/{serviceId}/eForms", g.govForms)
	either("GET", "/eForms/{eFormId}", g.govForm)
	apply("POST", "/services/{serviceId}/applications", g.govSubmit)
	either("POST", "/documents", g.uploadLoose)
	either("GET", "/documents/{id}", g.govDocument)
	process("GET", "/applications", g.govApplications)
	either("GET", "/applications/{fileId}", g.govRead)
	process("PUT", "/applications/{fileId}", g.govUpdate)
	process("GET", "/tasks", g.govTasks)
	process("GET", "/tasks/{taskId}", g.govTask)
	process("POST", "/tasks/{taskId}/complete", g.govComplete)
	for _, path := range []string{"/data/statistics", "/data/statistics/1.0"} {
		r.Get(path, g.Route(permStatistics, g.govStatistic))
	}

	// What applicants do: at another portal by its key, at this one signed in,
	// and in a trial.
	applicants := []struct {
		method, path string
		h            handler
	}{
		{"GET", "/applications/{id}", g.readMine},
		{"PATCH", "/applications/{id}", g.changeMine},
		{"DELETE", "/applications/{id}", g.deleteMine},
		{"POST", "/applications/{id}/actions/{element}", g.actMine},
		{"POST", "/applications/{id}/send", g.sendMine},
		{"POST", "/applications/{id}/documents", g.addMine},
		{"GET", "/applications/{id}/documents/{document}", g.downloadMine},
		{"DELETE", "/applications/{id}/documents/{document}", g.removeMine},
		{"POST", "/applications/{id}/payments", g.payMine},
		{"POST", "/applications/{id}/payments/check", g.checkMine},
		{"POST", "/applications/{id}/messages", g.writeMine},
		{"POST", "/applications/{id}/messages/read", g.readMyMessages},
	}
	for _, a := range applicants {
		apply(a.method, "/v1/my"+a.path, a.h)
		r.Method(a.method, "/portal/api"+a.path, g.own(a.h))
		design(a.method, "/v1/trial"+a.path, g.asTrial(a.h))
	}
	for path, h := range map[string]handler{"/applications": g.myApplications, "/documents": g.myDocuments} {
		apply("GET", "/v1/my"+path, h)
		r.Get("/portal/api"+path, g.own(h))
	}
	apply("POST", "/v1/my/applications", g.beginMine)
	r.Post("/portal/api/applications", g.own(g.beginMine))
	for path, h := range map[string]handler{"/services": g.myServices, "/services/{key}": g.myService} {
		apply("GET", "/v1/my"+path, h)
		r.Get("/portal/api"+path, g.open(h))
	}
	apply("POST", "/v1/my/scan", g.scan)
	r.Post("/portal/api/scan", g.own(g.scan))

	// The portal.
	pages, _ := fs.Sub(portal, "portal")
	r.Get("/portal", portalPage(pages, "portal.html"))
	r.Get("/portal/files/{name}", func(w http.ResponseWriter, r *http.Request) {
		http.StripPrefix("/portal/files/", http.FileServerFS(pages)).ServeHTTP(w, r)
	})
	r.Get("/portal/signin", g.open(g.startSignIn))
	r.Get("/portal/callback", g.open(g.finishSignIn))
	r.Get("/portal/api/me", g.open(g.portalMe))
	r.Post("/portal/api/signout", g.own(g.signOut))
	r.Get("/pictures/{id}", g.open(g.picture))
	r.Get("/verify", portalPage(pages, "verify.html"))
	r.Get("/verify/{code}", portalPage(pages, "verify.html"))
	r.Get("/v1/verify/{code}", g.open(func(r request) (any, error) { return g.verify(r.Context(), r.Param("code")) }))
	r.Post("/v1/payments/{id}/changed", g.open(func(r request) (any, error) { return gone(), g.paymentChanged(r.Context(), r.Param("id")) }))

	// The desks.
	const task = "/v1/work/tasks/{id}"
	work := func(method, path string, h handler) { r.Method(method, path, g.RouteMembers(permProcess, h)) }
	work("GET", "/v1/work/tasks", g.listTasks)
	work("GET", task, g.readTask)
	work("POST", task+"/claim", g.claim(true))
	work("POST", task+"/release", g.claim(false))
	work("PATCH", task, g.changeTask)
	work("POST", task+"/actions/{element}", g.actTask)
	work("POST", task+"/documents", g.addToTask)
	work("GET", task+"/documents/{document}", g.downloadFromTask)
	work("DELETE", task+"/documents/{document}", g.removeFromTask)
	work("POST", task+"/originals/{document}", g.seen)
	work("POST", task+"/results/{document}", g.makeResult)
	work("POST", task+"/cash", g.takeCash)
	work("POST", task+"/messages", g.writeFromTask)
	work("POST", task+"/messages/read", g.readTaskMessages)
	work("POST", task+"/decision", g.decide)
	work("POST", "/v1/work/scan", g.scan)

	// Design.
	const service = "/v1/services/{key}"
	design("GET", "/v1/services", g.listServices)
	design("POST", "/v1/services", g.createService)
	design("GET", service, g.readService)
	design("PUT", service, g.changeService)
	design("DELETE", service, g.deleteService)
	design("PUT", service+"/enabled", g.enableService)
	design("POST", service+"/publish", g.publishService)
	design("GET", service+"/versions/{version}", g.readVersion)
	design("POST", service+"/trial", g.beginTrial)
	design("POST", "/v1/check", g.checkService)
	design("POST", "/v1/preview", g.preview)
	design("POST", "/v1/print", g.printTemplate)
	design("GET", "/v1/catalogs", g.listCatalogs)
	design("PUT", "/v1/catalogs/{name}", g.saveCatalog)
	design("DELETE", "/v1/catalogs/{name}", g.deleteCatalog)
	design("GET", "/v1/institutions", g.listInstitutions)
	design("PUT", "/v1/institutions/{id}", g.saveInstitution)
	design("DELETE", "/v1/institutions/{id}", g.deleteInstitution)
	design("POST", "/v1/pictures", g.addPicture)
	g.ConnectionRoutes(permDesign)

	// Those in charge.
	manage("GET", "/v1/overview", g.overview)
	manage("GET", "/v1/applications", g.manageApplications)
	manage("GET", "/v1/applications/{id}", g.inspect)
	manage("POST", "/v1/applications/{id}/results/{document}/revoke", g.revoke)
	manage("POST", "/v1/tasks/{id}/retry", g.retryTask)
	manage("GET", "/v1/log", g.readLog)
	manage("GET", "/v1/settings", g.readSettings)
	manage("PUT", "/v1/settings", g.saveSettings)
	r.Get("/v1/statistics", g.Route(permStatistics, g.statistics))

	g.ProvisioningRoutes()

	// Several at once, so that one slow call holds up only itself.
	for _, name := range []string{"registration-1", "registration-2", "registration-3", "registration-4"} {
		b.Every(name, time.Second, g.work)
	}
	b.Every("registration-payments", 5*time.Second, g.checkPayments)
	b.Every("registration-notices", 5*time.Second, g.sendNotices)
	b.Every("registration-clean", time.Hour, g.clean)
	return g
}
