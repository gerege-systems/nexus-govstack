package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Rights are given to systems, to everybody who signed in, and to people and
// groups that are known here by name: an identity management system provisions
// those by SCIM (blockapi). A person at another system has them only as far as
// that system was given a grant for its staff.

const (
	prefixClient = "client:"
	prefixPerson = "person:"
	prefixGroup  = "group:"
	prefixStaff  = "staff:"
)

// membership is a group that somebody is in.
type membership struct{ ID, Name string }

// known is somebody who was provisioned here.
type known struct {
	id     string
	groups []membership
}

func (k *known) subjects() []string {
	if k == nil {
		return nil
	}
	out := []string{prefixPerson + k.id}
	for _, m := range k.groups {
		out = append(out, prefixGroup+m.ID)
	}
	return out
}

// The names by which people are found.
const (
	byUserName   = "user_name"
	byExternalID = "external_id"
)

// someone is the active person with a name, nil when there is none.
func (g *registries) someone(ctx context.Context, db querier, by, name string) (*known, error) {
	if name = strings.TrimSpace(name); name == "" {
		return nil, nil
	}
	rows, err := db.Query(ctx, `SELECT p.id::text, coalesce(g.id::text, ''), coalesce(g.name, '') FROM people p
		LEFT JOIN members m ON m.person_id = p.id LEFT JOIN groups g ON g.id = m.group_id
		WHERE lower(p.`+by+`) = lower($1) AND p.active ORDER BY p.id, g.name`, name)
	if err != nil {
		return nil, err
	}
	var found *known
	var id string
	var in membership
	several := false
	_, err = pgx.ForEachRow(rows, []any{&id, &in.ID, &in.Name}, func() error {
		if found == nil {
			found = &known{id: id}
		}
		several = several || found.id != id
		if in.ID != "" {
			found.groups = append(found.groups, in)
		}
		return nil
	})
	if several { // external ids are not unique: nobody is taken for another
		return nil, err
	}
	return found, err
}

// Roles.

type role struct {
	Code        string    `json:"code"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Services    []string  `json:"services"`
	Personal    string    `json:"personal"` // show, mask or hide
	Used        int64     `json:"grants"`   // how many there are with it
	ChangedBy   string    `json:"changedBy"`
	ChangedAt   time.Time `json:"changedAt"`
}

const (
	personalShow = "show"
	personalMask = "mask"
	personalHide = "hide"
)

var roleCode = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

func (g *registries) listRoles(r request) (any, error) {
	rows, err := g.DB().Query(r.Context(), `SELECT code, name, description, services, personal, (SELECT count(*) FROM grants g WHERE g.role = r.code), changed_by, changed_at FROM roles r ORDER BY name, code`)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[role])
	return map[string]any{"roles": all}, err
}

// mayRule reports whether the caller may change what holds for every database:
// an administrator, or a system that manages all databases that use the role.
func (g *registries) mayRule(r request, tx pgx.Tx, code string) error {
	if r.admin {
		return nil
	}
	var others bool
	if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT FROM grants g JOIN databases d ON d.id = g.database_id WHERE g.role = $1 AND d.deleted_at IS NULL
		AND NOT EXISTS (SELECT FROM grants mine WHERE mine.database_id = g.database_id AND mine.subject = $2 AND $3 = ANY (mine.services)))`, code, r.subject, serviceManage).Scan(&others); err != nil {
		return err
	}
	if others {
		return forbidden("the role is used in a database that you do not manage")
	}
	return nil
}

