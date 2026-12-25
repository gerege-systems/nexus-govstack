/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package packagerunner runs package apps (docs/PACKAGES.md): it reads what
// platform.packages says should run and makes Docker and the database agree.
//
// It is its own process (cmd/package-runner) because it holds the two things
// the API must not: the Docker socket and the database owner's credentials.
// The API writes wishes into platform.packages; this writes back what
// happened. Neither calls the other.
package packagerunner

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/catalog"
)

// Runner reconciles platform.packages with Docker.
type Runner struct {
	// DB is the owner's pool: it creates roles and schemas.
	DB     *pgxpool.Pool
	Engine Engine
	// Network is the Docker network the packages, the API and this runner share.
	Network string
	// Issuer and JWKSURL are handed to every package (appsdk.EnvIssuer, EnvJWKSURL).
	Issuer, JWKSURL string
	// Secret derives each package's database password, so nothing has to store one.
	Secret []byte
	// DBHost is host:port as a container reaches PostgreSQL; empty means the
	// host in DB's own address.
	DBHost string
	// Healthy waits for a started container. Defaults to polling /healthz.
	Healthy func(ctx context.Context, endpoint string) error
	// Config returns an operator setting a manifest names (package.config).
	// Defaults to the runner's environment: PKG_<SLUG>_<NAME>.
	Config func(slug, name string) string
	// Registries are the image prefixes this deployment pulls from
	// ("ghcr.io/gerege-systems/"). Empty pulls from none: a package naming an
	// image elsewhere is refused, whatever the catalogue says.
	Registries []string
	// Catalogue is the signed catalogue as this process verified it
	// (cmd/package-runner: the registry's document under APPSTORE_PUBLIC_KEY).
	// A row is deployed only as an entry there describes it, because
	// platform.packages is written by the API, and whoever can write that
	// table would otherwise choose the image. Nil skips the check: a runner
	// given no registry, which main reports when it starts.
	Catalogue func(ctx context.Context) ([]catalog.CatalogApp, error)
	// Enforce reports whether settings.AppsIsolation is enforce: a container
	// then runs as packageUser within its limits (containerFor). Nil, or
	// false, is warn: the container keeps what it had before the rule, and a
	// package that would be held to it is logged once per process.
	Enforce func() bool

	warnedMu sync.Mutex
	warned   map[string]bool
}

// warnIsolation logs, once per package per process, that appID's container is
// started as it was before the container rule, and what enforce would change.
func (r *Runner) warnIsolation(appID string) {
	r.warnedMu.Lock()
	first := !r.warned[appID]
	if first {
		if r.warned == nil {
			r.warned = map[string]bool{}
		}
		r.warned[appID] = true
	}
	r.warnedMu.Unlock()
	if first {
		slog.Warn("package-runner: apps.isolation is warn; the container keeps its image's user and the limits it had. "+
			"Under enforce it runs as uid 65532, writing only /tmp, without swap, at 512 MB and one CPU unless "+
			"its manifest sets package.memory_mb and package.milli_cpu",
			"rule", "package_container", "app_id", appID)
	}
}

// errUnsigned is a row the signed catalogue does not describe. It is not a
// failure of that version — the catalogue this runner holds may not have
// caught up yet — so the row is asked about again on the next pass rather than
// marked failed; one nobody signed is refused, and logged, on every pass.
var errUnsigned = errors.New("refused: not as the signed catalogue describes it")

// signed is p as the signed catalogue describes it: the entry for its app, at
// its version, on its slug, naming the very image the row names. The entry's
// manifest then replaces the row's, so the port, the settings and the limits
// a container gets are the catalogue's too.
func (r *Runner) signed(ctx context.Context, p row) (row, error) {
	if r.Catalogue == nil {
		return p, nil
	}
	apps, err := r.Catalogue(ctx)
	if err != nil {
		return p, fmt.Errorf("%w: the catalogue could not be read: %w", errUnsigned, err)
	}
	for _, app := range apps {
		if app.ID != p.appID {
			continue
		}
		switch {
		case app.Version != p.desiredVersion:
			return p, fmt.Errorf("%w: it has %s at %s, the row %s", errUnsigned, p.appID, app.Version, p.desiredVersion)
		case app.Slug != p.slug:
			return p, fmt.Errorf("%w: it gives %s the slug %q, the row %q", errUnsigned, p.appID, app.Slug, p.slug)
		case app.Manifest.Package == nil || p.manifest.Package == nil || app.Manifest.Package.Image != p.manifest.Package.Image:
			return p, fmt.Errorf("%w: the row's image for %s %s is not the one it names", errUnsigned, p.appID, p.desiredVersion)
		}
		p.manifest = app.Manifest
		return p, nil
	}
	return p, fmt.Errorf("%w: %s is not in it", errUnsigned, p.appID)
}

