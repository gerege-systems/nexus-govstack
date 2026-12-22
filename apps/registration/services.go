package main

import (
	"context"
	"encoding/base64"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk/blockapi"
	"github.com/jackc/pgx/v5"
)

// What designers do: services, the lists and the institutions that they use,
// and trying a service out before it is published.

type serviceRow struct {
	Key          string    `json:"key"`
	Name         Text      `json:"name"`
	Type         string    `json:"type"`
	Enabled      bool      `json:"enabled"`
	Version      int       `json:"version"` // 0 is that it was never published
	Changed      bool      `json:"changed"` // the draft is not what is published
	Applications int       `json:"applications"`
	ChangedBy    string    `json:"changedBy"`
	ChangedAt    time.Time `json:"changedAt"`
}

func (g *registration) listServices(r request) (any, error) {
	rows, err := g.DB().Query(r.Context(), `SELECT s.key, s.draft, s.enabled, coalesce(v.version, 0), v.model IS DISTINCT FROM s.draft,
			(SELECT count(*) FROM applications a WHERE a.service_id = s.id AND NOT a.trial AND a.state <> 'draft'), s.changed_by, s.changed_at
		FROM services s LEFT JOIN LATERAL (SELECT version, model FROM versions WHERE service_id = s.id AND version > 0 ORDER BY version DESC LIMIT 1) v ON true ORDER BY s.key`)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (serviceRow, error) {
		var one serviceRow
		var draft Service
		err := row.Scan(&one.Key, &draft, &one.Enabled, &one.Version, &one.Changed, &one.Applications, &one.ChangedBy, &one.ChangedAt)
		one.Name, one.Type = draft.Name, draft.Type
		return one, err
	})
	return map[string]any{"services": all}, err
}

// readService takes a definition. What is wrong with it does not keep it from
// being saved, only from being published.
func readService(r request) (*Service, error) {
	s := &Service{}
	if err := r.Read(s); err != nil {
		return nil, err
	}
	if !serviceKey.MatchString(s.Key) {
		return nil, invalid("the key is small Latin letters, digits and hyphens")
	}
	if err := s.whole(); err != nil {
		return nil, invalid(err.Error())
	}
	s.tidyUp()
	return s, nil
}

func (g *registration) createService(r request) (any, error) {
	s, err := readService(r)
	if err != nil {
		return nil, err
	}
	if err := g.InTx(r.Context(), func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `INSERT INTO services (key, draft, created_by, changed_by) VALUES ($1, $2, $3, $3) ON CONFLICT (key) DO NOTHING`, s.Key, encode(s), r.By.Actor)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return conflict("EXISTS", "there is a service with this key")
		}
		return audit(r.Context(), tx, r.By, "service.created", s.Key)
	}); err != nil {
		return nil, err
	}
	out, err := g.showService(r, s.Key)
	return created(out), err
}

type versionRow struct {
	Version     int       `json:"version"`
	PublishedBy string    `json:"publishedBy"`
	PublishedAt time.Time `json:"publishedAt"`
}

func (g *registration) showService(r request, key string) (any, error) {
	var id string
	var draft Service
	var enabled bool
	var at time.Time
	err := g.DB().QueryRow(r.Context(), `SELECT id, draft, enabled, changed_at FROM services WHERE key = $1`, key).Scan(&id, &draft, &enabled, &at)
	if none(err) {
		return nil, missing("service")
	}
	if err != nil {
		return nil, err
	}
	rows, err := g.DB().Query(r.Context(), `SELECT version, published_by, published_at FROM versions WHERE service_id = $1 AND version > 0 ORDER BY version DESC`, id)
	if err != nil {
		return nil, err
	}
	versions, err := pgx.CollectRows(rows, pgx.RowToStructByPos[versionRow])
	return map[string]any{"id": id, "service": &draft, "enabled": enabled, "changedAt": at, "versions": versions, "faults": draft.check()}, err
}

