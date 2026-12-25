package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.yaml.in/yaml/v3"
)

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// about is what is said of a database besides its schema.
type about struct {
	Name           string `json:"name"`
	Description    string `json:"description"`
	Institution    string `json:"institution"`
	Group          string `json:"group"`
	Classification string `json:"classification"` // open, restricted, confidential
	// RetentionDays is how long an archived record is kept; 0 is for ever.
	RetentionDays int `json:"retentionDays"`
	// RequireReader refuses a request that does not say who at the calling
	// system asks, and RequireBasis one that does not say why they may.
	RequireReader bool `json:"requireReader"`
	RequireBasis  bool `json:"requireBasis"`
	Sharing       bool `json:"sharing"`
}

type version struct {
	Version     string     `json:"version"`
	Schema      *Schema    `json:"schema,omitempty"`
	Disabled    bool       `json:"disabled"`
	DeletedAt   *time.Time `json:"-"`
	PublishedBy string     `json:"publishedBy"`
	PublishedAt time.Time  `json:"publishedAt"`
}

type database struct {
	ID   int64  `json:"id"`
	Code string `json:"code"`
	about
	State      string    `json:"state"` // draft, published, archived
	HasKey     bool      `json:"hasEncryptionKey"`
	CreatedAt  time.Time `json:"createdAt"`
	ModifiedAt time.Time `json:"modifiedAt"`
	ModifiedBy string    `json:"modifiedBy"`

	draft    *Schema
	next     int
	sealed   []byte
	all      []version      // oldest first, deleted ones too
	fields   map[int]placed // every field there is, by its newest name
	stored   *Field         // how records are kept
	archived bool
}

// alive are the versions that can be used.
func (d *database) alive() []version {
	return slices.DeleteFunc(slices.Clone(d.all), func(v version) bool { return v.DeletedAt != nil })
}

func (d *database) latest() *version {
	if all := d.alive(); len(all) > 0 {
		return &all[len(all)-1]
	}
	return nil
}

func (d *database) version(name string) *version {
	if name == "latest" {
		return d.latest()
	}
	for _, v := range d.alive() {
		if v.Version == name {
			return &v
		}
	}
	return nil
}

func schemas(all []version) []*Schema {
	out := make([]*Schema, len(all))
	for i, v := range all {
		out[i] = v.Schema
	}
	return out
}

// lock says for what a database is loaded: nothing while it is read, share
// while a record is written, and update while the database itself changes.
const (
	lockNone  = ""
	lockShare = " FOR SHARE"
	lockWrite = " FOR UPDATE"
)

func (g *registries) load(ctx context.Context, db querier, where string, arg any, lock string) (*database, error) {
	var d database
	var archived *time.Time
	err := db.QueryRow(ctx, `SELECT id, code, name, description, institution, group_name, classification, retention_days, require_reader, require_basis, sharing,
			draft, next_field, key_sealed, archived_at, created_at, modified_at, modified_by
		FROM databases WHERE `+where+` = $1 AND deleted_at IS NULL`+lock, arg).
		Scan(&d.ID, &d.Code, &d.Name, &d.Description, &d.Institution, &d.Group, &d.Classification, &d.RetentionDays, &d.RequireReader, &d.RequireBasis, &d.Sharing,
			&d.draft, &d.next, &d.sealed, &archived, &d.CreatedAt, &d.ModifiedAt, &d.ModifiedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, `SELECT version, schema, disabled, deleted_at, published_by, published_at FROM versions WHERE database_id = $1 ORDER BY position`, d.ID)
	if err != nil {
		return nil, err
	}
	if d.all, err = pgx.CollectRows(rows, pgx.RowToStructByPos[version]); err != nil {
		return nil, err
	}
	d.HasKey, d.archived = d.sealed != nil, archived != nil
	switch {
	case d.archived:
		d.State = "archived"
	case d.latest() != nil:
		d.State = "published"
	default:
		d.State = "draft"
	}
	d.fields = map[int]placed{}
	known := schemas(d.all)
	if len(known) == 0 {
		known = []*Schema{d.draft}
	}
	for _, s := range known {
		for id, p := range s.byID() {
			d.fields[id] = p
		}
	}
	d.stored = storage(schemas(d.all))
	return &d, nil
}

