/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package packagerunner

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/govstack-mn/nexus-govstack/backend/internal/testutil"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/catalog"
)

// fakeEngine records what the runner asked Docker for.
type fakeEngine struct {
	running []string
	pulled  []string
	started []Container
}

func (f *fakeEngine) Pull(_ context.Context, image string) error {
	f.pulled = append(f.pulled, image)
	return nil
}

func (f *fakeEngine) Start(_ context.Context, c Container) error {
	f.running = append(f.running, c.Name)
	f.started = append(f.started, c)
	return nil
}

func (f *fakeEngine) Remove(_ context.Context, name string) error {
	f.running = slices.DeleteFunc(f.running, func(n string) bool { return n == name })
	return nil
}

const (
	appID = "mn.example.hello"
	slug  = "hello-test"
)

func testDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	db := testutil.DB(t)
	clean := func() {
		_, _ = db.Exec(ctx, `DELETE FROM platform.packages WHERE app_id = $1`, appID)
		_, _ = db.Exec(ctx, `DROP SCHEMA IF EXISTS nexus_pkg_hello_test CASCADE`)
		_, _ = db.Exec(ctx, `DROP ROLE IF EXISTS nexus_pkg_hello_test`)
		_, _ = db.Exec(ctx, `DROP ROLE IF EXISTS nexus_pkg_hello_test_tenant`)
	}
	clean()
	t.Cleanup(func() { clean(); db.Close() })
	return db
}

func manifest(version string) []byte {
	raw, _ := json.Marshal(catalog.Manifest{
		ID: appID, Name: "Hello", Version: version, Type: catalog.TypePackage,
		Package: &catalog.PackageSpec{Image: "ghcr.io/x/hello@sha256:" + strings.Repeat(version[:1], 64), Port: 8080},
	})
	return raw
}

func want(t *testing.T, db *pgxpool.Pool, version string) {
	t.Helper()
	if _, err := db.Exec(context.Background(), `
		INSERT INTO platform.packages (app_id, slug, desired_version, desired_manifest)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (app_id) DO UPDATE SET wanted = TRUE, desired_version = $3, desired_manifest = $4`,
		appID, slug, version, manifest(version)); err != nil {
		t.Fatal(err)
	}
}

type state struct{ status, running, failed, endpoint string }

func read(t *testing.T, db *pgxpool.Pool) state {
	t.Helper()
	var s state
	if err := db.QueryRow(context.Background(),
		`SELECT status, running_version, failed_version, endpoint FROM platform.packages WHERE app_id = $1`, appID).
		Scan(&s.status, &s.running, &s.failed, &s.endpoint); err != nil {
		t.Fatal(err)
	}
	return s
}

