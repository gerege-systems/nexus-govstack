package main

import (
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// linked are the values of a link: one, or as many as a list has.
func linked(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	if isEmpty(v) {
		return nil
	}
	return []any{v}
}

// checkLinks checks that what a record now links to is there, and holds it
// until the record is written.
func (g *registries) checkLinks(u *use, before, after doc) error {
	for p := range valuesOf(u.v.Schema.byID()) {
		if p.Link == nil || p.Link.OnDelete == orphan {
			continue
		}
		now := value(after, p.ids)
		if same(value(before, p.ids), now) {
			continue
		}
		to := u.d
		if !strings.EqualFold(p.Link.Database, u.d.Code) {
			var err error
			if to, err = g.byCode(u.Context(), u.tx, p.Link.Database, lockNone); err != nil {
				return err
			}
		}
		var f *Field
		if to != nil && to.latest() != nil {
			_, f = to.latest().Schema.find(p.Link.Field)
		}
		if f == nil {
			return conflict("NO_LINK", p.name()+": "+p.Link.Database+" has no "+p.Link.Field+" any more")
		}
		for _, v := range linked(now) {
			tag, err := u.tx.Exec(u.Context(), `SELECT FROM records r JOIN uniques q ON q.record_id = r.id
				WHERE q.database_id = $1 AND q.what = $2 AND q.print = $3 FOR SHARE OF r`, to.ID, strconv.Itoa(f.ID), g.uniquePrint(v))
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return wrong(p.name(), "%s has no %s %s", p.Link.Database, p.Link.Field, text(v))
			}
		}
	}
	return nil
}

// pointing are the fields of other databases, or this one, that link to a
// field of this one.
type pointing struct {
	from *database
	by   placed
	to   at
}

func (g *registries) pointingAt(u *use) ([]pointing, error) {
	rows, err := u.tx.Query(u.Context(), `SELECT v.database_id FROM versions v JOIN databases d ON d.id = v.database_id
		WHERE d.deleted_at IS NULL AND EXISTS (SELECT FROM jsonb_path_query(v.schema, '$.**.link.database') l WHERE lower(l #>> '{}') = lower($1))
		GROUP BY v.database_id ORDER BY v.database_id`, u.d.Code)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	var all []pointing
	for _, id := range ids {
		from, err := g.load(u.Context(), u.tx, "id", id, lockNone)
		if err != nil {
			return nil, err
		}
		if from == nil || from.latest() == nil || u.d.latest() == nil {
			continue
		}
		for p := range valuesOf(from.latest().Schema.byID()) {
			if p.Link == nil || p.Link.OnDelete == orphan || !strings.EqualFold(p.Link.Database, u.d.Code) {
				continue
			}
			if to, f := u.d.latest().Schema.find(p.Link.Field); f != nil {
				all = append(all, pointing{from, p, to})
			}
		}
	}
	return all, nil
}

// stillLinked refuses a change of a value that other records link to.
func (g *registries) stillLinked(u *use, id string, before, after doc) error {
	all, err := g.pointingAt(u)
	if err != nil {
		return err
	}
	for _, p := range all {
		was := value(before, p.to.ids)
		if isEmpty(was) || same(was, value(after, p.to.ids)) {
			continue
		}
		found, err := g.linkedFrom(u, p, was, 2)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(found, func(s stored) bool { return s.ID != id }) {
			return conflict("LINKED", p.to.name()+" cannot change: records of "+p.from.Code+" link to it")
		}
	}
	return nil
}

func (g *registries) linkedFrom(u *use, p pointing, v any, limit int) ([]stored, error) {
	if p.by.Type == "array" {
		v = []any{v}
	}
	want := doc{}
	put(want, p.by.ids, v)
	rows, err := u.tx.Query(u.Context(), `SELECT `+recordColumns+` FROM records r WHERE r.database_id = $1 AND r.data @> $2::jsonb ORDER BY r.seq LIMIT $3 FOR UPDATE`,
		p.from.ID, string(encode(want)), limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanStored)
}

// unlink does with the records that link to one what their links say, before it
// is deleted.
func (g *registries) unlink(u *use, id string, plain doc, depth int) error {
	all, err := g.pointingAt(u)
	if err != nil {
		return err
	}
	for _, p := range all {
		v := value(plain, p.to.ids)
		if isEmpty(v) {
			continue
		}
		found, err := g.linkedFrom(u, p, v, maxEntries+1)
		if err != nil {
			return err
		}
		for _, s := range found {
			if s.ID == id {
				continue
			}
			if p.by.Link.OnDelete != cascade {
				return conflict("LINKED", "records of "+p.from.Code+" link to this one")
			}
			if depth >= maxCascade || len(found) > maxEntries {
				return conflict("LINKED", "too many records would be deleted with this one")
			}
			// It may be gone already, by another way.
			var there bool
			if err := u.tx.QueryRow(u.Context(), `SELECT EXISTS (SELECT FROM records WHERE id = $1)`, s.ID).Scan(&there); err != nil {
				return err
			}
			if !there {
				continue
			}
			other := *u
			other.d = p.from
			if other.vault, err = g.vault(p.from.ID, p.from.sealed); err != nil {
				return err
			}
			if err := g.remove(&other, s, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}
