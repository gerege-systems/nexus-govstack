package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type querierExec interface {
	querier
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func encode(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // only what was JSON before is encoded
	}
	return b
}

func sortedKeys(m map[string]*Field) []string { return slices.Sorted(maps.Keys(m)) }

// stored is a record as the database has it.
type stored struct {
	ID       string
	Seq      int64
	Data     doc
	Rev      int
	Created  time.Time
	Updated  time.Time
	Archived *time.Time
}

const recordColumns = `r.id::text, r.seq, r.data, r.rev, r.created_at, r.updated_at, r.archived_at`

func scanStored(row pgx.CollectableRow) (stored, error) {
	var s stored
	var data []byte
	if err := row.Scan(&s.ID, &s.Seq, &data, &s.Rev, &s.Created, &s.Updated, &s.Archived); err != nil {
		return s, err
	}
	return s, decode(bytes.NewReader(data), &s.Data)
}

// page is the next records of a database, whoever may see them.
func (g *registries) page(ctx context.Context, db querier, id, after int64) ([]stored, int64, error) {
	rows, err := db.Query(ctx, `SELECT `+recordColumns+` FROM records r WHERE r.database_id = $1 AND r.seq > $2 ORDER BY r.seq LIMIT 500`, id, after)
	if err != nil {
		return nil, 0, err
	}
	all, err := pgx.CollectRows(rows, scanStored)
	if err != nil || len(all) == 0 {
		return nil, after, err
	}
	return all, all[len(all)-1].Seq, nil
}

// inWords reports whether a search without a field looks into this one.
func (f *Field) inWords() bool {
	return f.Type == "string" && f.Format != formatFile && !f.Secret || f.Type == "array" && f.Items.Type == "string" && !f.Secret
}

func words(group *Field, record doc) string {
	var b strings.Builder
	var visit func(group *Field, record doc)
	visit = func(group *Field, record doc) {
		for _, key := range sortedKeys(group.Properties) {
			f := group.Properties[key]
			switch v := record[key].(type) {
			case string:
				if f.inWords() {
					b.WriteString(v + "\n")
				}
			case doc:
				if f.isGroup() {
					visit(f, v)
				}
			case []any:
				for _, one := range v {
					if m, ok := one.(doc); ok && !f.Secret && f.Items.isGroup() {
						visit(f.Items, m)
					} else if s, ok := one.(string); ok && f.inWords() {
						b.WriteString(s + "\n")
					}
				}
			}
		}
	}
	visit(group, record)
	return strings.ToValidUTF8(b.String()[:min(b.Len(), 200_000)], "")
}

func (g *registries) ownerPrint(id string) []byte {
	return g.Fingerprint([]byte("owner:" + strings.ToUpper(strings.TrimSpace(id))))
}

// owners are the prints of the people that a record is about.
func (g *registries) owners(d *database, plain doc) [][]byte {
	out := [][]byte{}
	for _, p := range d.fields {
		if p.PersonalDataID {
			if v := text(value(plain, p.ids)); v != "" {
				out = append(out, g.ownerPrint(v))
			}
		}
	}
	slices.SortFunc(out, bytes.Compare)
	return out
}

// canonical is a value as it is compared for being the same: 1 and 1.0 are.
func canonical(v any) string {
	if n, ok := float(v); ok {
		return strconv.FormatFloat(n, 'g', -1, 64)
	}
	return text(v)
}

func (g *registries) uniquePrint(values ...any) []byte {
	plain := make([]string, len(values))
	for i, v := range values {
		plain[i] = canonical(v)
	}
	return g.Fingerprint(append([]byte("unique:"), encode(plain)...))
}

