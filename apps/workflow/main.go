// Command workflow is the Workflow building block: it runs business processes
// that are drawn in BPMN, by API, at set times and after each other, and shows
// how they are doing. README.en.md says how to run it.
package main

import (
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"time"
	_ "time/tzdata" // the container has no zones of its own

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
)

//go:embed migrations/*.sql
var migrations embed.FS

//go:embed web
var web embed.FS

//go:embed openapi.json
var openAPI []byte

const (
	permDesign = "workflow.design"
	permRun    = "workflow.run"
	permTasks  = "workflow.tasks"
	permManage = "workflow.manage"
	permPeople = "workflow.people"

	eventInstance = "instance.changed"
	eventTask     = "task.created"
)

func options() blocksdk.Options {
	sql, _ := fs.Sub(migrations, "migrations")
	tab, _ := fs.Sub(web, "web")
	return blocksdk.Options{
		ID:          "mn.gerege.workflow",
		Permissions: []string{permDesign, permRun, permTasks, permManage, permPeople},
		Events:      []string{eventInstance, eventTask},
		Migrations:  sql,
		OpenAPI:     openAPI,
		Web:         tab,
	}
}

func main() {
	if name := os.Getenv("WORKFLOW_TIME_ZONE"); name != "" {
		z, err := time.LoadLocation(name)
		if err != nil {
			slog.Error("WORKFLOW_TIME_ZONE is a name like Asia/Ulaanbaatar", "error", err)
			os.Exit(1)
		}
		zone = z
	}
	blocksdk.Main(options(), func(b *blocksdk.Block) { setup(b) })
}

type workflow struct {
	*blocksdk.Block
	models models
}

func setup(b *blocksdk.Block) *workflow {
	g := &workflow{Block: b, models: models{all: map[string]*version{}}}
	r := b.Router
	with := func(permission string) func(method, path string, h handler) {
		return func(method, path string, h handler) { r.Method(method, path, g.route(permission, h)) }
	}
	design, run, tasks, manage := with(permDesign), with(permRun), with(permTasks), with(permManage)

	// GovStack's API.
	run("GET", "/processes", g.discover)
	design("POST", "/processes", g.addProcess)
	run("GET", "/processes/{processId}", g.readProcess)
	design("PUT", "/processes/{processId}", g.updateProcess)
	design("DELETE", "/processes/{processId}", g.deleteByID)
	run("POST", "/processes/{processId}/start", g.startProcess)
	run("GET", "/instances", g.listInstances) // as its tests spell it
	run("GET", "/instances/", g.listInstances)
	run("GET", "/instances/{instanceId}", g.readInstance)
	run("POST", "/instances/{instanceId}/stop", g.stopInstance)

	// What GovStack asks for and gives no address.
	run("GET", "/v1/instances/{instanceId}/values", g.instanceValues)
	run("POST", "/v1/messages", g.receiveMessage)
	run("POST", "/v1/signals", g.receiveSignal)

	const process = "/v1/processes/{key}"
	design("GET", "/v1/processes", g.listProcesses)
	design("POST", "/v1/processes", g.createProcess)
	design("POST", "/v1/check", g.checkModel)
	design("GET", process, g.showProcess)
	design("PUT", process, g.configureProcess)
	design("DELETE", process, g.deleteProcess)
	design("PUT", process+"/draft", g.changeDraft)
	design("POST", process+"/publish", g.publishDraft)
	design("GET", process+"/bpmn", g.exportProcess)
	design("GET", "/v1/triggers", g.listTriggers)
	design("POST", "/v1/triggers", g.addTrigger)
	design("PUT", "/v1/triggers/{id}", g.changeTrigger)
	design("DELETE", "/v1/triggers/{id}", g.deleteTrigger)
	design("GET", "/v1/connections", g.listConnections)
	design("PUT", "/v1/connections/{name}", g.saveConnection)
	design("DELETE", "/v1/connections/{name}", g.deleteConnection)

	const instance = "/v1/instances/{instanceId}"
	manage("GET", "/v1/overview", g.overview)
	manage("GET", "/v1/instances", g.manageInstances)
	manage("GET", instance, g.inspect)
	manage("PUT", instance+"/values", g.changeValues)
	manage("POST", instance+"/suspend", g.suspend(true))
	manage("POST", instance+"/resume", g.suspend(false))
	manage("POST", instance+"/retry", g.retry)
	manage("GET", "/v1/log", g.readLog)

	tasks("GET", "/v1/tasks", g.listTasks)
	tasks("GET", "/v1/tasks/{id}", g.readTask)
	tasks("POST", "/v1/tasks/{id}/claim", g.claim(true))
	tasks("POST", "/v1/tasks/{id}/release", g.claim(false))
	tasks("POST", "/v1/tasks/{id}/complete", g.completeTask)

	scim := func(method, path string, h handler) { r.Method(method, "/scim/v2"+path, g.scim(h)) }
	scim(http.MethodGet, "/ServiceProviderConfig", g.scimConfig)
	scim(http.MethodGet, "/ResourceTypes", g.scimKinds)
	scim(http.MethodGet, "/Users", g.listPeople)
	scim(http.MethodPost, "/Users", g.addPerson)
	scim(http.MethodGet, "/Users/{id}", g.readPerson)
	scim(http.MethodPut, "/Users/{id}", g.replacePerson)
	scim(http.MethodPatch, "/Users/{id}", g.patchPerson)
	scim(http.MethodDelete, "/Users/{id}", g.deletePerson)
	scim(http.MethodGet, "/Groups", g.listGroups)
	scim(http.MethodPost, "/Groups", g.addGroup)
	scim(http.MethodGet, "/Groups/{id}", g.readGroup)
	scim(http.MethodPut, "/Groups/{id}", g.replaceGroup)
	scim(http.MethodPatch, "/Groups/{id}", g.patchGroup)
	scim(http.MethodDelete, "/Groups/{id}", g.deleteGroup)

	// Several at once, so that one slow call holds up only itself.
	for _, name := range []string{"workflow-1", "workflow-2", "workflow-3", "workflow-4", "workflow-5", "workflow-6", "workflow-7", "workflow-8"} {
		b.Every(name, time.Second, g.work)
	}
	b.Every("workflow-clean", time.Hour, g.clean)
	return g
}