// The whole life of a package on one deployment: installed, updated, an update
// that never becomes healthy, a major update the operator has to approve, and
// being taken away.
func TestAPackageIsInstalledUpdatedRolledBackHeldAndStopped(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	engine := &fakeEngine{}
	unhealthy := ""
	r := &Runner{DB: db, Engine: engine, Network: "nexus", Issuer: "https://nexus.test", Secret: []byte("s"),
		Registries: []string{"ghcr.io/x/"},
		Healthy: func(_ context.Context, endpoint string) error {
			if unhealthy != "" && strings.Contains(endpoint, unhealthy) {
				return errors.New("/healthz answered 500")
			}
			return nil
		}}
	pass := func() {
		t.Helper()
		if err := r.Reconcile(ctx); err != nil {
			t.Fatal(err)
		}
	}

	want(t, db, "1.0.0")
	pass()
	if s := read(t, db); s.status != "RUNNING" || s.running != "1.0.0" || s.endpoint != "http://nexus-pkg-hello-test-1-0-0:8080" {
		t.Fatalf("after install: %+v", s)
	}
	// apps.isolation is warn unless said otherwise: the image's own user, no
	// CPU bound and Docker's swap, as before the container rule.
	if c := engine.started[len(engine.started)-1]; c.User != "" || c.NanoCPUs != 0 || c.MemorySwap != 0 {
		t.Errorf("under warn the container was held to the rule: user %q, cpus %d, swap %d", c.User, c.NanoCPUs, c.MemorySwap)
	}

	r.Enforce = func() bool { return true }
	want(t, db, "1.1.0")
	pass()
	if s := read(t, db); s.running != "1.1.0" || !slices.Equal(engine.running, []string{"nexus-pkg-hello-test-1-1-0"}) {
		t.Fatalf("after update: %+v, containers %v", s, engine.running)
	}
	if c := engine.started[len(engine.started)-1]; c.User != packageUser || c.MemorySwap != c.Memory ||
		c.NanoCPUs != int64(defaultMilliCPU)*1_000_000 {
		t.Errorf("under enforce: user %q, memory %d, swap %d, cpus %d", c.User, c.Memory, c.MemorySwap, c.NanoCPUs)
	}
	r.Enforce = nil

	unhealthy = "1-2-0"
	want(t, db, "1.2.0")
	pass()
	s := read(t, db)
	if s.status != "RUNNING" || s.running != "1.1.0" || s.failed != "1.2.0" ||
		!slices.Equal(engine.running, []string{"nexus-pkg-hello-test-1-1-0"}) {
		t.Fatalf("a failed update must leave 1.1.0 serving: %+v, containers %v", s, engine.running)
	}
	pulls := len(engine.pulled)
	pass()
	if len(engine.pulled) != pulls {
		t.Error("a version that failed was tried again without anything changing")
	}

	unhealthy = ""
	want(t, db, "2.0.0")
	pass()
	if s := read(t, db); s.status != "HELD" || s.running != "1.1.0" {
		t.Fatalf("a major update must wait: %+v", s)
	}
	if _, err := db.Exec(ctx, `UPDATE platform.packages SET approved_version = '2.0.0' WHERE app_id = $1`, appID); err != nil {
		t.Fatal(err)
	}
	pass()
	if s := read(t, db); s.status != "RUNNING" || s.running != "2.0.0" {
		t.Fatalf("an approved major update: %+v", s)
	}

	if _, err := db.Exec(ctx, `UPDATE platform.packages SET wanted = FALSE WHERE app_id = $1`, appID); err != nil {
		t.Fatal(err)
	}
	pass()
	if s := read(t, db); s.status != "STOPPED" || len(engine.running) != 0 {
		t.Fatalf("a package nobody wants: %+v, containers %v", s, engine.running)
	}
}