// unique claims the values that no other record may have.
func (g *registries) unique(ctx context.Context, tx querierExec, d *database, id string, plain doc) error {
	type claim struct {
		what, name string
		print      []byte
	}
	var claims []claim
	for id, p := range d.fields {
		if v := value(plain, p.ids); (p.Unique || p.PrimaryKey) && !isEmpty(v) {
			claims = append(claims, claim{strconv.Itoa(id), p.name(), g.uniquePrint(v)})
		}
	}
	if v := d.latest(); v != nil {
		for _, set := range v.Schema.Uniques {
			ids, values, whole := []string{}, []any{}, true
			for _, name := range set {
				a, f := v.Schema.find(name)
				one := value(plain, a.ids)
				whole = whole && !isEmpty(one)
				ids, values = append(ids, strconv.Itoa(f.ID)), append(values, one)
			}
			if whole {
				claims = append(claims, claim{strings.Join(ids, "+"), strings.Join(set, " + "), g.uniquePrint(values...)})
			}
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM uniques WHERE record_id = $1`, id); err != nil {
		return err
	}
	// In one order, so that two writers wait for each other and not in a ring.
	slices.SortFunc(claims, func(a, b claim) int { return cmp.Or(strings.Compare(a.what, b.what), bytes.Compare(a.print, b.print)) })
	for _, c := range claims {
		tag, err := tx.Exec(ctx, `INSERT INTO uniques (database_id, what, print, record_id) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`, d.ID, c.what, c.print, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return conflict("NOT_UNIQUE", "another record has the same "+c.name)
		}
	}
	return nil
}

// use is a request to a service of a database: which version, and what of it
// the caller has.
type use struct {
	request
	tx      pgx.Tx
	d       *database
	v       *version
	service service
	view    *Field
	root    *Field
	filters []*Filter
	own     []byte
	by      map[string]any // by which right, for the log
	staff   bool           // a system uses it for whoever it says is there
	open    bool           // show secrets
	vault   *vault
	scripts *scripting
	input   input
}

// input is what a request says, in GovStack's form.
type input struct {
	Query *content `json:"query"`
	Write *content `json:"write"`
	// ID is for copies of services that have it in their path.
	ID string `json:"id"`
	// Records are the ones to delete, by their numbers.
	Records []string `json:"records"`
}

type content struct {
	Content map[string]any `json:"content"`
}

const maxEntries = 1000

// service is the handler of one of the services that every database has.
func (g *registries) service(kind string) handler {
	return func(r request) (any, error) { return g.serve(r, "data-"+kind) }
}

func (g *registries) custom(r request) (any, error) {
	name := r.param("service")
	if strings.HasPrefix(name, "data-") {
		return nil, missing("service")
	}
	return g.serve(r, name)
}

func (g *registries) serve(r request, name string) (any, error) {
	out, id, err := g.serveOnce(r, name)
	var needed needsConsent
	if errors.As(err, &needed) {
		if err = g.askConsent(&r, needed.agreement); err == nil {
			out, id, err = g.serveOnce(r, name)
		}
		if errors.As(err, &needed) { // of another agreement: one request has one consent
			err = errNoConsent
		}
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "57014" {
		err = problem{status: http.StatusUnprocessableEntity, code: "TOO_SLOW", message: "the search takes too long: ask for less"}
	}
	if id != 0 {
		if _, err := g.DB().Exec(context.WithoutCancel(r.Context()), `INSERT INTO usage (database_id, service, day, calls, refused) VALUES ($1, $2, current_date, 1, $3)
			ON CONFLICT (database_id, service, day) DO UPDATE SET calls = usage.calls + 1, refused = usage.refused + $3`, id, name, map[bool]int{true: 1}[err != nil]); err != nil {
			return nil, err
		}
	}
	return out, err
}

// serveOnce uses a service in one transaction, and also says which database it
// was of.
func (g *registries) serveOnce(r request, name string) (any, int64, error) {
	var out any
	var id int64
	err := pgx.BeginFunc(r.Context(), g.DB(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `SET LOCAL statement_timeout = '20s'`); err != nil {
			return err
		}
		u, err := g.using(r, tx, name)
		if u != nil {
			id = u.d.ID
		}
		if err != nil {
			return err
		}
		out, err = g.run(u)
		return err
	})
	return out, id, err
}

// using finds out what a caller has of a database. The database is returned
// with an error too, so that what is refused is counted.
func (g *registries) using(r request, tx pgx.Tx, name string) (*use, error) {
	// Whoever writes holds the schema still. What a service that somebody made
	// does is not known yet, so it does too.
	lock := lockShare
	if kind, ok := strings.CutPrefix(name, "data-"); ok && !writes(kind) {
		lock = lockNone
	}
	d, err := g.byCode(r.Context(), tx, r.param("registryName"), lock)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, missing("database")
	}
	wanted := r.param("versionNumber")
	if wanted == "" || r.admin && wanted == "draft" {
		wanted = "latest"
	}
	return g.usingOf(r, tx, d, name, wanted)
}

// usingOf is using for a database that is at hand.
func (g *registries) usingOf(r request, tx pgx.Tx, d *database, name, wanted string) (*use, error) {
	a, err := g.allowed(r, tx, d, name)
	if err != nil {
		return nil, err
	}
	if a == nil {
		subjects := append(r.known.subjects(), r.subject)
		if id, is := strings.CutPrefix(r.subject, prefixClient); is {
			subjects = append(subjects, prefixStaff+id)
		}
		var known bool
		if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT FROM grants WHERE database_id = $1 AND subject = ANY ($2))`, d.ID, subjects).Scan(&known); err != nil {
			return nil, err
		}
		switch {
		case r.subject == subjectAnyone:
			return nil, problem{status: http.StatusUnauthorized, code: "UNAUTHORIZED", message: "a valid key is needed"}
		case !known:
			return nil, missing("database")
		}
		return &use{d: d}, forbidden("the use of " + name + " is not granted")
	}
	u := &use{request: r, tx: tx, d: d, by: map[string]any{}, scripts: g.scripting(), staff: a.within != nil}
	if a.Subject != r.subject {
		u.by["grant"] = a.Subject
	}
	all, err := g.services(r, tx, d.ID)
	if err != nil {
		return u, err
	}
	s, ok := all[name]
	if !ok || s.Deleted || !s.Visible && !r.admin {
		return u, missing("service")
	}
	if a.Subject == subjectAnyone && writes(s.Kind) { // it was another one when it was granted
		return u, forbidden("anyone can only read")
	}
	u.service = s
	if u.v = d.version(wanted); u.v == nil {
		return u, missing("version")
	}
	if r.about != "" {
		// Whoever it is that asks, only what is about this person.
		u.own = g.ownerPrint(r.about)
	}
	if a.Own {
		if self := g.ownerPrint(r.person); u.own == nil {
			u.own = self
		} else if !bytes.Equal(u.own, self) {
			if err := g.actsFor(u, name); err != nil {
				return u, err
			}
		}
	}
	switch {
	case u.v.Disabled && !r.admin:
		return u, forbidden("this version is switched off")
	case d.archived && writes(s.Kind):
		return u, conflict("ARCHIVED", "the database is archived, and is only read")
	case d.RequireReader && r.reader == "":
		return u, invalid(headerReader + " says which person asks: this database requires it")
	case d.RequireBasis && u.basis == "":
		return u, invalid(headerBasis + " says by what right: this database requires it")
	}
	if !slices.Contains([]string{"schema", "validate", "upload"}, s.Kind) { // these show and change no record
		for _, agreement := range a.consents() {
			if r.consented != (consented{agreement, r.consent, r.about}) {
				return u, needsConsent{agreement}
			}
		}
	}
	u.root = d.marked(u.v.Schema.root())
	u.view = a.view(s.of(u.root, false))
	u.filters = a.filters()
	if s.Filter != nil {
		u.filters = append(u.filters, s.Filter)
	}
	if u.vault, err = g.vault(d.ID, d.sealed); err != nil {
		return u, err
	}
	if r.admin {
		u.open = r.URL.Query().Get("secrets") == "true"
	} else if r.key != "" {
		if u.open = u.vault.is(r.key); !u.open {
			return u, forbidden("this is not the database's encryption key")
		}
	}
	return u, nil
}