var (
	slugPattern    = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$`)
	versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]{1,40})?$`)
)

// admissible is what a row has to be before anything is pulled, started or
// written as the database owner. The row comes from the API, which took it
// from a signed catalogue; this does not rely on either. The slug and the
// version become a role, a schema and a container name.
func (r *Runner) admissible(p row) error {
	switch {
	case !slugPattern.MatchString(p.slug):
		return fmt.Errorf("refused: slug %q is not a package slug", p.slug)
	case !catalog.IsPackageRoleSlug(p.slug):
		// One that already runs keeps running; it is its next version that
		// needs another slug.
		return fmt.Errorf("refused: slug %q ends in -tenant, which names another package's database role; the package needs another slug", p.slug)
	case !versionPattern.MatchString(p.desiredVersion):
		return fmt.Errorf("refused: version %q is not a release version", p.desiredVersion)
	case p.manifest.ID != p.appID || p.manifest.Version != p.desiredVersion:
		return fmt.Errorf("refused: the manifest is %s %s, the row %s %s", p.manifest.ID, p.manifest.Version, p.appID, p.desiredVersion)
	}
	if err := catalog.ValidateManifest(p.manifest, ""); err != nil {
		return fmt.Errorf("refused: %w", err)
	}
	if !p.manifest.IsPackage() || p.manifest.Package == nil {
		return errors.New("refused: the manifest is not a package")
	}
	for _, prefix := range r.Registries {
		if prefix != "" && strings.HasPrefix(p.manifest.Package.Image, prefix) {
			return nil
		}
	}
	return fmt.Errorf("refused: %s is not from a registry this deployment pulls from", p.manifest.Package.Image)
}

type row struct {
	appID, slug                 string
	wanted                      bool
	desiredVersion              string
	manifest                    catalog.Manifest
	approved                    string
	runningVersion, runningName string
	failedVersion               string
}

// Reconcile makes one pass over every package. One package failing does not
// stop the others; each records its own outcome.
func (r *Runner) Reconcile(ctx context.Context) error {
	rows, err := r.DB.Query(ctx, `
		SELECT app_id, slug, wanted, desired_version, desired_manifest, approved_version,
		       running_version, failed_version
		  FROM platform.packages ORDER BY app_id`)
	if err != nil {
		return err
	}
	pkgs, err := pgx.CollectRows(rows, func(cr pgx.CollectableRow) (row, error) {
		var p row
		var manifest []byte
		err := cr.Scan(&p.appID, &p.slug, &p.wanted, &p.desiredVersion, &manifest, &p.approved,
			&p.runningVersion, &p.failedVersion)
		if err == nil {
			err = json.Unmarshal(manifest, &p.manifest)
		}
		if p.runningVersion != "" {
			p.runningName = r.containerName(p.slug, p.runningVersion)
		}
		return p, err
	})
	if err != nil {
		return err
	}
	for _, p := range pkgs {
		r.reconcileOne(ctx, p)
	}
	return nil
}