// byCode is the database that the path says, whatever case it is in.
func (g *registries) byCode(ctx context.Context, db querier, code, lock string) (*database, error) {
	return g.load(ctx, db, "lower(code)", strings.ToLower(code), lock)
}

// managed is the database of the path, if the caller manages it. To a system
// that does not, it is not there.
func (g *registries) managed(r request, db querier, lock string) (*database, error) {
	d, err := g.byCode(r.Context(), db, r.param("code"), lock)
	if err != nil {
		return nil, err
	}
	return d, g.manages(r, db, d)
}

func (g *registries) manages(r request, db querier, d *database) error {
	if d == nil {
		return missing("database")
	}
	a, err := g.allowed(r, db, d, serviceManage)
	if err == nil && a == nil {
		err = missing("database")
	}
	return err
}

// change runs a change of a database and writes it in the log.
func (g *registries) change(r request, action string, detail map[string]any, fn func(tx pgx.Tx, d *database) error) error {
	return pgx.BeginFunc(r.Context(), g.DB(), func(tx pgx.Tx) error {
		d, err := g.managed(r, tx, lockWrite)
		if err != nil {
			return err
		}
		return g.changeOf(r, tx, d, action, detail, fn)
	})
}

func (g *registries) changeOf(r request, tx pgx.Tx, d *database, action string, detail map[string]any, fn func(tx pgx.Tx, d *database) error) error {
	if err := fn(tx, d); err != nil {
		return err
	}
	if _, err := tx.Exec(r.Context(), `UPDATE databases SET modified_by = $2, modified_at = now() WHERE id = $1`, d.ID, r.name); err != nil {
		return err
	}
	return g.write(r.Context(), tx, r.entry(d.ID, action, detail))
}

