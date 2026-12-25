package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// entry is a line of the log before it is written.
type entry struct {
	caller
	database int64
	record   string
	owners   [][]byte
	action   string
	service  string
	fields   []int
	detail   map[string]any
	changes  []changed
}

// changed is what one field had before and has now. Of a secret only that it
// changed is noted.
type changed struct {
	Field  int `json:"field"`
	Before any `json:"before,omitempty"`
	After  any `json:"after,omitempty"`
}

func (r request) entry(database int64, action string, detail map[string]any) entry {
	return entry{caller: r.caller, database: database, action: action, detail: detail}
}

// entry says also by which right a database was used, when it was not a right of
// the system's own.
func (u *use) entry(database int64, action string, detail map[string]any) entry {
	if len(u.by) > 0 {
		detail = maps.Clone(detail)
		if detail == nil {
			detail = map[string]any{}
		}
		maps.Copy(detail, u.by)
	}
	return u.request.entry(database, action, detail)
}

// changed notes the fields that a write changed: compared in plain, and kept as
// the record keeps them.
func (e *entry) changed(group *Field, before, after, was, is doc) {
	for _, key := range sortedKeys(group.Properties) {
		f := group.Properties[key]
		if same(before[key], after[key]) {
			continue
		}
		if f.isGroup() {
			sub := func(d doc) doc { m, _ := d[key].(doc); return m }
			e.changed(f, sub(before), sub(after), sub(was), sub(is))
			continue
		}
		e.fields = append(e.fields, f.ID)
		c := changed{Field: f.ID}
		if !f.Secret {
			c.Before, c.After = was[key], is[key]
		}
		e.changes = append(e.changes, c)
	}
}

type person struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

const readerAbout = "log-reader"

func changeAbout(record string) string { return "log-change:" + record }

func (g *registries) whoReads(c caller) (print, sealed []byte) {
	if c.reader == "" {
		return nil, nil
	}
	return g.ownerPrint(c.reader), g.Seal(encode(person{c.reader, c.readerName}), readerAbout)
}

func (g *registries) write(ctx context.Context, tx querierExec, e entry) error {
	var record *string
	if e.record != "" {
		record = &e.record
	}
	var sealed, print []byte
	if len(e.changes) > 0 {
		plain := encode(e.changes)
		sealed, print = g.Seal(plain, changeAbout(e.record)), g.Fingerprint(plain)
	}
	if e.detail == nil {
		e.detail = map[string]any{}
	}
	if e.fields == nil {
		e.fields = []int{}
	}
	slices.SortFunc(e.owners, bytes.Compare)
	owners := slices.CompactFunc(e.owners, bytes.Equal)
	if owners == nil {
		owners = [][]byte{}
	}
	readerPrint, reader := g.whoReads(e.caller)
	_, err := tx.Exec(ctx, `INSERT INTO log (database_id, record_id, owners, action, service, actor, actor_name, reader_print, reader_sealed, institution, basis, consent, fields, detail, change_sealed, change_print)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)`,
		e.database, record, owners, e.action, e.service, e.actor, e.name, readerPrint, reader, e.institution, e.basis, e.consent, e.fields, encode(e.detail), sealed, print)
	return err
}

// wasRead notes that somebody was shown records, a line for each so that whom
// it is about can find it. fields are the personal ones that were shown.
func (g *registries) wasRead(u *use, action string, records []string, fields []int, detail map[string]any) error {
	if len(records) == 0 || detail != nil {
		e := u.entry(u.d.ID, action, detail)
		if detail != nil {
			e.action = "search"
		}
		e.service = u.service.Name
		if err := g.write(u.Context(), u.tx, e); err != nil {
			return err
		}
		if len(records) == 0 || len(fields) == 0 {
			return nil // nothing of anybody was in the list
		}
	}
	if fields == nil {
		fields = []int{}
	}
	readerPrint, reader := g.whoReads(u.caller)
	_, err := u.tx.Exec(u.Context(), `INSERT INTO log (database_id, record_id, owners, action, service, actor, actor_name, reader_print, reader_sealed, institution, basis, consent, fields, detail)
		SELECT $1, r.id, r.owners, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13 FROM records r WHERE r.id = ANY ($2::uuid[]) ORDER BY r.seq`,
		u.d.ID, records, action, u.service.Name, u.actor, u.name, readerPrint, reader, u.institution, u.basis, u.consent, fields, encode(u.entry(0, "", map[string]any{}).detail))
	return err
}