// A package's role reaches its own schema and nothing of the platform's.
func TestAPackagesRoleOwnsItsSchemaAndNothingElse(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	r := &Runner{DB: db, Secret: []byte("s")}
	dsn, err := r.provision(ctx, slug, appID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.provision(ctx, slug, appID); err != nil {
		t.Fatalf("provisioning twice: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, `CREATE TABLE notes (body varchar(10)); INSERT INTO notes VALUES ('hi')`); err != nil {
		t.Fatalf("its own schema: %v", err)
	}
	var where string
	if err := conn.QueryRow(ctx, `SELECT table_schema FROM information_schema.tables WHERE table_name = 'notes'`).Scan(&where); err != nil || where != "nexus_pkg_hello_test" {
		t.Errorf("notes landed in %q (%v)", where, err)
	}
	if _, err := conn.Exec(ctx, `SET ROLE nexus_pkg_hello_test_tenant; SELECT 1 FROM notes LIMIT 0; RESET ROLE`); err == nil {
		t.Error("the workspace role read a table the app never granted it")
	}
	_, _ = conn.Exec(ctx, `RESET ROLE`)
	for _, table := range []string{"workspace.users", "registry.apps", "registry.workspaces", "platform.packages", "workspace.app_installations"} {
		if _, err := conn.Exec(ctx, `SELECT 1 FROM `+table+` LIMIT 1`); err == nil {
			t.Errorf("a package's role read %s", table)
		}
	}
}

// The verifier is the one the RFC describes: RFC 7677's own example exchange
// (user "user", password "pencil") ends with the server signature
// v=6rriTRBi23WpRR/wtup+mMhUZUn/dB5nLTJRsjl95G4=, which only these two keys
// produce from that salt.
func TestTheVerifierIsTheOneSCRAMDescribes(t *testing.T) {
	salt, err := base64.StdEncoding.DecodeString("W22ZaJ0SNY7soEsUEjb6gQ==")
	if err != nil {
		t.Fatal(err)
	}
	got, err := scramVerifier("pencil", salt)
	if err != nil {
		t.Fatal(err)
	}
	const want = "SCRAM-SHA-256$4096:W22ZaJ0SNY7soEsUEjb6gQ==$" +
		"WG5d8oPm3OtcPnkdi4Uo7BkeZkBFzpcXkuLmtbsT4qY=:wfPLwcE6nTWhTAmQ7tl2KeoiWGPlZqQxSrmfPwDl2dU="
	if got != want {
		t.Fatalf("verifier = %s, want %s", got, want)
	}
}

// The database is told the verifier and never the password: what it stores is
// byte for byte what the statement carried. Had the statement carried the
// password, or a verifier PostgreSQL did not recognise as one, the server
// would have hashed it under a salt of its own and the two would differ.
//
// That the verifier is the right one for the password is the test above, and
// TestAPackagesRoleOwnsItsSchemaAndNothingElse signing in with the address
// provision returns.
func TestAPackagesPasswordReachesTheDatabaseOnlyAsItsVerifier(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	r := &Runner{DB: db, Secret: []byte("s")}
	if _, err := r.provision(ctx, slug, appID); err != nil {
		t.Fatal(err)
	}
	sent, err := scramVerifier(r.password(appID), r.passwordSalt(appID))
	if err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := db.QueryRow(ctx,
		`SELECT COALESCE(rolpassword, '') FROM pg_authid WHERE rolname = $1`, PackageRole(slug)).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != sent {
		t.Fatalf("the role's stored password is not the verifier that was sent (stored one begins %.14q)", stored)
	}
}

// A package's address is the package's role, where the database is and which
// one it is — and of the owner's own address, nothing: not credentials that
// rode in its query string, not its options or search_path, and not the whole
// of it when it is in keyword form and has no user to swap.
func TestAPackagesAddressCarriesNothingOfTheOwners(t *testing.T) {
	t.Setenv("PGDATABASE", "")
	const role, password = "nexus_pkg_hello_test", "0123456789abcdef"
	for why, c := range map[string]struct{ owner, dbHost, want string }{
		"only the transport setting is kept": {
			owner: "postgres://postgres:ownersecret@db:5432/nexus?sslmode=disable&application_name=runner" +
				"&options=-c%20search_path%3Dregistry&search_path=registry&connect_timeout=5",
			want: "postgres://nexus_pkg_hello_test:0123456789abcdef@db:5432/nexus?sslmode=disable",
		},
		"credentials in the query string": {
			owner: "postgres://db:5432/nexus?user=postgres&password=ownersecret",
			want:  "postgres://nexus_pkg_hello_test:0123456789abcdef@db:5432/nexus",
		},
		"an address in keyword form": {
			owner: "host=db port=5433 user=postgres password=ownersecret dbname=nexus sslmode=disable",
			want:  "postgres://nexus_pkg_hello_test:0123456789abcdef@db:5433/nexus",
		},
		"the host a container reaches the database by": {
			owner:  "postgres://postgres:ownersecret@127.0.0.1:5432/nexus?sslmode=require",
			dbHost: "postgres:5432",
			want:   "postgres://nexus_pkg_hello_test:0123456789abcdef@postgres:5432/nexus?sslmode=require",
		},
		"an IPv6 host": {
			owner: "postgres://postgres:ownersecret@[::1]:5433/nexus?sslmode=disable",
			want:  "postgres://nexus_pkg_hello_test:0123456789abcdef@[::1]:5433/nexus?sslmode=disable",
		},
		"no database named, so the one called after the owner": {
			owner: "postgres://postgres:ownersecret@db:5432?sslmode=disable",
			want:  "postgres://nexus_pkg_hello_test:0123456789abcdef@db:5432/postgres?sslmode=disable",
		},
		"a unix socket, with the host a container uses": {
			owner:  "postgres:///nexus?host=/var/run/postgresql&user=postgres&password=ownersecret",
			dbHost: "postgres:5432",
			want:   "postgres://nexus_pkg_hello_test:0123456789abcdef@postgres:5432/nexus",
		},
	} {
		owner, err := pgx.ParseConfig(c.owner)
		if err != nil {
			t.Fatalf("%s: %v", why, err)
		}
		got, err := packageDSN(owner, role, password, c.dbHost)
		if err != nil {
			t.Errorf("%s: %v", why, err)
			continue
		}
		if got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", why, got, c.want)
		}
		if strings.Contains(got, "ownersecret") {
			t.Errorf("%s: the owner's password is in the package's address", why)
		}
	}

	// A socket is a file of the runner's own machine: there is no address to
	// build from it, and saying so is better than a container that cannot
	// connect.
	owner, err := pgx.ParseConfig("postgres:///nexus?host=/var/run/postgresql&user=postgres")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := packageDSN(owner, role, password, ""); err == nil {
		t.Errorf("a unix socket produced the address %s", got)
	}
}

// A role that is more than a package's role is given no address: one that can
// become a role of the platform's, or that owns something besides its schema.
// Its attributes cannot be tested this way — provision takes them away before
// it looks.
func TestARoleThatIsMoreThanAPackagesIsRefused(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	t.Cleanup(func() { _, _ = db.Exec(ctx, `DROP SCHEMA IF EXISTS nexus_pkg_hello_test_more CASCADE`) })
	r := &Runner{DB: db, Secret: []byte("s")}
	if _, err := r.provision(ctx, slug, appID); err != nil {
		t.Fatal(err)
	}

	for why, c := range map[string]struct{ give, take, want string }{
		"a member of the platform's workspace role": {
			give: `GRANT gerege_nexus_workspace TO nexus_pkg_hello_test`,
			take: `REVOKE gerege_nexus_workspace FROM nexus_pkg_hello_test`,
			want: "gerege_nexus_workspace",
		},
		"the owner of a second schema": {
			give: `CREATE SCHEMA nexus_pkg_hello_test_more AUTHORIZATION nexus_pkg_hello_test`,
			take: `DROP SCHEMA nexus_pkg_hello_test_more`,
			want: "nexus_pkg_hello_test_more",
		},
	} {
		if _, err := db.Exec(ctx, c.give); err != nil {
			t.Fatalf("%s: %v", why, err)
		}
		dsn, err := r.provision(ctx, slug, appID)
		if _, takeErr := db.Exec(ctx, c.take); takeErr != nil {
			t.Fatalf("%s: %v", why, takeErr)
		}
		if err == nil || dsn != "" {
			t.Errorf("%s was given an address", why)
		} else if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s was refused without saying why: %v", why, err)
		}
	}

	if _, err := r.provision(ctx, slug, appID); err != nil {
		t.Fatalf("the role as provision makes it was refused: %v", err)
	}
}