func (r *Runner) reconcileOne(ctx context.Context, p row) {
	log := slog.With("app_id", p.appID)
	switch {
	case !p.wanted:
		if p.runningVersion == "" {
			return
		}
		if err := r.Engine.Remove(ctx, p.runningName); err != nil {
			r.record(ctx, p.appID, `status = status, last_error = $2`, err.Error())
			return
		}
		r.record(ctx, p.appID, `status = 'STOPPED', running_version = '', running_image = '', endpoint = '', last_error = $2`, "")
		log.Info("package stopped")
		return
	case p.desiredVersion == p.runningVersion:
		return
	case p.desiredVersion == p.failedVersion:
		// Tried and failed; a new version or an operator clearing it retries.
		return
	case majorBump(p.runningVersion, p.desiredVersion) && p.approved != p.desiredVersion:
		r.record(ctx, p.appID, `status = 'HELD', last_error = $2`,
			fmt.Sprintf("%s → %s is a major update and waits for the operator", p.runningVersion, p.desiredVersion))
		return
	}

	err := r.deploy(ctx, p)
	if err == nil {
		log.Info("package running", "version", p.desiredVersion, "previous", p.runningVersion)
		return
	}
	if errors.Is(err, errUnsigned) {
		log.Error("package refused; the previous version keeps serving", "version", p.desiredVersion, "error", err)
		r.record(ctx, p.appID, `status = status, last_error = $2`, trim(err.Error()))
		return
	}
	log.Error("package update failed; the previous version keeps serving", "version", p.desiredVersion, "error", err)
	status := "FAILED"
	if p.runningVersion != "" {
		status = "RUNNING"
	}
	r.record(ctx, p.appID, `status = $3, failed_version = $4, last_error = $2`, trim(err.Error()), status, p.desiredVersion)
}

// deploy starts the desired version beside the running one, switches to it
// once it is healthy, and only then removes the old. Any failure removes the
// new container and leaves the old one exactly as it was.
//
// Its database migrations are not undone: a package's migrations have to be
// ones the previous version can still run against (docs/PACKAGES.md).
func (r *Runner) deploy(ctx context.Context, p row) error {
	p, err := r.signed(ctx, p)
	if err != nil {
		return err
	}
	if err := r.admissible(p); err != nil {
		return err
	}
	spec := p.manifest.Package
	dsn, err := r.provision(ctx, p.slug, p.appID)
	if err != nil {
		return err
	}
	env := []string{
		"PORT=" + fmt.Sprint(spec.Port),
		"NEXUS_ISSUER=" + r.Issuer,
		"DATABASE_URL=" + dsn,
	}
	if r.JWKSURL != "" {
		env = append(env, "NEXUS_JWKS_URL="+r.JWKSURL)
	}
	for _, name := range spec.Config {
		env = append(env, name+"="+r.config(p.slug, name))
	}

	name := r.containerName(p.slug, p.desiredVersion)
	if err := r.Engine.Pull(ctx, spec.Image); err != nil {
		return err
	}
	_ = r.Engine.Remove(ctx, name) // a leftover from an interrupted attempt
	enforce := r.Enforce != nil && r.Enforce()
	if !enforce && !declaresLimits(spec) {
		r.warnIsolation(p.appID)
	}
	user, memory, swap, nanoCPUs := containerFor(spec, enforce)
	if err := r.Engine.Start(ctx, Container{
		Name: name, Image: spec.Image, Network: r.Network, Env: env,
		Labels: map[string]string{"io.gerege.nexus.package": p.appID, "io.gerege.nexus.version": p.desiredVersion},
		User:   user, Memory: memory, MemorySwap: swap, NanoCPUs: nanoCPUs,
	}); err != nil {
		_ = r.Engine.Remove(ctx, name)
		return err
	}
	endpoint := fmt.Sprintf("http://%s:%d", name, spec.Port)
	if err := r.healthy(ctx, endpoint); err != nil {
		_ = r.Engine.Remove(ctx, name)
		return err
	}
	r.record(ctx, p.appID, `status = 'RUNNING', running_version = $3, running_image = $4, endpoint = $5,
		failed_version = '', last_error = $2`, "", p.desiredVersion, spec.Image, endpoint)
	if p.runningName != "" && p.runningName != name {
		if err := r.Engine.Remove(ctx, p.runningName); err != nil {
			slog.Warn("the previous version could not be removed", "app_id", p.appID, "error", err)
		}
	}
	return nil
}

func (r *Runner) record(ctx context.Context, appID, set string, args ...any) {
	if _, err := r.DB.Exec(ctx, `UPDATE platform.packages SET `+set+`, updated_at = NOW() WHERE app_id = $1`,
		append([]any{appID}, args...)...); err != nil {
		slog.Error("could not record a package's state", "app_id", appID, "error", err)
	}
}