// tell sends an event to the systems that read the whole of a database. It
// says which record, and nothing of what is in it. So one of a record is not
// for who reads only by a service that is for some of them.
func (g *registries) tell(ctx context.Context, tx pgx.Tx, database int64, event string, data any) error {
	rows, err := tx.Query(ctx, `SELECT substr(subject, 8) FROM `+rights+` WHERE database_id = $1 AND subject LIKE 'client:%' AND filter IS NULL AND consent = ''
		AND services && '{*,manage,data-read,data-list}' AND ($2 OR 'manage' = ANY (services) OR EXISTS (
			SELECT FROM unnest('{data-read,data-list}'::text[]) k (reads) LEFT JOIN services s ON s.database_id = $1 AND s.name = reads
			WHERE g.services && ARRAY[reads, '*'] AND (s.name IS NULL OR s.visible AND NOT s.deleted AND s.filter IS NULL)))`, database, event != eventRecord)
	if err != nil {
		return err
	}
	clients, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, c := range clients {
		if err := g.Publish(ctx, tx, c, event, data); err != nil {
			return err
		}
	}
	return nil
}

// The chain.

// lineOf is a line as it is chained: what was erased is there by its print.
const lineOf = `jsonb_build_array(id, extract(epoch FROM at)::text, database_id, record_id, owners, action, service, actor, actor_name, reader_print, reader_sealed,
	institution, basis, consent, fields, detail, change_print)::text`

func (g *registries) link(before []byte, position int64, line string) []byte {
	return g.Fingerprint(slices.Concat([]byte("log:"+strconv.FormatInt(position, 10)+":"), before, []byte(line)))
}