var codeForm = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,39}$`)

func (a *about) check() error {
	a.Name = strings.TrimSpace(a.Name)
	if a.Classification == "" {
		a.Classification = "restricted"
	}
	switch {
	case a.Name == "" || len(a.Name) > 300 || len(a.Description) > 5000 || len(a.Institution) > 300 || len(a.Group) > 300:
		return invalid("a database has a name of at most 300 characters; the institution and the group are as long, and the description at most 5000")
	case !slices.Contains([]string{"open", "restricted", "confidential"}, a.Classification):
		return invalid("classification is open, restricted or confidential")
	case a.RetentionDays < 0 || a.RetentionDays > 100_000:
		return invalid("retentionDays is a number of days, 0 for ever")
	}
	return nil
}

// add makes a database with a draft of its schema. The system that asks for it
// may do everything with it.
func (g *registries) add(r request, tx pgx.Tx, code string, a about, s *Schema) (*database, error) {
	if !codeForm.MatchString(code) {
		return nil, invalid("a code is up to 40 Latin letters, digits, hyphens and underscores, and starts with a letter")
	}
	if r.person != "" { // it would be of all the people there are
		return nil, invalid("a database is made by a system: leave " + headerPerson + " out")
	}
	if strings.EqualFold(code, "mypersonaldatausage") {
		return nil, invalid("this code is an address of the block itself")
	}
	if err := a.check(); err != nil {
		return nil, err
	}
	next, err := s.number(nil, nil, 1)
	if err == nil {
		err = s.check()
	}
	if err != nil {
		return nil, invalid("schema: " + err.Error())
	}
	var id int64
	err = tx.QueryRow(r.Context(), `INSERT INTO databases (code, name, description, institution, group_name, classification, retention_days, require_reader, require_basis, sharing, draft, next_field, created_by, modified_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $13) RETURNING id`,
		code, a.Name, a.Description, a.Institution, a.Group, a.Classification, a.RetentionDays, a.RequireReader, a.RequireBasis, a.Sharing, s, next, r.name).Scan(&id)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.ConstraintName == "databases_code" {
		return nil, conflict("CODE_TAKEN", "there is a database with this code")
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(r.Context(), `INSERT INTO counters (database_id, value) VALUES ($1, $2)`, id, s.IncrementIndex); err != nil {
		return nil, err
	}
	if !r.admin {
		if _, err := tx.Exec(r.Context(), `INSERT INTO grants (database_id, subject, services) VALUES ($1, $2, $3)`, id, r.subject, []string{everyService, serviceManage}); err != nil {
			return nil, err
		}
	}
	if err := g.write(r.Context(), tx, r.entry(id, "database.create", map[string]any{"code": code})); err != nil {
		return nil, err
	}
	return g.load(r.Context(), tx, "id", id, lockNone)
}

func (g *registries) createDatabase(r request) (any, error) {
	var body struct {
		Code   string  `json:"code"`
		Schema *Schema `json:"schema"`
		// From is a database whose newest schema this one starts with.
		From string `json:"from"`
		about
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	if (body.Schema == nil) == (body.From == "") {
		return nil, invalid("a database has a schema, or from: the code of one to start with")
	}
	var d *database
	err := pgx.BeginFunc(r.Context(), g.DB(), func(tx pgx.Tx) error {
		s := body.Schema
		if body.From != "" {
			from, err := g.byCode(r.Context(), tx, body.From, lockNone)
			if err == nil {
				err = g.manages(r, tx, from)
			}
			if err != nil {
				return err
			}
			s = from.draft
			if v := from.latest(); v != nil {
				s = v.Schema
			}
		}
		var err error
		d, err = g.add(r, tx, body.Code, body.about, s)
		return err
	})
	if err != nil {
		return nil, err
	}
	return status{http.StatusCreated, g.described(d)}, nil
}

type description struct {
	*database
	Draft    *Schema   `json:"draft"`
	Versions []version `json:"versions"`
	Changes  []change  `json:"changes"`
}

func (g *registries) described(d *database) description {
	out := description{database: d, Draft: d.draft, Versions: []version{}, Changes: []change{}}
	for _, v := range slices.Backward(d.alive()) {
		v.Schema = nil
		out.Versions = append(out.Versions, v)
	}
	if v := d.latest(); v != nil {
		out.Changes = compare(v.Schema, d.draft)
	}
	return out
}

func (g *registries) describe(r request) (any, error) {
	d, err := g.managed(r, g.DB(), lockNone)
	if err != nil {
		return nil, err
	}
	return g.described(d), nil
}

func (g *registries) changes(r request) (any, error) {
	d, err := g.managed(r, g.DB(), lockNone)
	if err != nil {
		return nil, err
	}
	return map[string]any{"changes": g.described(d).Changes}, nil
}

// mine are the databases that a caller manages, or has some part in.
func (g *registries) mine(r request, managedOnly bool) ([]*database, error) {
	need := []string{}
	if managedOnly {
		need = []string{serviceManage}
	}
	rows, err := g.DB().Query(r.Context(), `SELECT d.id FROM databases d WHERE d.deleted_at IS NULL AND ($1 OR EXISTS (
			SELECT FROM grants g WHERE g.database_id = d.id AND g.subject = $2 AND g.services @> $3)) ORDER BY d.name, d.id`, r.admin, r.subject, need)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	all := []*database{}
	for _, id := range ids {
		d, err := g.load(r.Context(), g.DB(), "id", id, lockNone)
		if err != nil {
			return nil, err
		}
		if d != nil {
			all = append(all, d)
		}
	}
	return all, nil
}

func (g *registries) catalogue(r request) (any, error) {
	all, err := g.mine(r, true)
	return map[string]any{"databases": all}, err
}

func (g *registries) configure(r request) (any, error) {
	var body about
	if err := r.read(&body); err != nil {
		return nil, err
	}
	if err := body.check(); err != nil {
		return nil, err
	}
	if err := g.change(r, "database.configure", map[string]any{"classification": body.Classification, "retentionDays": body.RetentionDays, "sharing": body.Sharing},
		func(tx pgx.Tx, d *database) error {
			_, err := tx.Exec(r.Context(), `UPDATE databases SET name = $2, description = $3, institution = $4, group_name = $5, classification = $6, retention_days = $7,
				require_reader = $8, require_basis = $9, sharing = $10 WHERE id = $1`,
				d.ID, body.Name, body.Description, body.Institution, body.Group, body.Classification, body.RetentionDays, body.RequireReader, body.RequireBasis, body.Sharing)
			return err
		}); err != nil {
		return nil, err
	}
	return g.describe(r)
}

// readSchema is the draft, or a version, as JSON or YAML: also the way to take
// a schema to another place.
func (g *registries) readSchema(r request) (any, error) {
	d, err := g.managed(r, g.DB(), lockNone)
	if err != nil {
		return nil, err
	}
	s, name := d.draft, "draft"
	if v := r.URL.Query().Get("version"); v != "" {
		found := d.version(v)
		if found == nil {
			return nil, missing("version")
		}
		s, name = found.Schema, found.Version
	}
	if r.URL.Query().Get("format") != "yaml" {
		return s, nil
	}
	out, err := toYAML(s)
	return raw{kind: "application/yaml; charset=utf-8", name: d.Code + "-" + name + ".yaml", body: out}, err
}

func toYAML(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var plain any
	if err := yaml.Unmarshal(b, &plain); err != nil { // JSON is YAML
		return nil, err
	}
	return yaml.Marshal(plain)
}

func (g *registries) writeSchema(r request) (any, error) {
	var s Schema
	if kind := r.Header.Get("Content-Type"); strings.Contains(kind, "yaml") {
		var buffer bytes.Buffer
		if _, err := buffer.ReadFrom(r.Body); err != nil {
			return nil, invalid("the body cannot be read")
		}
		var plain any
		if err := yaml.Unmarshal(buffer.Bytes(), &plain); err != nil {
			return nil, invalid("the body is not YAML")
		}
		b, err := json.Marshal(plain)
		if err != nil {
			return nil, invalid("a schema's keys are strings")
		}
		if err := decode(bytes.NewReader(b), &s); err != nil {
			return nil, err
		}
	} else if err := r.read(&s); err != nil {
		return nil, err
	}
	if err := g.change(r, "schema.draft", nil, func(tx pgx.Tx, d *database) error { return g.saveDraft(r.Context(), tx, d, &s) }); err != nil {
		return nil, err
	}
	return g.describe(r)
}

func (g *registries) saveDraft(ctx context.Context, tx pgx.Tx, d *database, s *Schema) error {
	next, err := s.number(schemas(d.all), d.draft, d.next)
	if err == nil {
		err = s.check()
	}
	if err != nil {
		return invalid("schema: " + err.Error())
	}
	_, err = tx.Exec(ctx, `UPDATE databases SET draft = $2, next_field = $3 WHERE id = $1`, d.ID, s, next)
	d.draft = s
	return err
}

var versionForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,29}$`)