func (g *registries) run(u *use) (any, error) {
	if u.service.Kind == "upload" {
		return g.upload(u)
	}
	if u.service.Kind == "create-entries" {
		return g.createEntries(u)
	}
	if u.Method != http.MethodGet && u.Method != http.MethodDelete && u.ContentLength != 0 {
		if err := u.readInput(); err != nil {
			return nil, err
		}
	}
	if u.input.ID == "" {
		u.input.ID = u.param("id")
	}
	switch u.service.Kind {
	case "list":
		return g.list(u)
	case "read", "exists":
		return g.readOne(u)
	case "read-value":
		return g.readValue(u)
	case "create":
		return g.create(u)
	case "update":
		return g.update(u)
	case "update-entries":
		return g.updateEntries(u)
	case "update-or-create":
		return g.updateOrCreate(u)
	case "validate":
		return g.validateOnly(u)
	case "delete":
		return g.deleteOne(u)
	case "delete-entries":
		return g.deleteEntries(u)
	case "archive":
		return g.archiveOne(u)
	case "related":
		return g.related(u)
	case "schema":
		return u.view.schema(), nil
	case "export":
		return g.export(u)
	case "download":
		return g.download(u)
	}
	return nil, fmt.Errorf("no such kind of service: %s", u.service.Kind)
}

// readInput reads the body. GovStack's document has what exists asks for in
// query.content, and its tests send it bare: both do.
func (u *use) readInput() error {
	if u.service.Kind != "exists" {
		return u.read(&u.input)
	}
	var body map[string]any
	if err := u.read(&body); err != nil {
		return err
	}
	if _, wrapped := body["query"]; !wrapped {
		u.input.Query = &content{body}
		return nil
	}
	return decode(bytes.NewReader(encode(body)), &u.input)
}

// where is the condition for the records that a caller has.
func (u *use) where(a *args) []string {
	out := []string{`r.database_id = ` + a.add(u.d.ID)}
	for _, f := range u.filters {
		out = append(out, f.sql(u.d.fields, a))
	}
	if u.own != nil {
		out = append(out, `r.owners @> `+a.add([][]byte{u.own})+`::bytea[]`)
	}
	return out
}

// stays reports whether a record is one that a caller has, after a change.
func (g *registries) stays(u *use, plain doc) error {
	for _, f := range u.filters {
		if !f.holds(u.d.fields, plain) {
			return forbidden("the record would not be one of those that you may use")
		}
	}
	if u.own != nil && !slices.ContainsFunc(g.owners(u.d, plain), func(o []byte) bool { return bytes.Equal(o, u.own) }) {
		return forbidden("the record would not be about you")
	}
	return nil
}

// match is the condition for the records that have what the caller asks for.
// Only what a caller sees in full is matched: a search would tell the rest.
func (u *use) match(q *content, a *args) (string, error) {
	if q == nil || len(q.Content) == 0 {
		return "", invalid("query.content says which record: at least one field")
	}
	var out []string
	if v, ok := q.Content[keyRecord]; ok {
		id, err := uuid.Parse(text(v))
		if err != nil {
			return "", wrong(keyRecord, "is a record's number, a UUID")
		}
		out = append(out, `r.id = `+a.add(id.String()))
	}
	want, err := parse(u.view, q.Content, "")
	if err != nil {
		return "", err
	}
	if err := searchable(u.view, want, ""); err != nil {
		return "", err
	}
	if len(want) > 0 {
		out = append(out, `r.data @> `+a.add(string(encode(want)))+`::jsonb`)
	}
	return strings.Join(out, " AND "), nil
}