func (g *registration) readService(r request) (any, error) { return g.showService(r, r.Param("key")) }

func (g *registration) changeService(r request) (any, error) {
	s, err := readService(r)
	if err != nil {
		return nil, err
	}
	key := r.Param("key")
	if s.Key != key {
		return nil, invalid("the key of a service stays as it is")
	}
	// Two designers at once: the second is told, and does not undo the first.
	var seen *time.Time
	if text := r.URL.Query().Get("changedAt"); text != "" {
		t, err := time.Parse(time.RFC3339Nano, text)
		if err != nil {
			return nil, invalid("changedAt is what the service was read with")
		}
		seen = &t
	}
	if err := g.InTx(r.Context(), func(tx pgx.Tx) error {
		var at time.Time
		err := tx.QueryRow(r.Context(), `SELECT changed_at FROM services WHERE key = $1 FOR UPDATE`, key).Scan(&at)
		if none(err) {
			return missing("service")
		}
		if err != nil {
			return err
		}
		if seen != nil && !seen.Equal(at) {
			return conflict("CHANGED", "somebody else has changed the service since")
		}
		if _, err := tx.Exec(r.Context(), `UPDATE services SET draft = $2, changed_by = $3, changed_at = now() WHERE key = $1`, key, encode(s), r.By.Actor); err != nil {
			return err
		}
		return audit(r.Context(), tx, r.By, "service.changed", key)
	}); err != nil {
		return nil, err
	}
	return g.showService(r, key)
}

func (g *registration) enableService(r request) (any, error) {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := r.Read(&in); err != nil {
		return nil, err
	}
	key, action := r.Param("key"), "service.disabled"
	if in.Enabled {
		action = "service.enabled"
	}
	if err := g.InTx(r.Context(), func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `UPDATE services SET enabled = $2 WHERE key = $1`, key, in.Enabled)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return missing("service")
		}
		return audit(r.Context(), tx, r.By, action, key)
	}); err != nil {
		return nil, err
	}
	return g.showService(r, key)
}