// provision gives the package a role and a schema of the same name and
// returns the address it connects with. Idempotent: it runs before every
// deploy, so a password derived from a rotated secret is applied too.
//
// The role owns its schema and nothing else, and cannot bypass row-level
// security; what it may read elsewhere is what PUBLIC may, which the platform
// keeps to nothing (packagerunner_test asserts it).
func (r *Runner) provision(ctx context.Context, slug, appID string) (string, error) {
	role := PackageRole(slug)
	ident := pgx.Identifier{role}.Sanitize()
	workspace := pgx.Identifier{role + "_tenant"}.Sanitize()
	// The workspace role never signs in. One that does was made as the package
	// "<slug>-tenant", before such a slug was refused, and would be given what
	// this package keeps for its own requests.
	var signsIn bool
	if err := r.DB.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1::name AND rolcanlogin)`, role+"_tenant").Scan(&signsIn); err != nil {
		return "", fmt.Errorf("provision the database for %s: %w", appID, err)
	}
	if signsIn {
		return "", fmt.Errorf("provision the database for %s: refused: the role %s_tenant is the sign-in of the package %s-tenant; "+
			"remove that package, its schema and its roles first", appID, role, slug)
	}
	password := r.password(appID)
	verifier, err := scramVerifier(password, r.passwordSalt(appID))
	if err != nil {
		return "", fmt.Errorf("provision the database for %s: %w", appID, err)
	}
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{sql: fmt.Sprintf(`DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '%s') THEN CREATE ROLE %s; END IF; END $$`, role, ident)},
		// The password itself is never in a statement. A utility statement
		// takes no bind parameters, so its text reaches the server whole, and
		// from there the server's log (log_statement, a statement that failed)
		// and pg_stat_statements. What it carries instead is the SCRAM
		// verifier PostgreSQL would have derived and stored anyway, which it
		// recognises and keeps as it is. The literal is quoted by pgx: the
		// simple protocol is its one mode that writes an argument into the
		// text, with its own escaping.
		{
			sql:  fmt.Sprintf(`ALTER ROLE %s WITH LOGIN PASSWORD $1 NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT`, ident),
			args: []any{pgx.QueryExecModeSimpleProtocol, verifier},
		},
		{sql: fmt.Sprintf(`CREATE SCHEMA IF NOT EXISTS %s AUTHORIZATION %s`, ident, ident)},
		{sql: fmt.Sprintf(`ALTER ROLE %s SET search_path = %s`, ident, ident)},
		// The role a request runs as once it is bound to a workspace or a
		// person, as gerege_nexus_workspace is for a compiled module: the app's
		// policies are written TO it, and the login role becomes it with
		// SET ROLE (appsdk/modulehost). NOINHERIT on the login role means
		// nothing of it applies until then.
		{sql: fmt.Sprintf(`DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '%s') THEN CREATE ROLE %s NOLOGIN NOBYPASSRLS; END IF; END $$`, role+"_tenant", workspace)},
		{sql: fmt.Sprintf(`GRANT %s TO %s`, workspace, ident)},
		{sql: fmt.Sprintf(`GRANT USAGE ON SCHEMA %s TO %s`, ident, workspace)},
		// The platform's public reader (nexus.PublicRead), so a page anybody
		// may open — a verification link — reads through the same narrow role
		// it does in a compiled module. What it may read of the platform's own
		// is public by definition.
		{sql: fmt.Sprintf(`DO $$ BEGIN IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'gerege_nexus_public') THEN GRANT gerege_nexus_public TO %s; END IF; END $$`, ident)},
	} {
		// This error is recorded in platform.packages and logged. It stays
		// what pgx makes it — the server's message and SQLSTATE — and is never
		// given the statement.
		if _, err := r.DB.Exec(ctx, stmt.sql, stmt.args...); err != nil {
			return "", fmt.Errorf("provision the database for %s: %w", appID, err)
		}
	}
	if err := r.assertPackageRole(ctx, role); err != nil {
		return "", fmt.Errorf("provision the database for %s: %w", appID, err)
	}
	dsn, err := packageDSN(r.DB.Config().ConnConfig, role, password, r.DBHost)
	if err != nil {
		return "", fmt.Errorf("provision the database for %s: %w", appID, err)
	}
	return dsn, nil
}

// publicReaderRole is nexus.PublicRole, named here rather than imported: this
// process carries as little of the platform as it can.
const publicReaderRole = "gerege_nexus_public"

// packageRoleCheck reads everything about a package's role that would make it
// more than one: an attribute that steps outside the policies, a role it could
// SET ROLE to other than the two provision grants it, a schema it owns besides
// its own, the database itself.
const packageRoleCheck = `
	SELECT r.rolsuper, r.rolbypassrls, r.rolcreaterole, r.rolcreatedb, r.rolreplication,
	       COALESCE((SELECT string_agg(m.rolname::text, ', ' ORDER BY m.rolname)
	                   FROM pg_roles m
	                  WHERE m.oid <> r.oid AND m.rolname::text <> ALL ($2::text[])
	                    AND pg_has_role(r.oid, m.oid, 'MEMBER')), ''),
	       COALESCE((SELECT string_agg(n.nspname::text, ', ' ORDER BY n.nspname)
	                   FROM pg_namespace n
	                  WHERE n.nspowner = r.oid AND n.nspname <> r.rolname), ''),
	       EXISTS (SELECT 1 FROM pg_database d WHERE d.datname = current_database() AND d.datdba = r.oid)
	  FROM pg_roles r WHERE r.rolname = $1::name`

// assertPackageRole refuses to hand out an address for a role that is not what
// provision means it to be.
//
// The statements above take the attributes away on every run, so on a role
// this runner made the answer is always the same. It is asked anyway, because
// the role is found by name: one that somebody granted a platform role to, or
// that exists already under the same name owning something else, would be
// given a password and put in a container's environment like any other. The
// membership rule is a list of what is allowed, not of what is dangerous — a
// package's role is this runner's to shape, and a grant made by hand is one
// nobody reviewing a package can see.
func (r *Runner) assertPackageRole(ctx context.Context, role string) error {
	var super, bypassRLS, createRole, createDB, replication, ownsDatabase bool
	var memberOf, ownsSchemas string
	err := r.DB.QueryRow(ctx, packageRoleCheck, role, []string{role + "_tenant", publicReaderRole}).
		Scan(&super, &bypassRLS, &createRole, &createDB, &replication, &memberOf, &ownsSchemas, &ownsDatabase)
	if err != nil {
		return fmt.Errorf("inspect role %s: %w", role, err)
	}
	var faults []string
	for _, attribute := range []struct {
		name string
		held bool
	}{
		{"SUPERUSER", super}, {"BYPASSRLS", bypassRLS}, {"CREATEROLE", createRole},
		{"CREATEDB", createDB}, {"REPLICATION", replication},
	} {
		if attribute.held {
			faults = append(faults, "has "+attribute.name)
		}
	}
	if memberOf != "" {
		faults = append(faults, "is a member of "+memberOf)
	}
	if ownsSchemas != "" {
		faults = append(faults, "owns schema "+ownsSchemas)
	}
	if ownsDatabase {
		faults = append(faults, "owns the database")
	}
	if len(faults) > 0 {
		return fmt.Errorf("refused: role %s %s", role, strings.Join(faults, "; "))
	}
	return nil
}

// packageDSN is the address a package connects with, built from named parts:
// the package's role and password, where the database is, which database, and
// whether to use TLS. Nothing else of the owner's own address travels.
//
// It used to be the owner's address with the user and password swapped, which
// kept whatever else that address held. A query string carries credentials as
// readily as the authority does (?user=…&password=…, and they win over it), as
// well as options, a search_path, the paths of the owner's key and certificate;
// an address in keyword form has no authority to swap at all and went into the
// container whole. All of that was the owner's, in the environment of code the
// owner's credentials exist to be kept from.
//
// sslmode is carried when the owner's address is a URL that names one, because
// a driver that defaults to requiring TLS could not otherwise reach a database
// that has none. The root certificate is not: its path is a file of this
// process, and a package verifies against the roots in its own image.
func packageDSN(owner *pgx.ConnConfig, role, password, dbHost string) (string, error) {
	host := dbHost
	if host == "" {
		network, address := pgconn.NetworkAddress(owner.Host, owner.Port)
		if network != "tcp" {
			return "", errors.New("the runner reaches PostgreSQL over a unix socket, which no container shares: " +
				"set PACKAGE_DB_HOST to host:port as a container reaches it")
		}
		host = address
	}
	// A connection that names no database is given the one named after its
	// user, so that is where the owner — and the package's schema — is.
	database := owner.Database
	if database == "" {
		database = owner.User
	}
	u := url.URL{Scheme: "postgres", User: url.UserPassword(role, password), Host: host, Path: "/" + database}
	if mode := ownerSSLMode(owner.ConnString()); mode != "" {
		u.RawQuery = url.Values{"sslmode": {mode}}.Encode()
	}
	return u.String(), nil
}

// ownerSSLMode is the sslmode the owner's address names, when it is a URL and
// the mode is one PostgreSQL has. Anything else is "", the driver's default. A
// parse failure is not returned: its text is the address, password and all.
func ownerSSLMode(connString string) string {
	if !strings.HasPrefix(connString, "postgres://") && !strings.HasPrefix(connString, "postgresql://") {
		return ""
	}
	u, err := url.Parse(connString)
	if err != nil {
		return ""
	}
	switch mode := u.Query().Get("sslmode"); mode {
	case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
		return mode
	}
	return ""
}

// PackageRole is the database role, and the schema, a package runs as.
func PackageRole(slug string) string { return "nexus_pkg_" + strings.ReplaceAll(slug, "-", "_") }

// password is what a package signs in with: derived, so nothing stores it. It
// travels in the package's DATABASE_URL and nowhere else — the database is
// given scramVerifier of it, never the password.
func (r *Runner) password(appID string) string {
	mac := hmac.New(sha256.New, r.Secret)
	mac.Write([]byte("package-db:" + appID))
	return hex.EncodeToString(mac.Sum(nil))[:40]
}

// passwordSalt is the salt of that password's verifier. Derived like the
// password rather than drawn at random, so provisioning — which runs before
// every deploy — sends the same statement each time. A SCRAM salt is not a
// secret: the server hands it to anybody who starts a sign-in as the role.
func (r *Runner) passwordSalt(appID string) []byte {
	mac := hmac.New(sha256.New, r.Secret)
	mac.Write([]byte("package-db-salt:" + appID))
	return mac.Sum(nil)[:16]
}

// scramIterations is PostgreSQL's own default (scram_iterations).
const scramIterations = 4096

// scramVerifier is password as PostgreSQL stores it for SCRAM-SHA-256
// (RFC 5802, RFC 7677): SCRAM-SHA-256$<iterations>:<salt>$<StoredKey>:<ServerKey>.
// A PASSWORD of that shape is kept as it is instead of being hashed again.
//
// The password is not SASLprep-normalised because it does not need to be: it
// is the hex of password above. Any other input would have to be normalised
// first, as the server normalises what a client signs in with.
func scramVerifier(password string, salt []byte) (string, error) {
	salted, err := pbkdf2.Key(sha256.New, password, salt, scramIterations, sha256.Size)
	if err != nil {
		return "", fmt.Errorf("derive the SCRAM verifier: %w", err)
	}
	sign := func(label string) []byte {
		mac := hmac.New(sha256.New, salted)
		mac.Write([]byte(label))
		return mac.Sum(nil)
	}
	storedKey := sha256.Sum256(sign("Client Key"))
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", scramIterations,
		base64.StdEncoding.EncodeToString(salt),
		base64.StdEncoding.EncodeToString(storedKey[:]),
		base64.StdEncoding.EncodeToString(sign("Server Key"))), nil
}

func (r *Runner) config(slug, name string) string {
	if r.Config != nil {
		return r.Config(slug, name)
	}
	return os.Getenv(catalog.PackageSetting(slug, name))
}

func (r *Runner) healthy(ctx context.Context, endpoint string) error {
	if r.Healthy != nil {
		return r.Healthy(ctx, endpoint)
	}
	return pollHealth(ctx, endpoint, 2*time.Minute)
}

func pollHealth(ctx context.Context, endpoint string, within time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	client := &http.Client{Timeout: 5 * time.Second}
	var last error
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/healthz", nil)
		res, err := client.Do(req)
		if err == nil {
			_ = res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return nil
			}
			last = fmt.Errorf("/healthz answered %d", res.StatusCode)
		} else {
			last = err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("not healthy within %s: %w", within, last)
		case <-time.After(2 * time.Second):
		}
	}
}

// majorBump reports whether to is a later major version than from. Nothing
// running yet is not a bump: a first install is the operator's act already.
func majorBump(from, to string) bool {
	if from == "" {
		return false
	}
	f, err1 := semver.NewVersion(from)
	t, err2 := semver.NewVersion(to)
	return err1 == nil && err2 == nil && t.Major() > f.Major()
}

func trim(s string) string {
	if len(s) > 2000 {
		return s[:2000]
	}
	return s
}