// A package's workspace role is its own: where another package already signs in
// as it, nothing is granted to it and the package is given no address.
func TestAWorkspaceRoleAnotherPackageSignsInAsIsRefused(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	clean := func() {
		_, _ = db.Exec(ctx, `DROP SCHEMA IF EXISTS nexus_pkg_hello_test_tenant CASCADE`)
		_, _ = db.Exec(ctx, `DROP ROLE IF EXISTS nexus_pkg_hello_test_tenant`)
		_, _ = db.Exec(ctx, `DROP ROLE IF EXISTS nexus_pkg_hello_test_tenant_tenant`)
	}
	clean()
	t.Cleanup(clean)
	r := &Runner{DB: db, Secret: []byte("s")}
	if _, err := r.provision(ctx, slug+"-tenant", "mn.example.other"); err != nil {
		t.Fatalf("the package that was there first: %v", err)
	}
	if dsn, err := r.provision(ctx, slug, appID); err == nil || dsn != "" || !strings.Contains(err.Error(), slug+"-tenant") {
		t.Errorf("a package whose workspace role another signs in as was provisioned (%v)", err)
	}
	clean()
	if _, err := r.provision(ctx, slug, appID); err != nil {
		t.Errorf("after the other package was removed: %v", err)
	}
}

// What the runner refuses before it pulls, starts or writes as the database
// owner, whatever reached platform.packages.
func TestARowIsAdmittedOnlyWhenItIsWhatItSays(t *testing.T) {
	r := &Runner{Registries: []string{"ghcr.io/gerege-systems/"}}
	good := func() row {
		m := catalog.Manifest{ID: appID, Name: "Hello", Version: "1.0.0", Type: catalog.TypePackage,
			Package: &catalog.PackageSpec{Image: "ghcr.io/gerege-systems/hello@sha256:" + strings.Repeat("a", 64), Port: 8080}}
		return row{appID: appID, slug: "hello", desiredVersion: "1.0.0", manifest: m}
	}
	if err := r.admissible(good()); err != nil {
		t.Fatalf("a good row was refused: %v", err)
	}
	for why, change := range map[string]func(*row){
		"a slug that would be SQL":          func(p *row) { p.slug = "x'; DROP ROLE postgres; --" },
		"an upper-case slug":                func(p *row) { p.slug = "Hello" },
		"another package's workspace role":  func(p *row) { p.slug = "hello-tenant" },
		"a version that is not a release":   func(p *row) { p.desiredVersion, p.manifest.Version = "1.0", "1.0" },
		"a manifest for another app":        func(p *row) { p.manifest.ID = "mn.other.app" },
		"a manifest for another version":    func(p *row) { p.manifest.Version = "1.0.1" },
		"an image from another registry":    func(p *row) { p.manifest.Package.Image = "docker.io/evil/x@sha256:" + strings.Repeat("b", 64) },
		"an image by tag":                   func(p *row) { p.manifest.Package.Image = "ghcr.io/gerege-systems/hello:latest" },
		"a setting that replaces the role":  func(p *row) { p.manifest.Package.Config = []string{"DATABASE_URL"} },
		"a setting in the platform's names": func(p *row) { p.manifest.Package.Config = []string{"NEXUS_ISSUER"} },
	} {
		p := good()
		change(&p)
		if err := r.admissible(p); err == nil {
			t.Errorf("%s was admitted", why)
		}
	}
	if err := (&Runner{}).admissible(good()); err == nil {
		t.Error("a runner with no registries admitted an image")
	}
}