// chain gives every new line its place after the last. The key is the block's,
// so that whoever has only the database cannot make another chain.
func (g *registries) chain(ctx context.Context) error {
	return pgx.BeginFunc(ctx, g.DB(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('registries-log'))`); err != nil {
			return err
		}
		var position int64
		var head []byte
		if err := tx.QueryRow(ctx, `SELECT position, chain FROM log WHERE position IS NOT NULL ORDER BY position DESC LIMIT 1`).Scan(&position, &head); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id, `+lineOf+` FROM log WHERE position IS NULL ORDER BY id LIMIT 5000`)
		if err != nil {
			return err
		}
		var ids, positions []int64
		var chains [][]byte
		var id int64
		var line string
		if _, err := pgx.ForEachRow(rows, []any{&id, &line}, func() error {
			position++
			head = g.link(head, position, line)
			ids, positions, chains = append(ids, id), append(positions, position), append(chains, head)
			return nil
		}); err != nil || len(ids) == 0 {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE log l SET position = n.position, chain = n.chain FROM unnest($1::bigint[], $2::bigint[], $3::bytea[]) n (id, position, chain) WHERE l.id = n.id`, ids, positions, chains)
		return err
	})
}

type head struct {
	Position int64  `json:"position"`
	Chain    string `json:"chain"`
}

type wrongLine struct {
	Position int64  `json:"position"`
	Reason   string `json:"reason"`
}

// verifyLog checks the chain from a line on. The end could be cut off without
// showing here, so an auditor keeps the head and asks for what comes after it.
func (g *registries) verifyLog(r request) (any, error) {
	const limit = 5000
	q := r.URL.Query()
	from := head{}
	if v := q.Get("after"); v != "" && v != "0" {
		var err error
		if from.Position, err = number(v); err != nil {
			return nil, err
		}
		var chain []byte
		err = g.DB().QueryRow(r.Context(), `SELECT chain FROM log WHERE position = $1`, from.Position).Scan(&chain)
		if errors.Is(err, pgx.ErrNoRows) {
			return map[string]any{"valid": false, "checked": 0, "more": false, "waiting": 0, "head": head{}, "wrong": []wrongLine{{from.Position, "it is not there any more"}}}, nil
		}
		if err != nil {
			return nil, err
		}
		from.Chain = hex.EncodeToString(chain)
		if kept := q.Get("chain"); kept != "" && kept != from.Chain {
			return map[string]any{"valid": false, "checked": 0, "more": false, "waiting": 0, "head": from, "wrong": []wrongLine{{from.Position, "the chain is not the one that was kept"}}}, nil
		}
	}
	rows, err := g.DB().Query(r.Context(), `SELECT position, chain, record_id::text, change_sealed, change_print, `+lineOf+` FROM log WHERE position > $1 ORDER BY position LIMIT $2`, from.Position, limit)
	if err != nil {
		return nil, err
	}
	wrongs := []wrongLine{}
	last, before := from.Position, []byte(nil)
	if before, err = hex.DecodeString(from.Chain); err != nil {
		return nil, err
	}
	checked := 0
	var position int64
	var chain, sealed, print []byte
	var record *string
	var line string
	if _, err := pgx.ForEachRow(rows, []any{&position, &chain, &record, &sealed, &print, &line}, func() error {
		say := func(reason string) { wrongs = append(wrongs, wrongLine{position, reason}) }
		if position != last+1 {
			say("lines before it are missing")
		}
		if !bytes.Equal(chain, g.link(before, position, line)) {
			say("it is not what was written, or not after what is before it")
		}
		if sealed != nil {
			about := ""
			if record != nil {
				about = *record
			}
			if plain, err := g.Open(sealed, changeAbout(about)); err != nil || !bytes.Equal(g.Fingerprint(plain), print) {
				say("what it says was changed is not what was written")
			}
		}
		last, before = position, bytes.Clone(chain)
		checked++
		return nil
	}); err != nil {
		return nil, err
	}
	var waiting int64
	if err := g.DB().QueryRow(r.Context(), `SELECT count(*) FROM log WHERE position IS NULL`).Scan(&waiting); err != nil {
		return nil, err
	}
	return map[string]any{"valid": len(wrongs) == 0, "checked": checked, "more": checked == limit, "waiting": waiting,
		"head": head{last, hex.EncodeToString(before)}, "wrong": wrongs}, nil
}

// Reading the log.

type logLine struct {
	ID          int64          `json:"id"`
	At          time.Time      `json:"at"`
	Record      *string        `json:"record,omitempty"`
	Action      string         `json:"action"`
	Service     string         `json:"service,omitempty"`
	Actor       string         `json:"actor"`
	ActorName   string         `json:"actorName"`
	Reader      *person        `json:"reader,omitempty"`
	Institution string         `json:"institution,omitempty"`
	Basis       string         `json:"basis,omitempty"`
	Consent     string         `json:"consent,omitempty"`
	Fields      []string       `json:"fields"`
	Detail      map[string]any `json:"detail"`
	Changes     []shownChange  `json:"changes,omitempty"`
	Erased      bool           `json:"erased,omitempty"` // it said what changed, and that was erased
}

type shownChange struct {
	Field  string `json:"field"`
	Secret bool   `json:"secret,omitempty"`
	Before any    `json:"before"`
	After  any    `json:"after"`
}

// searchLog is what was done with a database. Whoever manages it is told what
// was changed; an auditor only in which fields.
func (g *registries) searchLog(r request) (any, error) {
	d, err := g.byCode(r.Context(), g.DB(), r.param("code"), lockNone)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, missing("database")
	}
	manager, err := g.allowed(r, g.DB(), d, serviceManage)
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	var a args
	where := []string{`database_id = ` + a.add(d.ID)}
	detail := map[string]any{}
	if v := q.Get("record"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			return nil, invalid("record is a record's number, a UUID")
		}
		where = append(where, `record_id = `+a.add(id.String()))
		detail["record"] = id.String()
	}
	for name, column := range map[string]string{"action": "action", "actor": "actor", "service": "service"} {
		if v := q.Get(name); v != "" {
			where = append(where, column+` = `+a.add(v))
			detail[name] = v
		}
	}
	if v := q.Get("person"); v != "" {
		where = append(where, `owners @> `+a.add([][]byte{g.ownerPrint(v)})+`::bytea[]`)
	}
	if v := q.Get("reader"); v != "" {
		where = append(where, `reader_print = `+a.add(g.ownerPrint(v)))
	}
	for name, op := range map[string]string{"from": ">=", "to": "<"} {
		if v := q.Get(name); v != "" {
			at, err := moment(v)
			if err != nil {
				return nil, err
			}
			if name == "to" && len(v) == len(time.DateOnly) {
				at = at.AddDate(0, 0, 1)
			}
			where = append(where, `at `+op+` `+a.add(at))
		}
	}
	if v := q.Get("before"); v != "" {
		n, err := number(v)
		if err != nil {
			return nil, err
		}
		where = append(where, `id < `+a.add(n))
	}
	limit := 100
	if v := q.Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > 1000 {
			return nil, invalid("limit is 1 to 1000")
		}
	}
	rows, err := g.DB().Query(r.Context(), `SELECT id, at, record_id::text, action, service, actor, actor_name, reader_sealed, institution, basis, consent, fields, detail, change_sealed, change_print IS NOT NULL
		FROM log WHERE `+strings.Join(where, " AND ")+` ORDER BY id DESC LIMIT `+strconv.Itoa(limit), a...)
	if err != nil {
		return nil, err
	}
	lines, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (logLine, error) {
		var l logLine
		var reader, sealed []byte
		var fields []int
		var change bool
		if err := row.Scan(&l.ID, &l.At, &l.Record, &l.Action, &l.Service, &l.Actor, &l.ActorName, &reader, &l.Institution, &l.Basis, &l.Consent, &fields, &l.Detail, &sealed, &change); err != nil {
			return l, err
		}
		l.Fields = fieldNames(d, fields)
		l.Erased = change && sealed == nil
		var err error
		if l.Reader, err = g.readerOf(reader); err != nil || sealed == nil || manager == nil {
			return l, err
		}
		record := ""
		if l.Record != nil {
			record = *l.Record
		}
		plain, err := g.Open(sealed, changeAbout(record))
		if err != nil {
			return l, err
		}
		var changes []changed
		if err := decode(bytes.NewReader(plain), &changes); err != nil {
			return l, err
		}
		for _, c := range changes {
			p, ok := d.fields[c.Field]
			if !ok {
				continue
			}
			one := shownChange{Field: p.name(), Secret: p.Secret}
			if !p.Secret {
				if one.Before, err = p.render(c.Before, nil); err != nil {
					return l, err
				}
				if one.After, err = p.render(c.After, nil); err != nil {
					return l, err
				}
			}
			l.Changes = append(l.Changes, one)
		}
		return l, nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"log": lines}, g.write(r.Context(), g.DB(), r.entry(d.ID, "log.read", detail))
}

func fieldNames(d *database, ids []int) []string {
	out := []string{}
	for _, id := range ids {
		if p, ok := d.fields[id]; ok {
			out = append(out, p.name())
		}
	}
	slices.Sort(out)
	return out
}

func moment(v string) (time.Time, error) {
	at, err := time.Parse(time.RFC3339, v)
	if err != nil {
		at, err = time.Parse(time.DateOnly, v)
	}
	if err != nil {
		return at, invalid(v + " is not a date like 2026-12-31, or a time like 2026-12-31T23:59:00Z")
	}
	return at, nil
}

func (g *registries) readerOf(sealed []byte) (*person, error) {
	if sealed == nil {
		return nil, nil
	}
	plain, err := g.Open(sealed, readerAbout)
	if err != nil {
		return nil, err
	}
	var p person
	return &p, json.Unmarshal(plain, &p)
}

// usageLine is one reading of a person's data, in GovStack's words.
type usageLine struct {
	ID              int64       `json:"id"`
	ReaderID        string      `json:"readerId"`
	ReaderInitials  string      `json:"readerInitials"`
	InstitutionID   string      `json:"readerInstitutionId"`
	InstitutionName string      `json:"readerInstitutionName"`
	Application     string      `json:"readerApplicationName"`
	At              time.Time   `json:"searchDateTime"`
	References      []reference `json:"refrences"` //nolint:misspell // so GovStack spells it
	// What GovStack does not have.
	Database     string   `json:"databaseId"`
	DatabaseName string   `json:"databaseName"`
	Action       string   `json:"action"`
	Fields       []string `json:"fields"`
	Consent      string   `json:"consent,omitempty"`
}

type reference struct {
	ID string `json:"ReferenceID"`
}

func initials(name string) string {
	var b strings.Builder
	for _, word := range strings.Fields(name) {
		for _, letter := range word {
			b.WriteRune(unicode.ToUpper(letter))
			b.WriteByte('.')
			break
		}
	}
	return b.String()
}

// usageOf is who did what with a person's data, the newest first.
func (g *registries) usageOf(ctx context.Context, who string, only *database, before int64) ([]usageLine, error) {
	var a args
	where := `owners @> ` + a.add([][]byte{g.ownerPrint(who)}) + `::bytea[] AND action <> 'usage'`
	if only != nil {
		where += ` AND database_id = ` + a.add(only.ID)
	}
	if before > 0 {
		where += ` AND id < ` + a.add(before)
	}
	type found struct {
		usageLine
		database int64
		fields   []int
	}
	rows, err := g.DB().Query(ctx, `SELECT id, at, database_id, action, actor_name, reader_sealed, institution, basis, consent, fields FROM log WHERE `+where+` ORDER BY id DESC LIMIT 1000`, a...)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (found, error) {
		var l found
		var sealed []byte
		var basis string
		if err := row.Scan(&l.ID, &l.At, &l.database, &l.Action, &l.Application, &sealed, &l.InstitutionID, &basis, &l.Consent, &l.fields); err != nil {
			return l, err
		}
		l.InstitutionName, l.References = l.InstitutionID, []reference{}
		if basis != "" {
			l.References = append(l.References, reference{basis})
		}
		reader, err := g.readerOf(sealed)
		if reader != nil {
			l.ReaderID, l.ReaderInitials = reader.ID, initials(reader.Name)
		}
		return l, err
	})
	if err != nil {
		return nil, err
	}
	known := map[int64]*database{}
	out := []usageLine{}
	for _, l := range all {
		d, ok := known[l.database]
		if !ok {
			if d, err = g.load(ctx, g.DB(), "id", l.database, lockNone); err != nil {
				return nil, err
			}
			known[l.database] = d
		}
		l.Fields = []string{}
		if d != nil {
			l.Database, l.DatabaseName, l.Fields = d.Code, d.Name, fieldNames(d, l.fields)
		}
		out = append(out, l.usageLine)
	}
	return out, nil
}

func first(q map[string][]string, names ...string) string {
	for _, name := range names {
		if v := q[name]; len(v) > 0 && v[0] != "" {
			return v[0]
		}
	}
	return ""
}

// personalDataUsage tells a system who read a person's data: GovStack's
// address, by which a portal asks for the citizen who is there. Asking is itself
// noted.
func (g *registries) personalDataUsage(r request) (any, error) {
	q := r.URL.Query()
	who, code := first(q, "userId", "userID"), first(q, "databaseId", "DatabaseID", "databaseID")
	if !slices.ContainsFunc([]rune(who), func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) }) {
		return nil, invalid("userId is the person's number")
	}
	var d *database
	if code != "" {
		var err error
		if d, err = g.byCode(r.Context(), g.DB(), code, lockNone); err != nil {
			return nil, err
		}
		if d == nil {
			return nil, invalid("there is no database " + code)
		}
	}
	return g.usage(r, who, d)
}

func (g *registries) usage(r request, who string, d *database) (any, error) {
	before := int64(0)
	if v := r.URL.Query().Get("before"); v != "" {
		var err error
		if before, err = number(v); err != nil {
			return nil, err
		}
	}
	lines, err := g.usageOf(r.Context(), who, d, before)
	if err != nil {
		return nil, err
	}
	e := r.entry(0, "usage", nil)
	if d != nil {
		e.database = d.ID
	}
	e.owners = [][]byte{g.ownerPrint(who)}
	return lines, g.write(r.Context(), g.DB(), e)
}

// myUsage is the same for a person who asks with their own token.
func (g *registries) myUsage(r request) (any, error) {
	if r.person == "" {
		return nil, problem{status: http.StatusUnauthorized, code: "NOT_AUTHENTICATED", message: headerPerson + " says whose data it is about"}
	}
	return g.usage(r, r.person, nil)
}

// actions counts what was done with a database, by day.
func (g *registries) actions(ctx context.Context, d *database, since time.Time) (map[string]map[string]int64, error) {
	rows, err := g.DB().Query(ctx, `SELECT to_char(at AT TIME ZONE 'UTC', 'YYYY-MM-DD'), action, count(*) FROM log WHERE database_id = $1 AND at >= $2 AND record_id IS NOT NULL GROUP BY 1, 2`, d.ID, since)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]int64{}
	var day, action string
	var n int64
	_, err = pgx.ForEachRow(rows, []any{&day, &action, &n}, func() error {
		if out[day] == nil {
			out[day] = map[string]int64{}
		}
		maps.Copy(out[day], map[string]int64{action: n})
		return nil
	})
	return out, err
}