// following is the version after the newest: another first number when
// something that worked does not any more.
func (d *database) following(breaking bool) string {
	major, minor := 1, 0
	for _, v := range d.all {
		a, b, _ := strings.Cut(v.Version, ".")
		x, errA := strconv.Atoi(a)
		y, errB := strconv.Atoi(b)
		if errA == nil && (errB == nil || b == "") && (x > major || x == major && y >= minor) {
			major, minor = x, y
		}
	}
	switch {
	case len(d.all) == 0:
	case breaking:
		major, minor = major+1, 0
	default:
		minor++
	}
	return fmt.Sprintf("%d.%d", major, minor)
}

// publish makes the draft a version: from then on it has services, and never
// changes.
func (g *registries) publish(r request) (any, error) {
	var body struct {
		Version string `json:"version"`
		// Accept says that whoever publishes has seen what it breaks.
		Accept bool `json:"acceptBreaking"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	detail := map[string]any{}
	if err := g.change(r, "database.publish", detail, func(tx pgx.Tx, d *database) error {
		ctx := r.Context()
		if d.archived {
			return conflict("ARCHIVED", "the database is archived")
		}
		changes := g.described(d).Changes
		breaking := slices.ContainsFunc(changes, func(c change) bool { return c.Breaking })
		switch {
		case d.latest() != nil && len(changes) == 0 && same(asDoc(d.latest().Schema), asDoc(d.draft)):
			return conflict("NO_CHANGE", "the draft is the version that is published")
		case breaking && !body.Accept:
			return problem{status: http.StatusConflict, code: "BREAKING", message: "systems that use the version before can trip over this; publish with acceptBreaking if it is so meant", details: changes}
		}
		name := body.Version
		if name == "" {
			name = d.following(breaking)
		}
		switch {
		case !versionForm.MatchString(name) || name == "latest":
			return invalid("a version is like 1.0")
		case slices.ContainsFunc(d.all, func(v version) bool { return v.Version == name }):
			return conflict("VERSION_TAKEN", "there is, or was, a version "+name)
		}
		if err := g.linksExist(r, tx, d); err != nil {
			return err
		}
		if !g.scripts && d.draft.scripted() {
			return errNoScripts
		}
		if d.sealed == nil && slices.ContainsFunc(slices.Collect(valuesOf(d.draft.byID())), func(p placed) bool { return p.Secret }) {
			return conflict("NO_KEY", "the schema has secret fields: give the database an encryption key first")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO versions (database_id, position, version, schema, published_by) VALUES ($1, $2, $3, $4, $5)`,
			d.ID, len(d.all)+1, name, d.draft, r.name); err != nil {
			return err
		}
		before := d.stored
		after, err := g.load(ctx, tx, "id", d.ID, lockNone)
		if err != nil {
			return err
		}
		if err := g.restore(ctx, tx, after, before, after.sealed); err != nil {
			return err
		}
		detail["version"] = name
		return g.tell(ctx, tx, d.ID, eventPublished, map[string]any{"database": d.Code, "version": name})
	}); err != nil {
		return nil, err
	}
	return g.describe(r)
}