// A row is deployed only as the signed catalogue describes it, and its manifest
// is the catalogue's; a row the catalogue does not vouch for is never pulled.
func TestARowIsDeployedOnlyAsTheSignedCatalogueDescribesIt(t *testing.T) {
	image := "ghcr.io/gerege-systems/hello@sha256:" + strings.Repeat("a", 64)
	entry := func() catalog.CatalogApp {
		return catalog.CatalogApp{ID: appID, Slug: "hello", Version: "1.0.0", Manifest: catalog.Manifest{
			ID: appID, Name: "Hello", Version: "1.0.0", Type: catalog.TypePackage,
			Package: &catalog.PackageSpec{Image: image, Port: 9090},
		}}
	}
	good := func() row {
		m := catalog.Manifest{ID: appID, Name: "Hello", Version: "1.0.0", Type: catalog.TypePackage,
			Package: &catalog.PackageSpec{Image: image, Port: 8080}}
		return row{appID: appID, slug: "hello", wanted: true, desiredVersion: "1.0.0", manifest: m}
	}
	runner := func(apps []catalog.CatalogApp, err error) (*Runner, *fakeEngine) {
		engine := &fakeEngine{}
		return &Runner{Engine: engine, Registries: []string{"ghcr.io/gerege-systems/"},
			Catalogue: func(context.Context) ([]catalog.CatalogApp, error) { return apps, err }}, engine
	}
	ctx := context.Background()

	r, _ := runner([]catalog.CatalogApp{entry()}, nil)
	p, err := r.signed(ctx, good())
	if err != nil {
		t.Fatalf("a row the catalogue signs was refused: %v", err)
	}
	if p.manifest.Package.Port != 9090 {
		t.Errorf("the row's manifest was kept (port %d); the catalogue's should replace it", p.manifest.Package.Port)
	}
	if p, err := (&Runner{}).signed(ctx, good()); err != nil || p.manifest.Package.Port != 8080 {
		t.Errorf("a runner with no catalogue changed the row: %v", err)
	}

	for why, catalogue := range map[string]func() ([]catalog.CatalogApp, error){
		"a catalogue that could not be read": func() ([]catalog.CatalogApp, error) { return nil, errors.New("registry answered 503") },
		"an app the catalogue does not have": func() ([]catalog.CatalogApp, error) { return nil, nil },
		"another version": func() ([]catalog.CatalogApp, error) {
			e := entry()
			e.Version = "1.0.1"
			return []catalog.CatalogApp{e}, nil
		},
		"another slug": func() ([]catalog.CatalogApp, error) {
			e := entry()
			e.Slug = "other"
			return []catalog.CatalogApp{e}, nil
		},
		"another image": func() ([]catalog.CatalogApp, error) {
			e := entry()
			e.Manifest.Package.Image = "ghcr.io/gerege-systems/hello@sha256:" + strings.Repeat("b", 64)
			return []catalog.CatalogApp{e}, nil
		},
	} {
		apps, readErr := catalogue()
		r, engine := runner(apps, readErr)
		err := r.deploy(ctx, good())
		if !errors.Is(err, errUnsigned) {
			t.Errorf("%s: deploy answered %v, want a refusal", why, err)
		}
		if len(engine.pulled) != 0 || len(engine.running) != 0 {
			t.Errorf("%s: the runner pulled %v and started %v", why, engine.pulled, engine.running)
		}
	}
}

// Two deployments on one Docker host run the same app version side by side.
func TestContainerNameIsPerDeployment(t *testing.T) {
	a := (&Runner{Network: "nexus_packages"}).containerName("document", "1.10.1")
	b := (&Runner{Network: "enotary_packages"}).containerName("document", "1.10.1")
	if a == b || a != "nexus_packages-pkg-document-1-10-1" {
		t.Fatalf("names %q and %q", a, b)
	}
}