func (g *registries) saveRole(r request) (any, error) {
	code := r.param("role")
	var body struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Services    []string `json:"services"`
		Personal    string   `json:"personal"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	if body.Personal == "" {
		body.Personal = personalShow
	}
	switch {
	case !roleCode.MatchString(code):
		return nil, invalid("a role's code is lower-case Latin letters, digits and hyphens")
	case strings.TrimSpace(body.Name) == "" || len(body.Name) > 300 || len(body.Description) > 2000:
		return nil, invalid("a role has a name of at most 300 characters, and a description of at most 2000")
	case len(body.Services) == 0:
		return nil, invalid("services says which may be used")
	case !slices.Contains([]string{personalShow, personalMask, personalHide}, body.Personal):
		return nil, invalid("personal is show, mask or hide")
	}
	for _, name := range body.Services {
		// It is for databases that are not there yet, so only for what all have.
		if kind, ok := strings.CutPrefix(name, "data-"); !ok || !slices.Contains(kinds, kind) {
			return nil, invalid("a role names services that every database has: data-" + strings.Join(kinds, ", data-"))
		}
	}
	err := pgx.BeginFunc(r.Context(), g.DB(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `SELECT FROM roles WHERE code = $1 FOR UPDATE`, code); err != nil {
			return err
		}
		if err := g.mayRule(r, tx, code); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `INSERT INTO roles (code, name, description, services, personal, changed_by) VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (code) DO UPDATE SET name = $2, description = $3, services = $4, personal = $5, changed_by = $6, changed_at = now()`,
			code, strings.TrimSpace(body.Name), body.Description, body.Services, body.Personal, r.name); err != nil {
			return err
		}
		return g.write(r.Context(), tx, r.entry(0, "role.save", map[string]any{"role": code, "services": body.Services, "personal": body.Personal}))
	})
	if err != nil {
		return nil, err
	}
	return g.listRoles(r)
}

func (g *registries) deleteRole(r request) (any, error) {
	code := r.param("role")
	err := pgx.BeginFunc(r.Context(), g.DB(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `SELECT FROM roles WHERE code = $1 FOR UPDATE`, code); err != nil {
			return err
		}
		var used bool
		if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT FROM grants WHERE role = $1)`, code).Scan(&used); err != nil {
			return err
		}
		if used {
			return conflict("IN_USE", "there are grants with this role")
		}
		tag, err := tx.Exec(r.Context(), `DELETE FROM roles WHERE code = $1`, code)
		if err == nil && tag.RowsAffected() == 0 {
			err = missing("role")
		}
		if err != nil {
			return err
		}
		return g.write(r.Context(), tx, r.entry(0, "role.delete", map[string]any{"role": code}))
	})
	return status{code: http.StatusNoContent}, err
}

// minimized is a view without the fields that say something of a person, or
// with only their ends.
func minimized(group *Field, personal string) *Field {
	if personal == personalShow || personal == "" {
		return group
	}
	out := *group
	out.Properties = map[string]*Field{}
	for name, f := range group.Properties {
		one := *f
		switch {
		case f.PersonalData || f.PersonalDataID:
			if personal == personalHide {
				continue
			}
			one = *f.hidden()
		case f.isGroup():
			if one = *minimized(f, personal); len(one.Properties) == 0 {
				continue
			}
		case f.Items != nil && f.Items.isGroup():
			if one.Items = minimized(f.Items, personal); len(one.Items.Properties) == 0 {
				continue
			}
			one.partial = f.partial || shows(one.Items) < shows(f.Items)
		}
		out.Properties[name] = &one
	}
	return &out
}

// Mandates.

type mandate struct {
	ID        string     `json:"id"`
	Holder    string     `json:"holder"` // who acts
	Person    string     `json:"person"` // for whom
	Kind      string     `json:"kind"`
	Basis     string     `json:"basis"`
	Services  []string   `json:"services"`
	Until     *time.Time `json:"until"`
	CreatedBy string     `json:"createdBy"`
	CreatedAt time.Time  `json:"createdAt"`
}

type pair struct {
	Holder string `json:"holder"`
	Person string `json:"person"`
}

func mandateAbout(id string) string { return "mandate:" + id }

func (g *registries) listMandates(r request) (any, error) {
	d, err := g.managed(r, g.DB(), lockNone)
	if err != nil {
		return nil, err
	}
	rows, err := g.DB().Query(r.Context(), `SELECT id::text, sealed, kind, basis, services, until, created_by, created_at FROM mandates WHERE database_id = $1 ORDER BY created_at DESC, id LIMIT 1000`, d.ID)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (mandate, error) {
		var m mandate
		var sealed []byte
		if err := row.Scan(&m.ID, &sealed, &m.Kind, &m.Basis, &m.Services, &m.Until, &m.CreatedBy, &m.CreatedAt); err != nil {
			return m, err
		}
		plain, err := g.Open(sealed, mandateAbout(m.ID))
		if err != nil {
			return m, err
		}
		var who pair
		err = json.Unmarshal(plain, &who)
		m.Holder, m.Person = who.Holder, who.Person
		return m, err
	})
	return map[string]any{"mandates": all}, err
}