func asDoc(s *Schema) any {
	b, _ := json.Marshal(s)
	var v any
	_ = json.Unmarshal(b, &v)
	return v
}

func valuesOf(m map[int]placed) func(func(placed) bool) {
	return func(yield func(placed) bool) {
		for _, p := range m {
			if !yield(p) {
				return
			}
		}
	}
}

// linksExist checks that what a draft links to is there, and can be looked up.
func (g *registries) linksExist(r request, tx pgx.Tx, d *database) error {
	for p := range valuesOf(d.draft.byID()) {
		if p.Link == nil || p.Link.OnDelete == orphan {
			continue
		}
		s := d.draft
		if !strings.EqualFold(p.Link.Database, d.Code) {
			to, err := g.byCode(r.Context(), tx, p.Link.Database, lockNone)
			if err != nil {
				return err
			}
			may := false
			if to != nil && to.latest() != nil {
				if may, err = g.mayLink(r, tx, to, p.Link.Field); err != nil {
					return err
				}
			}
			if !may {
				return conflict("NO_LINK", p.name()+" links to "+p.Link.Database+", which is not published, or not yours to ask for "+p.Link.Field+" in all of its records")
			}
			s = to.latest().Schema
		}
		one := p.Field
		if p.Type == "array" {
			one = p.Items
		}
		if _, f := s.find(p.Link.Field); f == nil || !f.PrimaryKey && !f.Unique || !sameKind(f, one) {
			return conflict("NO_LINK", p.name()+" links to "+p.Link.Field+" of "+p.Link.Database+", which is not a unique field of the same type")
		}
	}
	return nil
}

