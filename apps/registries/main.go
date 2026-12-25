// Command registries is the Digital Registries building block: registries that
// an analyst describes and other systems then read and write over HTTP, with a
// log of who did what with whose data. README.en.md says how to run it.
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

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk/blockapi"
)

//go:embed migrations/*.sql
var migrations embed.FS

//go:embed web
var web embed.FS

//go:embed openapi.json
var openAPI []byte

const (
	permManage = "registries.manage"
	permData   = "registries.data"
	permAudit  = "registries.audit"
	permPeople = "registries.people"

	eventRecord    = "record.changed"
	eventPublished = "database.published"
)

func options() blocksdk.Options {
	sql, _ := fs.Sub(migrations, "migrations")
	tab, _ := fs.Sub(web, "web")
	return blocksdk.Options{
		ID:          "mn.gerege.registries",
		Permissions: []string{permManage, permData, permAudit, permPeople},
		Events:      []string{eventRecord, eventPublished},
		Shared:      blockapi.Tables(), // people and their groups
		Migrations:  sql,
		OpenAPI:     openAPI,
		Web:         tab,
		MaxBody: func(r *http.Request) int64 {
			if strings.HasSuffix(r.URL.Path, "/files") || strings.HasSuffix(r.URL.Path, "/import") {
				return maxFile*4/3 + blocksdk.MaxBody // in base64
			}
			return blocksdk.MaxBody
		},
	}
}

func main() {
	s, err := settingsFromEnv()
	// The key command needs only the database.
	if err != nil && len(os.Args) == 1 {
		slog.Error("registries cannot start", "error", err)
		os.Exit(1)
	}
	blocksdk.Main(options(), func(b *blocksdk.Block) { setup(b, s) })
}

type registries struct {
	*blocksdk.Block
	settings
}

func setup(b *blocksdk.Block, s settings) *registries {
	g := &registries{Block: b, settings: s}
	r := b.Router
	manage := func(method, path string, h handler) { r.Method(method, path, g.route(permManage, h)) }
	data := func(method, path string, h handler) { r.Method(method, path, g.route(permData, h)) }
	audit := func(method, path string, h handler) { r.Method(method, path, g.route(permAudit, h)) }

	// GovStack's Database API.
	manage("GET", "/databases", g.listDatabases)
	manage("POST", "/database/modify", g.modifyDatabase)
	manage("GET", "/database/{id}", g.readDatabase)
	manage("DELETE", "/database/{id}", g.deleteDatabase)

	// GovStack's Data API. Its document and its tests spell some of the paths
	// differently, so both are here.
	const at = "/data/{registryName}/{versionNumber}"
	service := func(method, path, kind string, aliases ...string) {
		for _, p := range append([]string{path}, aliases...) {
			data(method, at+p, g.service(kind))
		}
	}
	service("GET", "", "list")
	service("POST", "/create", "create")
	service("POST", "/createEntries", "create-entries")
	service("POST", "/exists", "exists")
	service("POST", "/read", "read")
	service("PUT", "/update", "update")
	service("PUT", "/updateEntries", "update-entries", "/update-entries")
	service("POST", "/updateOrCreate", "update-or-create", "/update-or-create")
	service("DELETE", "/{id}/delete", "delete")
	service("POST", "/deleteEntries", "delete-entries", "/delete-entries")
	service("GET", "/{id}/readValue/{field}.{ext}", "read-value", "/{id}/read-value/{field}.{ext}")
	audit("GET", "/data/myPersonalDataUsage", g.personalDataUsage)
	audit("GET", "/data/MyPersonalDataUsage/1.0", g.personalDataUsage)

	// What GovStack asks for and gives no address.
	service("POST", "/validate", "validate")
	service("POST", "/{id}/archive", "archive")
	service("GET", "/schema", "schema")
	service("GET", "/{id}/related", "related")
	service("GET", "/export", "export")
	service("POST", "/files", "upload")
	service("GET", "/files/{file}", "download")
	data("POST", at+"/custom/{service}", g.custom)
	data("GET", at+"/openapi.json", g.databaseOpenAPI)
	data("GET", "/v1/me/usage", g.myUsage)

	manage("GET", "/v1/roles", g.listRoles)
	manage("PUT", "/v1/roles/{role}", g.saveRole)
	manage("DELETE", "/v1/roles/{role}", g.deleteRole)
	blockapi.API{Block: b, PersonHeader: headerReader, PeoplePermission: permPeople}.ProvisioningRoutes()

	const db = "/v1/databases/{code}"
	manage("GET", "/v1/databases", g.catalogue)
	manage("POST", "/v1/databases", g.createDatabase)
	manage("GET", db, g.describe)
	manage("PUT", db, g.configure)
	manage("GET", db+"/schema", g.readSchema)
	manage("PUT", db+"/schema", g.writeSchema)
	manage("GET", db+"/changes", g.changes)
	manage("POST", db+"/publish", g.publish)
	manage("POST", db+"/archive", g.archiveDatabase)
	manage("PUT", db+"/versions/{version}", g.switchVersion)
	manage("DELETE", db+"/versions/{version}", g.deleteVersion)
	manage("PUT", db+"/key", g.setKey)
	manage("GET", db+"/services", g.listServices)
	manage("PUT", db+"/services/{service}", g.saveService)
	manage("DELETE", db+"/services/{service}", g.deleteService)
	manage("GET", db+"/grants", g.listGrants)
	manage("PUT", db+"/grants/{subject}", g.saveGrant)
	manage("DELETE", db+"/grants/{subject}", g.deleteGrant)
	manage("GET", db+"/mandates", g.listMandates)
	manage("POST", db+"/mandates", g.addMandate)
	manage("DELETE", db+"/mandates/{id}", g.deleteMandate)
	manage("POST", db+"/import", g.importRecords)
	manage("POST", db+"/records/{id}/erase", g.eraseRecord)
	manage("GET", db+"/shares", g.listShares)
	manage("POST", db+"/shares", g.createShare)
	manage("DELETE", db+"/shares/{id}", g.revokeShare)
	manage("GET", db+"/automations", g.listAutomations)
	manage("PUT", db+"/automations/{name}", g.saveAutomation)
	manage("DELETE", db+"/automations/{name}", g.deleteAutomation)
	audit("GET", db+"/statistics", g.statistics)
	audit("GET", db+"/log", g.searchLog)
	audit("GET", "/v1/log/verify", g.verifyLog)

	r.Get("/share/{token}", g.openShare)
	data("GET", "/v1/shares/{token}", g.readShare)

	b.Every("registries-chain", time.Second, g.chain)
	b.Every("registries-automations", 5*time.Second, g.automate)
	b.Every("registries-clean", time.Hour, g.clean)
	return g
}

// clean takes away files that no record ever had, and archived records whose
// time to be kept is over.
func (g *registries) clean(ctx context.Context) error {
	if _, err := g.DB().Exec(ctx, `DELETE FROM files WHERE record_id IS NULL AND created_at < now() - interval '1 day'`); err != nil {
		return err
	}
	return g.expire(ctx)
}