func searchable(view *Field, want doc, where string) error {
	for name, f := range view.Properties {
		v, there := want[strconv.Itoa(f.ID)]
		if !there {
			continue
		}
		here := strings.TrimPrefix(where+"/"+name, "/")
		switch {
		case f.Secret:
			return wrong(here, "is a secret, and cannot be searched for")
		case isEmpty(v) || f.Format == formatFile:
			return wrong(here, "says nothing to look for")
		}
		if m, ok := v.(doc); ok && f.isGroup() {
			if err := searchable(f, m, here); err != nil {
				return err
			}
		}
		if l, ok := v.([]any); ok && f.Items.isGroup() {
			for _, one := range l {
				m, _ := one.(doc)
				if err := searchable(f.Items, m, here); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (g *registries) find(u *use, a args, conditions []string, order string, limit int, lock string) ([]stored, error) {
	rows, err := u.tx.Query(u.Context(), `SELECT `+recordColumns+` FROM records r WHERE `+strings.Join(conditions, " AND ")+` ORDER BY `+order+`r.seq LIMIT `+strconv.Itoa(limit)+lock, a...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanStored)
}

const live = `r.archived_at IS NULL`

// matching finds the records of a query.
func (g *registries) matching(u *use, q *content, limit int, lock string) ([]stored, error) {
	var a args
	conditions := append(u.where(&a), live)
	match, err := u.match(q, &a)
	if err != nil {
		return nil, err
	}
	return g.find(u, a, append(conditions, match), "", limit, lock)
}

// byKey finds the record that a path names: by its own number, or by its
// primary key.
func (g *registries) byKey(u *use, lock string) (*stored, error) {
	id := u.input.ID
	var a args
	conditions := u.where(&a)
	var either []string
	if parsed, err := uuid.Parse(id); err == nil {
		either = append(either, `r.id = `+a.add(parsed.String()))
	}
	for name, f := range u.view.Properties {
		if !f.PrimaryKey || f.masked {
			continue
		}
		var v any = id
		if f.Type != "string" {
			v = json.Number(id)
		}
		if v, err := f.parse(v, name); err == nil && !isEmpty(v) {
			either = append(either, `r.data @> `+a.add(string(encode(doc{strconv.Itoa(f.ID): v})))+`::jsonb`)
		}
	}
	if len(either) == 0 {
		return nil, errNoRecord
	}
	found, err := g.find(u, a, append(conditions, "("+strings.Join(either, " OR ")+")"), "", 1, lock)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, errNoRecord
	}
	return &found[0], nil
}

// errNoRecord is answered in GovStack's words.
var errNoRecord = problem{status: http.StatusNotFound, code: "NOT_FOUND", message: "no record found"}

func (u *use) show(s stored) (map[string]any, error) {
	var open opener
	if u.open {
		open = u.vault.opener(s.ID)
	}
	out, err := render(u.view, s.Data, open)
	if err != nil {
		return nil, err
	}
	u.withFiles(u.view, out)
	out[keyRecord] = s.ID
	return out, nil
}

// withFiles gives each file the address where it is.
func (u *use) withFiles(view *Field, shown map[string]any) {
	for name, f := range view.Properties {
		switch v := shown[name].(type) {
		case map[string]any:
			if f.Format == formatFile && !f.masked {
				file := maps.Clone(v)
				file["url"] = fmt.Sprintf("/data/%s/%s/files/%s", u.d.Code, u.v.Version, text(v[keyFile]))
				shown[name] = file
			} else if f.isGroup() {
				u.withFiles(f, v)
			}
		case []any:
			if f.Items != nil && f.Items.isGroup() {
				for _, one := range v {
					if m, ok := one.(map[string]any); ok {
						u.withFiles(f.Items, m)
					}
				}
			}
		}
	}
}

// told are the fields that the log notes when a record is shown: those that say
// something of a person, and secrets that were opened.
func (u *use) told() []int {
	out := []int{}
	var visit func(group *Field, all bool)
	visit = func(group *Field, all bool) {
		for _, f := range group.Properties {
			is := all || f.PersonalData || f.PersonalDataID || f.Secret && u.open
			if is && !f.isGroup() {
				out = append(out, f.ID)
			}
			visit(f, is)
			if f.Items != nil {
				visit(f.Items, is)
			}
		}
	}
	visit(u.view, false)
	slices.Sort(out)
	return out
}

func (g *registries) list(u *use) (any, error) {
	q := u.URL.Query()
	page, size := 1, 100
	for name, to := range map[string]*int{"page": &page, "pageSize": &size} {
		if v := q.Get(name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 1_000_000 || name == "pageSize" && n > maxEntries {
				return nil, invalid(fmt.Sprintf("%s is a number from 1; a page has at most %d", name, maxEntries))
			}
			*to = n
		}
	}
	a, conditions, order, err := g.searching(u)
	if err != nil {
		return nil, err
	}
	var count int64
	if err := u.tx.QueryRow(u.Context(), `SELECT count(*) FROM records r WHERE `+strings.Join(conditions, " AND "), a...).Scan(&count); err != nil {
		return nil, badSearch(err)
	}
	rows, err := u.tx.Query(u.Context(), `SELECT `+recordColumns+` FROM records r WHERE `+strings.Join(conditions, " AND ")+` ORDER BY `+order+`r.seq LIMIT `+strconv.Itoa(size)+` OFFSET `+strconv.Itoa((page-1)*size), a...)
	if err != nil {
		return nil, badSearch(err)
	}
	found, err := pgx.CollectRows(rows, scanStored)
	if err != nil {
		return nil, badSearch(err)
	}
	results := make([]map[string]any, len(found))
	ids := make([]string, len(found))
	for i, s := range found {
		if results[i], err = u.show(s); err != nil {
			return nil, err
		}
		ids[i] = s.ID
	}
	if err := g.wasRead(u, "read", ids, u.told(), map[string]any{"found": count}); err != nil {
		return nil, err
	}
	out := map[string]any{"count": count, "results": results}
	other := func(n int) string {
		to := maps.Clone(q)
		to.Set("page", strconv.Itoa(n))
		return u.URL.Path + "?" + url.Values(to).Encode()
	}
	if int64(page*size) < count {
		out["next"] = other(page + 1)
	}
	if page > 1 {
		out["previous"] = other(page - 1)
	}
	return out, nil
}

var hasWord = regexp.MustCompile(`[\p{L}\p{N}]`)

func badSearch(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "2201B" {
		return invalid("search is not a regular expression")
	}
	return err
}

// searching is what a list is of: by the words of the address, and what
// GovStack's names for them mean.
func (g *registries) searching(u *use) (args, []string, string, error) {
	q := u.URL.Query()
	var a args
	conditions := u.where(&a)
	if q.Get("archived") == "true" {
		conditions = append(conditions, `r.archived_at IS NOT NULL`)
	} else {
		conditions = append(conditions, live)
	}
	if u.input.Query != nil {
		match, err := u.match(u.input.Query, &a)
		if err != nil {
			return nil, nil, "", err
		}
		conditions = append(conditions, match)
	}
	// field is one that the caller sees in full, by name.
	seen := (&Schema{Properties: u.view.Properties}).find
	field := func(name string) (at, *Field, error) {
		where, f := seen(name)
		if f == nil || f.masked || f.Secret || where.listed || !f.single() {
			return where, nil, wrong(name, "is not a field that can be searched or ordered by")
		}
		return where, f, nil
	}
	for name, values := range q {
		name, is := strings.CutPrefix(name, "query.")
		if !is || values[0] == "" {
			continue
		}
		where, f, err := field(name)
		if err != nil {
			return nil, nil, "", err
		}
		var v any = values[0]
		switch f.Type {
		case "number", "integer":
			v = json.Number(values[0])
		case "boolean":
			v = values[0] == "true"
		}
		c, err := comparison(f, "==", v)
		if err != nil {
			return nil, nil, "", err
		}
		conditions = append(conditions, c.sql(where.ids, &a))
	}
	by, of := at{}, (*Field)(nil)
	if name := q.Get("filter"); name != "" {
		var err error
		if by, of, err = field(name); err != nil {
			return nil, nil, "", err
		}
	}
	if search := q.Get("search"); search != "" {
		if _, err := regexp.Compile(search); err != nil || len(search) > 200 {
			return nil, nil, "", invalid("search is a text or a regular expression of at most 200 bytes")
		}
		switch {
		case of != nil:
			conditions = append(conditions, `r.data #>> `+a.add(by.ids)+`::text[] ~* `+a.add(`^(?:`+search+`)$`)) // GovStack's tests want John, and not John Helmut
		case regexp.QuoteMeta(search) == search && hasWord.MatchString(search) && u.seesAllWords():
			conditions = append(conditions, `r.words @@ (plainto_tsquery('simple', `+a.add(search)+`)::text || ':*')::tsquery`)
		default:
			// Only in what the caller sees: a search in the rest would tell it.
			var any []string
			pattern := a.add(search)
			for _, f := range (&Schema{Properties: u.view.Properties}).byID() {
				if f.inWords() && f.Type == "string" && !f.masked && !f.listed && !f.partial {
					any = append(any, `r.data #>> `+a.add(f.ids)+`::text[] ~* `+pattern)
				}
			}
			conditions = append(conditions, "("+strings.Join(append(any, "false"), " OR ")+")")
		}
	}
	order := ""
	if name := q.Get("orderBy"); name != "" {
		var err error
		if by, of, err = field(name); err != nil {
			return nil, nil, "", err
		}
	}
	switch q.Get("ordering") {
	case "", "ascending", "descending":
		if of != nil {
			order = `r.data #>> '{` + strings.Join(by.ids, ",") + `}'` // numbers of fields; the count has no use for an argument
			if of.Type == "number" || of.Type == "integer" {
				order = "(" + order + ")::numeric"
			}
		} else if q.Get("ordering") != "" {
			order = `r.created_at`
		}
		if order != "" {
			if q.Get("ordering") == "descending" {
				order += " DESC NULLS LAST"
			}
			order += ", "
		}
	default:
		return nil, nil, "", invalid("ordering is ascending or descending, of the field that orderBy or filter names")
	}
	return a, conditions, order, nil
}

// seesAllWords reports whether what is searched by words is all the caller's.
func (u *use) seesAllWords() bool {
	seen := (&Schema{Properties: u.view.Properties}).byID()
	for id, p := range u.d.fields {
		if s, ok := seen[id]; p.inWords() && (!ok || s.masked) {
			return false
		}
	}
	// A field that a newer version no longer has is still in the words.
	for id := range storedIDs(u.d.stored) {
		if _, ok := seen[id]; !ok {
			return false
		}
	}
	return true
}

func storedIDs(group *Field) map[int]bool {
	out := map[int]bool{}
	for _, f := range group.Properties {
		out[f.ID] = true
		maps.Copy(out, storedIDs(f))
		if f.Items != nil {
			maps.Copy(out, storedIDs(f.Items))
		}
	}
	return out
}

func (g *registries) readOne(u *use) (any, error) {
	found, err := g.matching(u, u.input.Query, 1, "")
	if err != nil {
		return nil, err
	}
	if u.service.Kind == "exists" {
		if len(found) == 0 {
			return map[string]any{"answer": map[string]any{"status": false, "message": "Object not found from database"}}, g.wasRead(u, "exists", nil, nil, nil)
		}
		return map[string]any{"answer": map[string]any{"status": true, "message": "Object found from database"}}, g.wasRead(u, "exists", []string{found[0].ID}, nil, nil)
	}
	if len(found) == 0 {
		return status{http.StatusNotFound, map[string]any{"detail": errNoRecord.message, "error": errNoRecord.message, "code": errNoRecord.code}}, g.wasRead(u, "read", nil, nil, nil)
	}
	shown, err := u.show(found[0])
	if err != nil {
		return nil, err
	}
	return map[string]any{"content": shown}, g.wasRead(u, "read", []string{found[0].ID}, u.told(), nil)
}

func (g *registries) readValue(u *use) (any, error) {
	if u.param("ext") != "json" {
		return nil, invalid("a value is read as json")
	}
	s, err := g.byKey(u, "")
	if err != nil {
		return nil, err
	}
	names := strings.Split(u.param("field"), ".")
	if u.view.Properties[u.param("field")] != nil {
		names = []string{u.param("field")}
	}
	shown, err := u.show(*s)
	if err != nil {
		return nil, err
	}
	var v any = shown
	view := u.view
	for i, name := range names {
		if view == nil || view.Properties[name] == nil {
			return nil, missing("field")
		}
		m, _ := v.(map[string]any)
		v, view = m[name], view.Properties[name]
		if i == len(names)-1 && (view.Secret && !u.open) {
			return nil, forbidden("the field is a secret: " + headerKey + " opens it")
		}
	}
	return v, g.wasRead(u, "read", []string{s.ID}, []int{view.ID}, nil)
}

// Writing.

// store writes a record: a new one when was is nil. Everything that a write
// means happens here, whoever asks for it.
func (g *registries) store(u *use, was *stored, change doc) (*stored, error) {
	before := doc{}
	out := &stored{ID: uuid.NewString()}
	if was != nil {
		var err error
		if before, err = u.vault.opened(u.d, was.ID, was.Data); err != nil {
			return nil, err
		}
		*out = *was
	}
	after := clone(before)
	patch(u.d.stored, after, change)
	if err := readOnly(u.root, before, after, ""); err != nil {
		return nil, err
	}
	if err := u.v.Schema.trigger(after, &numbering{code: u.d.Code, root: u.root, scripts: u.scripts, next: func() (n int64, err error) {
		sql := `UPDATE counters SET value = value + 1 WHERE database_id = $1 RETURNING value`
		if u.service.Kind == "validate" {
			sql = `SELECT value + 1 FROM counters WHERE database_id = $1`
		}
		err = u.tx.QueryRow(u.Context(), sql, u.d.ID).Scan(&n)
		return n, err
	}}); err != nil {
		return nil, err
	}
	if found := validate(u.root, after, ""); len(found) > 0 {
		return nil, problem{status: http.StatusBadRequest, code: "INVALID", message: found[0].Error(), details: found}
	}
	if err := g.stays(u, after); err != nil {
		return nil, err
	}
	if u.service.Kind == "validate" {
		return out, nil
	}
	if err := g.checkLinks(u, before, after); err != nil {
		return nil, err
	}
	if was != nil {
		if err := g.stillLinked(u, was.ID, before, after); err != nil {
			return nil, err
		}
	}
	action := "update"
	insert := `UPDATE records SET data = $3, words = to_tsvector('simple', $4), owners = $5, rev = rev + 1, updated_at = now() WHERE id = $1 AND database_id = $2 RETURNING rev, seq, created_at, updated_at`
	if was == nil {
		action = "create"
		insert = `INSERT INTO records (id, database_id, data, words, owners) VALUES ($1, $2, $3, to_tsvector('simple', $4), $5) RETURNING rev, seq, created_at, updated_at`
	}
	if err := g.attach(u, out.ID, after); err != nil {
		return nil, err
	}
	kept, err := u.vault.closed(u.d.stored, out.ID, after)
	if err != nil {
		return nil, err
	}
	if err := u.tx.QueryRow(u.Context(), insert, out.ID, u.d.ID, encode(kept), words(u.d.stored, after), g.owners(u.d, after)).
		Scan(&out.Rev, &out.Seq, &out.Created, &out.Updated); err != nil {
		return nil, err
	}
	if err := g.keepFiles(u, out.ID, after); err != nil {
		return nil, err
	}
	if err := g.unique(u.Context(), u.tx, u.d, out.ID, after); err != nil {
		return nil, err
	}
	out.Data = kept
	e := u.entry(u.d.ID, action, nil)
	e.record, e.service, e.owners = out.ID, u.service.Name, append(g.owners(u.d, before), g.owners(u.d, after)...)
	var old doc
	if was != nil {
		old = was.Data
	}
	e.changed(u.d.stored, before, after, old, kept)
	if err := g.write(u.Context(), u.tx, e); err != nil {
		return nil, err
	}
	return out, g.tell(u.Context(), u.tx, u.d.ID, eventRecord, map[string]any{"database": u.d.Code, "record": out.ID, "action": action, "rev": out.Rev})
}

// answered is a record after a write.
func (g *registries) answered(u *use, s *stored) (any, error) {
	shown, err := u.show(*s)
	return map[string]any{"content": shown}, err
}

func (u *use) written(c *content) (doc, error) {
	if c == nil || c.Content == nil {
		return nil, invalid("write.content is the record")
	}
	return parse(u.view, c.Content, "")
}

func (g *registries) create(u *use) (any, error) {
	change, err := u.written(u.input.Write)
	if err != nil {
		return nil, err
	}
	s, err := g.store(u, nil, change)
	if err != nil {
		return nil, err
	}
	return g.answered(u, s)
}

func (g *registries) createEntries(u *use) (any, error) {
	var body struct {
		Write []content `json:"write"`
	}
	if err := u.read(&body); err != nil {
		return nil, err
	}
	if len(body.Write) == 0 || len(body.Write) > maxEntries {
		return nil, invalid(fmt.Sprintf("write has 1 to %d records", maxEntries))
	}
	ids := make([]string, len(body.Write))
	for i := range body.Write {
		change, err := u.written(&body.Write[i])
		var s *stored
		if err == nil {
			s, err = g.store(u, nil, change)
		}
		if err != nil {
			return nil, inEntry(i, err)
		}
		ids[i] = s.ID
	}
	return status{http.StatusCreated, map[string]any{"count": len(ids), "records": ids}}, nil
}

// inEntry says which of several records something is wrong with. None of them
// is written then.
func inEntry(i int, err error) error {
	var p problem
	var v errValue
	switch {
	case errors.As(err, &p):
		p.message = fmt.Sprintf("record %d: %s", i+1, p.message)
		return p
	case errors.As(err, &v):
		return problem{status: http.StatusBadRequest, code: "INVALID", message: fmt.Sprintf("record %d: %s", i+1, v.Error()), details: []errValue{v}}
	}
	return err
}

func (g *registries) validateOnly(u *use) (any, error) {
	change, err := u.written(u.input.Write)
	if err == nil {
		_, err = g.store(u, nil, change)
	}
	var p problem
	var v errValue
	switch {
	case errors.As(err, &v):
		return map[string]any{"valid": false, "problems": []errValue{v}}, nil
	case errors.As(err, &p) && p.code == "INVALID":
		return map[string]any{"valid": false, "problems": p.details}, nil
	case err != nil:
		return nil, err
	}
	return map[string]any{"valid": true, "problems": []errValue{}}, nil
}

var errMany = conflict("MANY", "more than one record is meant: say more of it, or use updateEntries")

func (g *registries) update(u *use) (any, error) {
	found, err := g.matching(u, u.input.Query, 2, lockWrite+" OF r")
	if err != nil {
		return nil, err
	}
	switch len(found) {
	case 0:
		return nil, errNoRecord
	case 2:
		return nil, errMany
	}
	return g.updated(u, found[0])
}

func (g *registries) updated(u *use, s stored) (any, error) {
	change, err := u.written(u.input.Write)
	if err != nil {
		return nil, err
	}
	after, err := g.store(u, &s, change)
	if err != nil {
		return nil, err
	}
	shown, err := u.show(*after)
	if err != nil || u.service.Kind != "update" {
		return map[string]any{"content": shown}, err
	}
	// GovStack answers an update with what was asked, and its tests look for it.
	return map[string]any{"query": u.input.Query, "write": u.input.Write, "content": shown}, nil
}

func (g *registries) updateOrCreate(u *use) (any, error) {
	found, err := g.matching(u, u.input.Query, 2, lockWrite+" OF r")
	if err != nil {
		return nil, err
	}
	switch len(found) {
	case 0:
		return g.create(u)
	case 2:
		return nil, errMany
	}
	return g.updated(u, found[0])
}

func (g *registries) updateEntries(u *use) (any, error) {
	found, err := g.matching(u, u.input.Query, maxEntries+1, lockWrite+" OF r")
	if err != nil {
		return nil, err
	}
	if len(found) > maxEntries {
		return nil, conflict("MANY", fmt.Sprintf("more than %d records are meant: ask for them in parts", maxEntries))
	}
	change, err := u.written(u.input.Write)
	if err != nil {
		return nil, err
	}
	for i := range found {
		if _, err := g.store(u, &found[i], change); err != nil {
			return nil, inEntry(i, err)
		}
	}
	return map[string]any{"count": len(found)}, nil
}

func (g *registries) deleteOne(u *use) (any, error) {
	s, err := g.byKey(u, lockWrite+" OF r")
	if err != nil {
		return nil, err
	}
	return status{code: http.StatusNoContent}, g.remove(u, *s, 0)
}

// deleteEntries deletes the records of a query, or those whose numbers are
// given: all of them, or none when one cannot be.
func (g *registries) deleteEntries(u *use) (any, error) {
	var found []stored
	var err error
	if u.input.Records != nil {
		if u.input.Query != nil {
			return nil, invalid("the records are said by query or by records, not by both")
		}
		found, err = g.numbered(u, u.input.Records)
	} else {
		found, err = g.matching(u, u.input.Query, maxEntries+1, lockWrite+" OF r")
	}
	if err != nil {
		return nil, err
	}
	if len(found) > maxEntries {
		return nil, conflict("MANY", fmt.Sprintf("more than %d records are meant: ask for them in parts", maxEntries))
	}
	count := len(found)
	// Those that link to others among them go first, and they are mostly the
	// newer. What is still linked to waits for the next round.
	slices.Reverse(found)
	for len(found) > 0 {
		var waiting []stored
		var why error
		for i, s := range found {
			err := pgx.BeginFunc(u.Context(), u.tx, func(tx pgx.Tx) error {
				one := *u
				one.tx = tx
				var there bool // it may have gone with another
				if err := tx.QueryRow(u.Context(), `SELECT EXISTS (SELECT FROM records WHERE id = $1)`, s.ID).Scan(&there); err != nil || !there {
					return err
				}
				return g.remove(&one, s, 0)
			})
			var p problem
			switch {
			case errors.As(err, &p) && p.code == "LINKED":
				waiting = append(waiting, s)
				if why == nil {
					why = problem{status: p.status, code: p.code, message: "record " + s.ID + ": " + p.message}
				}
			case err != nil:
				return nil, inEntry(i, err)
			}
		}
		if len(waiting) == len(found) {
			return nil, why
		}
		found = waiting
	}
	return map[string]any{"count": count}, nil
}

// numbered finds records by their numbers. One that is not there is an error:
// whoever chose it should know.
func (g *registries) numbered(u *use, numbers []string) ([]stored, error) {
	if len(numbers) == 0 || len(numbers) > maxEntries {
		return nil, invalid(fmt.Sprintf("records has 1 to %d numbers", maxEntries))
	}
	ids := make([]string, len(numbers))
	for i, n := range numbers {
		id, err := uuid.Parse(n)
		if err != nil {
			return nil, wrong(fmt.Sprintf("records/%d", i), "is a record's number, a UUID")
		}
		ids[i] = id.String()
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	var a args
	conditions := append(u.where(&a), live, `r.id = ANY (`+a.add(ids)+`::uuid[])`)
	found, err := g.find(u, a, conditions, "", len(ids), lockWrite+" OF r")
	if err == nil && len(found) != len(ids) {
		err = problem{status: http.StatusNotFound, code: "NOT_FOUND", message: fmt.Sprintf("%d of the %d records are not there; none was deleted", len(ids)-len(found), len(ids))}
	}
	return found, err
}

const maxCascade = 5

func (g *registries) remove(u *use, s stored, depth int) error {
	plain, err := u.vault.opened(u.d, s.ID, s.Data)
	if err != nil {
		return err
	}
	if err := g.unlink(u, s.ID, plain, depth); err != nil {
		return err
	}
	e := u.entry(u.d.ID, "delete", nil)
	e.record, e.service, e.owners = s.ID, u.service.Name, g.owners(u.d, plain)
	e.changed(u.d.stored, plain, doc{}, s.Data, nil)
	if err := g.write(u.Context(), u.tx, e); err != nil {
		return err
	}
	if _, err := u.tx.Exec(u.Context(), `DELETE FROM records WHERE id = $1`, s.ID); err != nil {
		return err
	}
	return g.tell(u.Context(), u.tx, u.d.ID, eventRecord, map[string]any{"database": u.d.Code, "record": s.ID, "action": "delete", "rev": s.Rev})
}

func (g *registries) archiveOne(u *use) (any, error) {
	s, err := g.byKey(u, lockWrite+" OF r")
	if err != nil {
		return nil, err
	}
	back := u.URL.Query().Get("undo") == "true"
	if _, err := u.tx.Exec(u.Context(), `UPDATE records SET archived_at = CASE WHEN $2 THEN NULL ELSE coalesce(archived_at, now()) END, rev = rev + 1 WHERE id = $1`, s.ID, back); err != nil {
		return nil, err
	}
	action := map[bool]string{false: "archive", true: "unarchive"}[back]
	e := u.entry(u.d.ID, action, nil)
	e.record, e.service = s.ID, u.service.Name
	if err := g.write(u.Context(), u.tx, e); err != nil {
		return nil, err
	}
	return status{code: http.StatusNoContent}, g.tell(u.Context(), u.tx, u.d.ID, eventRecord, map[string]any{"database": u.d.Code, "record": s.ID, "action": action, "rev": s.Rev + 1})
}

// eraseRecord takes a record away for good, with what the log says was in it.
// That it was there, and who read it, stays.
func (g *registries) eraseRecord(r request) (any, error) {
	id, err := uuid.Parse(r.param("id"))
	if err != nil {
		return nil, invalid("a record's number is a UUID")
	}
	err = pgx.BeginFunc(r.Context(), g.DB(), func(tx pgx.Tx) error {
		d, err := g.managed(r, tx, lockShare)
		if err != nil {
			return err
		}
		return g.erase(r, tx, d, id.String())
	})
	return status{code: http.StatusNoContent}, err
}

func (g *registries) erase(r request, tx pgx.Tx, d *database, id string) error {
	var known bool
	if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT FROM log WHERE record_id = $1 AND database_id = $2)`, id, d.ID).Scan(&known); err != nil {
		return err
	}
	if !known {
		return errNoRecord
	}
	rows, err := tx.Query(r.Context(), `SELECT `+recordColumns+` FROM records r WHERE r.id = $1 AND r.database_id = $2 FOR UPDATE`, id, d.ID)
	if err != nil {
		return err
	}
	found, err := pgx.CollectRows(rows, scanStored)
	if err != nil {
		return err
	}
	if len(found) == 1 {
		u := &use{request: r, tx: tx, d: d, service: service{Name: "erase"}}
		if u.vault, err = g.vault(d.ID, d.sealed); err != nil {
			return err
		}
		if err := g.remove(u, found[0], 0); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(r.Context(), `UPDATE log SET change_sealed = NULL WHERE record_id = $1 AND change_sealed IS NOT NULL`, id); err != nil {
		return err
	}
	e := r.entry(d.ID, "erase", nil)
	e.record = id
	return g.write(r.Context(), tx, e)
}

// expire erases archived records that were kept as long as their database says.
// One that cannot be erased does not keep the others: it is left for the next
// time, and the first error is returned.
func (g *registries) expire(ctx context.Context) error {
	var first error
	failed := []string{}
	for {
		var id string
		err := pgx.BeginFunc(ctx, g.DB(), func(tx pgx.Tx) error {
			var of int64
			err := tx.QueryRow(ctx, `SELECT r.id::text, r.database_id FROM records r JOIN databases d ON d.id = r.database_id
				WHERE d.retention_days > 0 AND r.archived_at < now() - make_interval(days => d.retention_days) AND NOT r.id = ANY ($1::uuid[]) LIMIT 1 FOR UPDATE OF r SKIP LOCKED`, failed).Scan(&id, &of)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			d, err := g.load(ctx, tx, "id", of, lockNone)
			if err != nil || d == nil {
				return err
			}
			err = pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) error { return g.erase(background(ctx, "system", "Retention"), tx, d, id) })
			var p problem
			if errors.As(err, &p) {
				// Another record needs this one: it is kept, and asked for again
				// after a day.
				_, err = tx.Exec(ctx, `UPDATE records SET archived_at = archived_at + interval '1 day' WHERE id = $1`, id)
			}
			return err
		})
		if err != nil {
			if first == nil {
				first = fmt.Errorf("retention of record %q: %w", id, err)
			}
			failed = append(failed, id)
		}
		if id == "" || ctx.Err() != nil { // there is no other
			return first
		}
	}
}

// schema is a view as its reader is told of it.
func (f *Field) schema() *Schema {
	return &Schema{Type: "object", Properties: f.Properties, Required: f.required()}
}

func (f *Field) required() []string {
	return slices.DeleteFunc(slices.Clone(f.Required), func(name string) bool { return f.Properties[name] == nil })
}