// mayLink reports whether a caller may link to a field of another database. A
// link tells of every record there whether it has a value, so it is for who
// may ask that: with data-exists, of the field in full, without a filter, and
// not only for a person who is there or with a consent.
func (g *registries) mayLink(r request, tx pgx.Tx, to *database, field string) (bool, error) {
	if a, err := g.allowed(r, tx, to, serviceManage); err != nil || a != nil {
		return a != nil, err
	}
	const name = "data-exists"
	a, err := g.allowed(r, tx, to, name)
	if err != nil || a == nil {
		return false, err
	}
	// The link stays when nobody is there any more, or a consent was taken back.
	if a.Own || a.within != nil || len(a.consents()) > 0 {
		return false, nil
	}
	all, err := g.services(r, tx, to.ID)
	if err != nil {
		return false, err
	}
	s := all[name]
	_, f := (&Schema{Properties: a.view(s.of(to.marked(to.latest().Schema.root()), false)).Properties}).find(field)
	return !s.Deleted && s.Visible && s.Filter == nil && len(a.filters()) == 0 && f != nil && !f.masked && !f.Secret, nil
}

func (g *registries) archiveDatabase(r request) (any, error) {
	var body struct {
		Archived bool `json:"archived"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	if err := g.change(r, "database.archive", map[string]any{"archived": body.Archived}, func(tx pgx.Tx, d *database) error {
		_, err := tx.Exec(r.Context(), `UPDATE databases SET archived_at = CASE WHEN $2 THEN now() END WHERE id = $1`, d.ID, body.Archived)
		return err
	}); err != nil {
		return nil, err
	}
	return g.describe(r)
}

func (g *registries) switchVersion(r request) (any, error) {
	var body struct {
		Disabled bool `json:"disabled"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	name := r.param("version")
	if err := g.change(r, "version.switch", map[string]any{"version": name, "disabled": body.Disabled}, func(tx pgx.Tx, d *database) error {
		if d.version(name) == nil {
			return missing("version")
		}
		_, err := tx.Exec(r.Context(), `UPDATE versions SET disabled = $3 WHERE database_id = $1 AND version = $2`, d.ID, d.version(name).Version, body.Disabled)
		return err
	}); err != nil {
		return nil, err
	}
	return g.describe(r)
}

// deleteVersion takes a version and its services away. Records stay, and are
// read by the other versions.
func (g *registries) deleteVersion(r request) (any, error) {
	name := r.param("version")
	err := g.change(r, "version.delete", map[string]any{"version": name}, func(tx pgx.Tx, d *database) error {
		v := d.version(name)
		if v == nil {
			return missing("version")
		}
		if len(d.alive()) == 1 {
			var records bool
			if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT FROM records WHERE database_id = $1)`, d.ID).Scan(&records); err != nil {
				return err
			}
			if records {
				return conflict("LAST_VERSION", "it is the only version, and there are records that nobody could read any more")
			}
		}
		_, err := tx.Exec(r.Context(), `UPDATE versions SET deleted_at = now() WHERE database_id = $1 AND version = $2`, d.ID, v.Version)
		return err
	})
	return status{code: http.StatusNoContent}, err
}

const minKey = 32

// setKey gives the database a key for its secrets, or another one: then all of
// them are encrypted anew.
func (g *registries) setKey(r request) (any, error) {
	var body struct {
		Key string `json:"key"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	key := body.Key
	if key == "" {
		random := make([]byte, 32)
		_, _ = rand.Read(random) // never fails
		key = base64.RawURLEncoding.EncodeToString(random)
	}
	if len(key) < minKey || len(key) > 200 || strings.TrimSpace(key) != key {
		return nil, invalid(fmt.Sprintf("a key has %d to 200 characters; leave it out to be given one", minKey))
	}
	if err := g.change(r, "database.key", nil, func(tx pgx.Tx, d *database) error {
		sealed := g.Seal([]byte(key), keyAbout(d.ID))
		if _, err := tx.Exec(r.Context(), `UPDATE databases SET key_sealed = $2 WHERE id = $1`, d.ID, sealed); err != nil {
			return err
		}
		if d.sealed == nil {
			return nil // there can be no secrets yet
		}
		return g.restore(r.Context(), tx, d, nil, sealed)
	}); err != nil {
		return nil, err
	}
	if body.Key != "" {
		return status{code: http.StatusNoContent}, nil
	}
	return map[string]any{"key": key}, nil
}

func keyAbout(id int64) string { return "database-key:" + strconv.FormatInt(id, 10) }

// The GovStack Database API.

type tag struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	FullText *bool  `json:"isFulltext,omitempty"`
}

type genericService struct {
	ID      int    `json:"serviceId"`
	Name    string `json:"name"`
	Visible bool   `json:"isVisible"`
	Used    int64  `json:"usedCount"`
}

type databaseInfo struct {
	ID            int64            `json:"id"`
	Code          string           `json:"code"`
	Version       string           `json:"version"`
	Versions      []string         `json:"versions"`
	Name          string           `json:"name"`
	Description   string           `json:"description"`
	Institution   string           `json:"institution"`
	Schema        *Schema          `json:"schema"`
	SchemaTags    []tag            `json:"schemaTags"`
	SchemaFlags   []tag            `json:"schemaFlags"`
	FieldsUniques [][]string       `json:"fieldsUniques"`
	IsDraft       bool             `json:"isDraft"`
	IsDisabled    bool             `json:"isDisabled"`
	IsArchived    bool             `json:"isArchived"`
	ModifiedAt    time.Time        `json:"modifiedAt"`
	ByUserName    string           `json:"byUserName"`
	Services      []genericService `json:"genericServices"`
	Increment     int64            `json:"dataIndexIncrement"`
	HasLogo       bool             `json:"hasLogo"`
}

func (g *registries) info(r request, d *database) (*databaseInfo, error) {
	i := databaseInfo{ID: d.ID, Code: d.Code, Versions: []string{}, Name: d.Name, Description: d.Description, Institution: d.Institution, Schema: d.draft,
		SchemaTags: []tag{}, SchemaFlags: []tag{}, FieldsUniques: [][]string{}, IsDraft: true, IsArchived: d.archived, ModifiedAt: d.ModifiedAt, ByUserName: d.ModifiedBy}
	if v := d.latest(); v != nil {
		i.Version, i.Schema, i.IsDraft, i.IsDisabled = v.Version, v.Schema, false, v.Disabled
	}
	for _, v := range d.alive() {
		i.Versions = append(i.Versions, v.Version)
	}
	for _, p := range i.Schema.byID() {
		path := "/" + p.name()
		if p.inWords() {
			yes := true
			i.SchemaTags = append(i.SchemaTags, tag{"", path, &yes})
		}
		for name, is := range map[string]bool{"mandatory": p.required, "personalData": p.PersonalData, "personalDataId": p.PersonalDataID, "secret": p.Secret, "readOnly": p.ReadOnly} {
			if is {
				i.SchemaFlags = append(i.SchemaFlags, tag{name, path, nil})
			}
		}
		if p.Unique || p.PrimaryKey {
			i.FieldsUniques = append(i.FieldsUniques, []string{path})
		}
	}
	i.FieldsUniques = append(i.FieldsUniques, i.Schema.Uniques...)
	byPath := func(a, b tag) int { return strings.Compare(a.Path+a.Name, b.Path+b.Name) }
	slices.SortFunc(i.SchemaTags, byPath)
	slices.SortFunc(i.SchemaFlags, byPath)
	slices.SortFunc(i.FieldsUniques, slices.Compare)
	all, err := g.services(r, g.DB(), d.ID)
	if err != nil {
		return nil, err
	}
	used, err := g.used(r, d.ID)
	if err != nil {
		return nil, err
	}
	i.Services = []genericService{}
	for n, k := range kinds {
		if s := all["data-"+k]; !s.Deleted {
			i.Services = append(i.Services, genericService{n + 1, s.Name, s.Visible, used[s.Name]})
		}
	}
	err = g.DB().QueryRow(r.Context(), `SELECT value FROM counters WHERE database_id = $1`, d.ID).Scan(&i.Increment)
	return &i, err
}

// listDatabases answers one object, as GovStack's schema has it: all the
// databases that the caller has something to do with, as one group.
func (g *registries) listDatabases(r request) (any, error) {
	all, err := g.mine(r, false)
	if err != nil {
		return nil, err
	}
	out := []*databaseInfo{}
	for _, d := range all {
		i, err := g.info(r, d)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return map[string]any{"id": 1, "name": "Registries", "code": "REGISTRIES", "databases": out}, nil
}

func (g *registries) byID(r request, db querier, lock string) (*database, error) {
	id, err := number(r.param("id"))
	if err != nil {
		return nil, err
	}
	return g.load(r.Context(), db, "id", id, lock)
}

func (g *registries) readDatabase(r request) (any, error) {
	d, err := g.byID(r, g.DB(), lockNone)
	if err == nil {
		err = g.manages(r, g.DB(), d)
	}
	if err != nil {
		return nil, err
	}
	return g.info(r, d)
}

// deleteDatabase deletes a database that has no records. One that has is
// archived instead, or emptied first.
func (g *registries) deleteDatabase(r request) (any, error) {
	err := pgx.BeginFunc(r.Context(), g.DB(), func(tx pgx.Tx) error {
		d, err := g.byID(r, tx, lockWrite)
		if err != nil {
			return err
		}
		if d == nil {
			// Who has deleted it and asks again, because the answer was lost, is
			// told the same.
			id, _ := number(r.param("id"))
			var mine bool
			if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT FROM databases d WHERE d.id = $1 AND d.deleted_at IS NOT NULL AND ($2 OR EXISTS (
				SELECT FROM grants g WHERE g.database_id = d.id AND g.subject = $3 AND $4 = ANY (g.services))))`, id, r.admin, r.subject, serviceManage).Scan(&mine); err != nil || mine {
				return err
			}
		}
		if err := g.manages(r, tx, d); err != nil {
			return err
		}
		return g.changeOf(r, tx, d, "database.delete", map[string]any{"code": d.Code}, func(tx pgx.Tx, d *database) error {
			var records bool
			if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT FROM records WHERE database_id = $1)`, d.ID).Scan(&records); err != nil {
				return err
			}
			if records {
				return conflict("NOT_EMPTY", "the database has records: archive it, or delete them first")
			}
			_, err := tx.Exec(r.Context(), `UPDATE databases SET deleted_at = now() WHERE id = $1`, d.ID)
			return err
		})
	})
	if err != nil {
		return nil, err
	}
	return "Success", nil
}