func (g *registration) deleteService(r request) (any, error) {
	key := r.Param("key")
	return gone(), g.InTx(r.Context(), func(tx pgx.Tx) error {
		var id string
		err := tx.QueryRow(r.Context(), `SELECT id FROM services WHERE key = $1 FOR UPDATE`, key).Scan(&id)
		if none(err) {
			return missing("service")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `DELETE FROM applications WHERE service_id = $1 AND trial`, id); err != nil {
			return err
		}
		var used bool
		if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM applications WHERE service_id = $1)`, id).Scan(&used); err != nil {
			return err
		}
		if used {
			return conflict("USED", "it has applications: turn it off instead")
		}
		if _, err := tx.Exec(r.Context(), `DELETE FROM services WHERE id = $1`, id); err != nil {
			return err
		}
		return audit(r.Context(), tx, r.By, "service.deleted", key)
	})
}

// draftOf holds a service and gives its draft, which has to be without faults.
func (g *registration) draftOf(ctx context.Context, tx pgx.Tx, key string) (id string, s *Service, err error) {
	s = &Service{}
	err = tx.QueryRow(ctx, `SELECT id, draft FROM services WHERE key = $1 FOR UPDATE`, key).Scan(&id, s)
	if none(err) {
		return "", nil, missing("service")
	}
	if err != nil {
		return "", nil, err
	}
	faults, err := g.faults(ctx, tx, s)
	if err != nil {
		return "", nil, err
	}
	if len(faults) > 0 {
		return "", nil, problem{Status: http.StatusUnprocessableEntity, Code: "FAULTS", Message: "the service has faults", Details: faults}
	}
	return id, s, nil
}

// faults are those of the service, and what it names that is not here.
func (g *registration) faults(ctx context.Context, db querier, s *Service) ([]Fault, error) {
	all := s.check()
	if s.whole() != nil {
		return all, nil //nolint:nilerr // check says so in all
	}
	find := func(sql string, names map[string]string, message string) error {
		if len(names) == 0 {
			return nil
		}
		wanted := []string{}
		for name := range names {
			wanted = append(wanted, name)
		}
		slices.Sort(wanted)
		rows, err := db.Query(ctx, sql, wanted)
		if err != nil {
			return err
		}
		have, err := pgx.CollectRows(rows, pgx.RowTo[string])
		for _, name := range wanted {
			if !slices.Contains(have, name) {
				all = append(all, Fault{names[name], message + " " + name})
			}
		}
		return err
	}
	catalogs, entities, connections, pictures := map[string]string{}, map[string]string{}, map[string]string{}, map[string]string{}
	var elements func(list []*Element)
	elements = func(list []*Element) {
		for _, e := range list {
			if e.Catalog != "" {
				catalogs[e.Catalog] = e.ID
			}
			if e.Image != "" {
				pictures[e.Image] = e.ID
			}
			elements(e.Elements)
		}
	}
	var items func(id string, list []*Item)
	items = func(id string, list []*Item) {
		for _, i := range list {
			if i != nil {
				if i.Image != "" {
					pictures[i.Image] = id
				}
				items(id, i.Items)
			}
		}
	}
	elements(s.screenElements())
	for _, o := range s.Roles {
		elements(o.Elements)
		if o.Entity != "" {
			entities[o.Entity] = o.ID
		}
	}
	for _, x := range s.Registrations {
		if x.Entity != "" {
			entities[x.Entity] = x.ID
		}
	}
	for _, a := range s.Actions {
		for _, t := range a.Steps {
			if t != nil && t.Do == doCall && t.Connection != "" {
				connections[t.Connection] = a.ID
			}
		}
	}
	for _, t := range s.Templates {
		items(t.ID, t.Items)
	}
	for _, one := range []struct {
		sql, message string
		names        map[string]string
	}{
		{`SELECT name FROM catalogs WHERE name = ANY ($1)`, "there is no list", catalogs},
		{`SELECT id FROM institutions WHERE id = ANY ($1)`, "there is no institution", entities},
		{`SELECT name FROM connections WHERE name = ANY ($1)`, "there is no connection", connections},
		{`SELECT id::text FROM pictures WHERE id::text = ANY ($1)`, "there is no picture", pictures},
	} {
		if err := find(one.sql, one.names, one.message); err != nil {
			return nil, err
		}
	}
	return all, nil
}

func (g *registration) publishService(r request) (any, error) {
	key := r.Param("key")
	if err := g.InTx(r.Context(), func(tx pgx.Tx) error {
		id, s, err := g.draftOf(r.Context(), tx, key)
		if err != nil {
			return err
		}
		var version int
		var made string
		if err := tx.QueryRow(r.Context(), `INSERT INTO versions (service_id, version, model, published_by) SELECT $1, coalesce(max(version), 0) + 1, $2, $3 FROM versions WHERE service_id = $1 RETURNING version, id`,
			id, encode(s), r.By.Actor).Scan(&version, &made); err != nil {
			return err
		}
		for i, c := range s.Screens {
			if _, err := tx.Exec(r.Context(), `INSERT INTO eforms (version_id, part, is_role, position) VALUES ($1, $2, false, $3)`, made, c.ID, i); err != nil {
				return err
			}
		}
		for i, o := range s.Roles {
			if _, err := tx.Exec(r.Context(), `INSERT INTO eforms (version_id, part, is_role, position) VALUES ($1, $2, true, $3)`, made, o.ID, i); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(r.Context(), `UPDATE services SET enabled = true WHERE id = $1`, id); err != nil {
			return err
		}
		return audit(r.Context(), tx, r.By, "service.published", key+" "+strconv.Itoa(version))
	}); err != nil {
		return nil, err
	}
	return g.showService(r, key)
}

func (g *registration) readVersion(r request) (any, error) {
	s := &Service{}
	err := g.DB().QueryRow(r.Context(), `SELECT v.model FROM versions v JOIN services s ON s.id = v.service_id WHERE s.key = $1 AND v.version::text = $2 AND v.version > 0`, r.Param("key"), r.Param("version")).Scan(s)
	if none(err) {
		return nil, missing("version")
	}
	return s, err
}

func (g *registration) checkService(r request) (any, error) {
	s := &Service{}
	if err := r.Read(s); err != nil {
		return nil, err
	}
	all, err := g.faults(r.Context(), g.DB(), s)
	return map[string]any{"faults": nonNilFaults(all)}, err
}

func nonNilFaults(all []Fault) []Fault {
	if all == nil {
		return []Fault{}
	}
	return all
}

// ---- Trials ----

type trialKey struct{}

// asTrial has a designer do what applicants do, with an application that is
// nobody's: it is not counted, goes to no other system but "<name>-test"
// connections, and only administrators see its tasks.
func (g *registration) asTrial(h handler) handler {
	return func(r request) (any, error) {
		r.By.Person = "trial:" + r.By.Actor
		ctx := context.WithValue(r.Context(), claimsKey{}, map[string]any{})
		r.Request = r.WithContext(context.WithValue(ctx, trialKey{}, true))
		return h(r)
	}
}

func (g *registration) beginTrial(r request) (any, error) {
	var in struct {
		Claims map[string]any `json:"claims"`
	}
	if err := r.Read(&in); err != nil {
		return nil, err
	}
	var a *application
	if err := g.InTx(r.Context(), func(tx pgx.Tx) error {
		id, s, err := g.draftOf(r.Context(), tx, r.Param("key"))
		if err != nil {
			return err
		}
		var version string
		if err := tx.QueryRow(r.Context(), `INSERT INTO versions (service_id, version, model, published_by) VALUES ($1, 0, $2, $3) RETURNING id`, id, encode(s), r.By.Actor).Scan(&version); err != nil {
			return err
		}
		a, err = g.begin(r.Context(), tx, r.By, id, version, true, file{Applicant: "trial:" + r.By.Actor, Claims: in.Claims})
		return err
	}); err != nil {
		return nil, err
	}
	out, err := g.whole(r, a)
	return created(out), err
}

// preview judges answers by a definition that need not be saved.
func (g *registration) preview(r request) (any, error) {
	in, err := g.readPreview(r)
	if err != nil {
		return nil, err
	}
	form, err := g.form(r.Context(), in.Service)
	if err != nil {
		return nil, err
	}
	st := in.situation.judge()
	raw := in.Values
	return map[string]any{"form": form, "state": st, "answers": raw, "texts": in.situation.texts(st, in.Service.screenElements())}, nil
}

type previewed struct {
	Service  *Service       `json:"service"`
	Values   map[string]any `json:"values"`
	Chosen   []string       `json:"chosen"`
	Claims   map[string]any `json:"claims"`
	Template string         `json:"template"`

	situation *situation
}

func (g *registration) readPreview(r request) (*previewed, error) {
	in := &previewed{Service: &Service{}}
	if err := r.Read(in); err != nil {
		return nil, err
	}
	s := in.Service
	if s == nil || s.whole() != nil {
		return nil, invalid("service is a whole definition")
	}
	s.tidyUp()
	if s.rounds() {
		return nil, invalid("determinants use each other in a circle")
	}
	if in.Values == nil {
		in.Values = map[string]any{}
	}
	catalogs, err := g.catalogs(r.Context(), g.DB(), s)
	if err != nil {
		return nil, err
	}
	claims := map[string]any{}
	for name, v := range in.Claims {
		claims[name] = v
	}
	in.situation = &situation{service: s, catalogs: catalogs, lang: lang(r.Request), today: today(), values: in.Values, chosen: in.Chosen, claims: claims,
		application: map[string]any{"number": "2026-000001", "date": today().Format(dateLayout)}, documents: map[string]bool{}, paid: map[string]float64{}}
	return in, nil
}

// printTemplate shows a template as it would come out.
func (g *registration) printTemplate(r request) (any, error) {
	in, err := g.readPreview(r)
	if err != nil {
		return nil, err
	}
	t := in.Service.template(in.Template)
	if t == nil {
		return nil, missing("template")
	}
	c := &checker{s: in.Service, known: map[string]bool{}, ids: map[string]bool{}}
	for id := range in.Service.fields() {
		c.known[id] = true
	}
	c.items(t.ID, t.Items, 0)
	if _, known := sizes[t.Size]; !known || len(c.faults) > 0 {
		return nil, problem{Status: http.StatusUnprocessableEntity, Code: "FAULTS", Message: "the template has faults", Details: nonNilFaults(c.faults)}
	}
	certificate := g.certificate("000001", "ABCD-EFGH-JKLM-NPQR", &Result{Months: 12})
	body, err := g.paper(r.Context(), g.DB(), in.Service, t, within(in.situation.judge().sc, "certificate", certificate), lang(r.Request))
	if err != nil {
		return nil, err
	}
	return blockapi.File("application/pdf", t.ID+".pdf", body), nil
}

// ---- What services share ----

type choices struct {
	Name    string   `json:"name"`
	Title   Text     `json:"title"`
	Options []Option `json:"options"`
}

func (g *registration) listCatalogs(r request) (any, error) {
	rows, err := g.DB().Query(r.Context(), `SELECT name, title, options FROM catalogs ORDER BY name`)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[choices])
	return map[string]any{"catalogs": all}, err
}

func (g *registration) saveCatalog(r request) (any, error) {
	var c choices
	if err := r.Read(&c); err != nil {
		return nil, err
	}
	c.Name = r.Param("name")
	if !identifier.MatchString(c.Name) || len(c.Options) == 0 || len(c.Options) > 10_000 {
		return nil, invalid("a list has a name of Latin letters, digits and underscores, and 1 to 10,000 choices")
	}
	seen := map[string]bool{}
	for _, o := range c.Options {
		if o.Value == "" || len(o.Value) > 200 || seen[o.Value] {
			return nil, invalid("each choice has a value of its own")
		}
		seen[o.Value] = true
	}
	return c, g.InTx(r.Context(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `INSERT INTO catalogs (name, title, options, changed_by) VALUES ($1, $2, $3, $4)
			ON CONFLICT (name) DO UPDATE SET title = $2, options = $3, changed_by = $4, changed_at = now()`, c.Name, encode(c.Title), encode(c.Options), r.By.Actor); err != nil {
			return err
		}
		return audit(r.Context(), tx, r.By, "catalog.saved", c.Name)
	})
}

// inUse is whether a definition, published or not, names something.
func inUse(ctx context.Context, tx pgx.Tx, field, value string) error {
	var used bool
	path := `$.**.` + field + ` ? (@ == $x)`
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM services WHERE jsonb_path_exists(draft, $1::jsonpath, $2)) OR EXISTS (SELECT 1 FROM versions WHERE jsonb_path_exists(model, $1::jsonpath, $2))`,
		path, encode(map[string]string{"x": value})).Scan(&used); err != nil {
		return err
	}
	if used {
		return conflict("USED", "a service uses it")
	}
	return nil
}

