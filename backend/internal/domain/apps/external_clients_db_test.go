package apps

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

func externalApp(id, clientID string, redirects ...string) catalog.CatalogApp {
	return catalog.CatalogApp{ID: id, Name: id, Manifest: catalog.Manifest{
		ID: id, Type: catalog.TypeExternal,
		External: &catalog.ExternalSpec{LaunchURL: "https://app.test/start", SSOClientID: clientID, RedirectURIs: redirects},
	}}
}

// The catalogue registers, updates and removes its clients, and leaves a
// client of the same id that a workspace registered by hand alone.
func TestTheCatalogueRegistersExternalClients(t *testing.T) {
	pool := historyPool(t)
	ctx := context.Background()
	s := uuid.NewString()[:8]
	ours, theirs := "ours-"+s, "theirs-"+s

	workspaceID, _, _, _ := installedApp(t, pool)
	if _, err := pool.Exec(ctx, `INSERT INTO workspace.oauth2_clients
		(workspace_id, client_id, client_name, client_type, redirect_uris, grant_types, scopes, post_logout_redirect_uris)
		VALUES ($1, $2, 'hand-made', 'public', '{https://hand.test/cb}', '{authorization_code}', '{openid}', '{}')`,
		workspaceID, theirs); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM workspace.oauth2_clients WHERE client_id = ANY($1)`, []string{ours, theirs})
	})

	ai := NewAppInstaller(pool, nil, "1.0.0")
	h := &Handlers{db: pool, installer: ai}
	redirects := func(id string) (owner string, uris []string) {
		if err := pool.QueryRow(ctx, `SELECT COALESCE(app_id, workspace_id::text), redirect_uris
			FROM workspace.oauth2_clients WHERE client_id = $1`, id).Scan(&owner, &uris); err != nil {
			return "", nil
		}
		return owner, uris
	}

	ai.SetCatalog([]catalog.CatalogApp{
		externalApp("app.ours."+s, ours, "https://app.test/cb"),
		externalApp("app.theirs."+s, theirs, "https://app.test/cb"),
	})
	h.provisionExternalClients(ctx)
	if owner, uris := redirects(ours); owner != "app.ours."+s || len(uris) != 1 || uris[0] != "https://app.test/cb" {
		t.Fatalf("declared client = %s %v", owner, uris)
	}
	if owner, uris := redirects(theirs); owner != workspaceID || uris[0] != "https://hand.test/cb" {
		t.Fatalf("a workspace's client was taken over: %s %v", owner, uris)
	}

	ai.SetCatalog([]catalog.CatalogApp{
		externalApp("app.ours."+s, ours, "https://app.test/cb2"),
		externalApp("app.other."+s, "", ""),
	})
	h.provisionExternalClients(ctx)
	if _, uris := redirects(ours); len(uris) != 1 || uris[0] != "https://app.test/cb2" {
		t.Fatalf("a new version's redirect was not applied: %v", uris)
	}

	ai.SetCatalog([]catalog.CatalogApp{externalApp("app.other."+s, "", "")})
	h.provisionExternalClients(ctx)
	if owner, _ := redirects(ours); owner != "" {
		t.Fatal("the client of an app that left the catalogue is still registered")
	}
	if owner, _ := redirects(theirs); owner != workspaceID {
		t.Fatal("a workspace's client was removed with the catalogue's")
	}
}