// modifyDatabase makes a database, or changes the draft of the one that has the
// code. It is published on its own.
func (g *registries) modifyDatabase(r request) (any, error) {
	var body struct {
		GroupName    string  `json:"groupName"`
		CatalogName  string  `json:"catalogName"`
		Code         string  `json:"code"`
		Schema       *Schema `json:"schema"`
		GroupName2   string  `json:"group_name"` // so in GovStack's tests
		CatalogName2 string  `json:"catalog_name"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	if body.Schema == nil {
		return nil, invalid("the body has a schema")
	}
	var s *Schema
	err := pgx.BeginFunc(r.Context(), g.DB(), func(tx pgx.Tx) error {
		d, err := g.byCode(r.Context(), tx, body.Code, lockWrite)
		if err != nil {
			return err
		}
		name, group := body.CatalogName+body.CatalogName2, body.GroupName+body.GroupName2
		if d == nil {
			if name == "" {
				name = body.Code
			}
			if d, err = g.add(r, tx, body.Code, about{Name: name, Group: group}, body.Schema); err == nil {
				s = d.draft
			}
			return err
		}
		if a, err := g.allowed(r, tx, d, serviceManage); err != nil {
			return err
		} else if a == nil {
			return conflict("CODE_TAKEN", "there is a database with this code")
		}
		s = body.Schema
		return g.changeOf(r, tx, d, "schema.draft", nil, func(tx pgx.Tx, d *database) error {
			if err := g.saveDraft(r.Context(), tx, d, body.Schema); err != nil {
				return err
			}
			_, err := tx.Exec(r.Context(), `UPDATE databases SET name = coalesce(nullif($2, ''), name), group_name = coalesce(nullif($3, ''), group_name) WHERE id = $1`, d.ID, name, group)
			return err
		})
	})
	return s, err
}