func (g *registration) deleteCatalog(r request) (any, error) {
	name := r.Param("name")
	return gone(), g.InTx(r.Context(), func(tx pgx.Tx) error {
		if err := inUse(r.Context(), tx, "catalog", name); err != nil {
			return err
		}
		tag, err := tx.Exec(r.Context(), `DELETE FROM catalogs WHERE name = $1`, name)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return missing("list")
		}
		return audit(r.Context(), tx, r.By, "catalog.deleted", name)
	})
}

type institution struct {
	ID     string  `json:"id"`
	Name   Text    `json:"name"`
	Parent *string `json:"parent"`
}

func (g *registration) institutions(ctx context.Context) ([]institution, error) {
	rows, err := g.DB().Query(ctx, `SELECT id, name, parent FROM institutions ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[institution])
}

func (g *registration) institutionNames(ctx context.Context) (map[string]Text, error) {
	all, err := g.institutions(ctx)
	out := map[string]Text{}
	for _, i := range all {
		out[i.ID] = i.Name
	}
	return out, err
}

func (g *registration) listInstitutions(r request) (any, error) {
	all, err := g.institutions(r.Context())
	return map[string]any{"institutions": all}, err
}

func (g *registration) saveInstitution(r request) (any, error) {
	var i institution
	if err := r.Read(&i); err != nil {
		return nil, err
	}
	i.ID = r.Param("id")
	if !serviceKey.MatchString(i.ID) || i.Name.in() == "" {
		return nil, invalid("an institution has an id of small Latin letters, digits and hyphens, and a name")
	}
	if i.Parent != nil && *i.Parent == "" {
		i.Parent = nil
	}
	return i, g.InTx(r.Context(), func(tx pgx.Tx) error {
		if i.Parent != nil {
			// The one above it is not below it.
			var there, round bool
			if err := tx.QueryRow(r.Context(), `WITH RECURSIVE up AS (SELECT id, parent FROM institutions WHERE id = $1 UNION SELECT i.id, i.parent FROM institutions i JOIN up ON i.id = up.parent)
				SELECT EXISTS (SELECT 1 FROM up), EXISTS (SELECT 1 FROM up WHERE id = $2)`, *i.Parent, i.ID).Scan(&there, &round); err != nil {
				return err
			}
			if !there || round || *i.Parent == i.ID {
				return invalid("the institution above it is not there, or is below it")
			}
		}
		if _, err := tx.Exec(r.Context(), `INSERT INTO institutions (id, name, parent, changed_by) VALUES ($1, $2, $3, $4)
			ON CONFLICT (id) DO UPDATE SET name = $2, parent = $3, changed_by = $4, changed_at = now()`, i.ID, encode(i.Name), i.Parent, r.By.Actor); err != nil {
			return err
		}
		return audit(r.Context(), tx, r.By, "institution.saved", i.ID)
	})
}

func (g *registration) deleteInstitution(r request) (any, error) {
	id := r.Param("id")
	return gone(), g.InTx(r.Context(), func(tx pgx.Tx) error {
		if err := inUse(r.Context(), tx, "entity", id); err != nil {
			return err
		}
		var above bool
		if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM institutions WHERE parent = $1)`, id).Scan(&above); err != nil {
			return err
		}
		if above {
			return conflict("USED", "there are institutions under it")
		}
		tag, err := tx.Exec(r.Context(), `DELETE FROM institutions WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return missing("institution")
		}
		return audit(r.Context(), tx, r.By, "institution.deleted", id)
	})
}

func (g *registration) addPicture(r request) (any, error) {
	var in struct {
		Content string `json:"content"`
	}
	if err := r.Read(&in); err != nil {
		return nil, err
	}
	body, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.Content))
	kind := http.DetectContentType(body)
	if err != nil || kind != "image/png" && kind != "image/jpeg" || len(body) > 2<<20 {
		return nil, invalid("content is a PNG or JPEG picture of at most 2 MB in base64")
	}
	var id string
	err = g.DB().QueryRow(r.Context(), `INSERT INTO pictures (type, body, created_by) VALUES ($1, $2, $3) RETURNING id`, kind, body, r.By.Actor).Scan(&id)
	return created(map[string]string{"id": id}), err
}

// picture is for everybody: it is on a public form, and its id cannot be
// guessed.
func (g *registration) picture(r request) (any, error) {
	var kind string
	var body []byte
	err := g.DB().QueryRow(r.Context(), `SELECT type, body FROM pictures WHERE id::text = $1`, r.Param("id")).Scan(&kind, &body)
	if none(err) {
		return nil, missing("picture")
	}
	return blockapi.File(kind, "picture", body), err
}