func (g *registries) addMandate(r request) (any, error) {
	var body struct {
		pair
		Kind     string     `json:"kind"`
		Basis    string     `json:"basis"`
		Services []string   `json:"services"`
		Until    *time.Time `json:"until"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	body.Holder, body.Person, body.Basis = strings.TrimSpace(body.Holder), strings.TrimSpace(body.Person), strings.TrimSpace(body.Basis)
	switch {
	case body.Holder == "" || body.Person == "" || len(body.Holder) > 200 || len(body.Person) > 200:
		return nil, invalid("holder is the number of who acts, and person of whom they act for")
	case strings.EqualFold(body.Holder, body.Person):
		return nil, invalid("nobody needs a mandate for themselves")
	case !slices.Contains([]string{"guardian", "parent", "representative"}, body.Kind):
		return nil, invalid("kind is guardian, parent or representative")
	case body.Basis == "" || len(body.Basis) > 400:
		return nil, invalid("basis says by what right: a court's decision, a power of attorney; at most 400 bytes")
	case body.Until != nil && !body.Until.After(time.Now()):
		return nil, invalid("until is over already")
	case body.Services != nil && len(body.Services) == 0:
		return nil, invalid("services says which may be used; leave it out for all that people may use")
	}
	id := uuid.NewString()
	err := g.change(r, "mandate.add", map[string]any{"mandate": id, "kind": body.Kind}, func(tx pgx.Tx, d *database) error {
		all, err := g.services(r, tx, d.ID)
		if err != nil {
			return err
		}
		for _, name := range body.Services {
			if s, ok := all[name]; !ok || s.Deleted {
				return invalid("there is no service " + name)
			}
		}
		if _, err = tx.Exec(r.Context(), `INSERT INTO mandates (id, database_id, holder_print, person_print, sealed, kind, basis, services, until, created_by) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
			id, d.ID, g.ownerPrint(body.Holder), g.ownerPrint(body.Person), g.Seal(encode(body.pair), mandateAbout(id)), body.Kind, body.Basis, body.Services, body.Until, r.name); err != nil {
			return err
		}
		// The person finds it among what was done with their data.
		e := r.entry(d.ID, "mandate", map[string]any{"mandate": id})
		e.owners = [][]byte{g.ownerPrint(body.Person)}
		return g.write(r.Context(), tx, e)
	})
	if err != nil {
		return nil, err
	}
	return status{http.StatusCreated, map[string]any{"id": id}}, nil
}

func (g *registries) deleteMandate(r request) (any, error) {
	id := r.param("id")
	err := g.change(r, "mandate.delete", map[string]any{"mandate": id}, func(tx pgx.Tx, d *database) error {
		tag, err := tx.Exec(r.Context(), `DELETE FROM mandates WHERE id::text = $1 AND database_id = $2`, id, d.ID)
		if err == nil && tag.RowsAffected() == 0 {
			err = missing("mandate")
		}
		return err
	})
	return status{code: http.StatusNoContent}, err
}

// actsFor finds the mandate by which the person who is there uses a service for
// another, and notes it as the reason.
func (g *registries) actsFor(u *use, service string) error {
	var id, kind, basis string
	err := u.tx.QueryRow(u.Context(), `SELECT id::text, kind, basis FROM mandates WHERE database_id = $1 AND holder_print = $2 AND person_print = $3
		AND (until IS NULL OR until > now()) AND (services IS NULL OR $4 = ANY (services)) ORDER BY created_at DESC LIMIT 1`,
		u.d.ID, g.ownerPrint(u.person), g.ownerPrint(u.about), service).Scan(&id, &kind, &basis)
	if errors.Is(err, pgx.ErrNoRows) {
		return problem{status: http.StatusForbidden, code: "NO_MANDATE", message: "there is no mandate to act for this person"}
	}
	if err != nil {
		return err
	}
	u.by["mandate"] = id
	if u.basis == "" {
		u.basis = kind + ": " + basis
	}
	return nil
}
