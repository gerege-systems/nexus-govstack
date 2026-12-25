package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Relation makes the records of a database lines between records of two others,
// or of one: who owns which vehicle, which company holds what share of which.
// Its other fields are what is said of each line. So a relation has versions,
// rights, a log and everything else that a database has.
type Relation struct {
	From string `json:"from"` // a field with a link
	To   string `json:"to"`
}

func (e *Relation) check(s *Schema) error {
	if e == nil {
		return nil
	}
	all := s.byID()
	ids := [2]int{}
	for i, name := range []string{e.From, e.To} {
		_, f := s.find(name)
		if f == nil {
			return fmt.Errorf("relation: there is no field %q", name)
		}
		p := all[f.ID]
		if p.Link == nil || p.Link.OnDelete == orphan || p.listed || !p.single() || !p.required {
			return fmt.Errorf("relation: %s is not a required field with one value and a link that is held", name)
		}
		ids[i] = f.ID
	}
	if ids[0] == ids[1] {
		return errors.New("relation: from and to are two fields")
	}
	return nil
}

const (
	maxDepthRelated = 5
	maxLines        = 500
)

// relatedNode is a record that lines lead to, as far as the caller may read it.
type relatedNode struct {
	Database string         `json:"database"`
	Record   string         `json:"record"`
	Distance int            `json:"distance"` // how many lines away
	Content  map[string]any `json:"content"`
}

// relatedEnd is one end of a line. Record is there when the caller may read it.
type relatedEnd struct {
	Database string `json:"database"`
	Field    string `json:"field"`
	Value    any    `json:"value"`
	Record   string `json:"record,omitempty"`
}

type relatedLine struct {
	Database string         `json:"database"`
	Record   string         `json:"record"`
	From     relatedEnd     `json:"from"`
	To       relatedEnd     `json:"to"`
	Content  map[string]any `json:"content"`
}

// way is a relation seen from a database that one of its ends is in.
type way struct {
	lines    *use // the database that has them
	near     placed
	nearKey  placed // the field of this database that near links to
	far      placed
	outgoing bool
}

// walker follows lines from record to record, with what one caller may see.
type walker struct {
	*registries
	from *use
	only string
	uses map[string]*use // by code and service; nil for what is not theirs
	ways map[int64][]way
	read map[*use][]string // what was shown, for the log
	told []*use
}

// related answers the records that a record is related to, and how: also those
// that they are related to in turn, up to a depth.
func (g *registries) related(u *use) (any, error) {
	q := u.URL.Query()
	depth := 1
	if v := q.Get("depth"); v != "" {
		var err error
		if depth, err = strconv.Atoi(v); err != nil || depth < 1 || depth > maxDepthRelated {
			return nil, invalid(fmt.Sprintf("depth is 1 to %d", maxDepthRelated))
		}
	}
	first, err := g.byKey(u, "")
	if err != nil {
		return nil, err
	}
	shown, err := u.show(*first)
	if err != nil {
		return nil, err
	}
	w := &walker{registries: g, from: u, only: strings.ToLower(q.Get("relation")), uses: map[string]*use{}, ways: map[int64][]way{}, read: map[*use][]string{}}
	w.shows(u, first.ID)

	type stop struct {
		u *use
		s stored
	}
	nodes := []relatedNode{{u.d.Code, first.ID, 0, shown}}
	lines := []relatedLine{}
	place := map[string]bool{first.ID: true}
	drawn := map[string]bool{}
	more := false
	for at, now := 1, []stop{{u, *first}}; at <= depth && len(now) > 0 && !more; at++ {
		var next []stop
		for _, here := range now {
			ways, err := w.waysFrom(here.u)
			if err != nil {
				return nil, err
			}
			for _, by := range ways {
				key := value(here.s.Data, by.nearKey.ids)
				if isEmpty(key) || isSealed(key) || more {
					continue
				}
				found, err := w.linesAt(by, key, maxLines-len(lines)+1)
				if err != nil {
					return nil, err
				}
				for _, s := range found {
					if drawn[s.ID] {
						continue
					}
					if len(lines) == maxLines {
						more = true
						break
					}
					drawn[s.ID] = true
					content, err := by.lines.show(s)
					if err != nil {
						return nil, err
					}
					w.shows(by.lines, s.ID)
					near := relatedEnd{here.u.d.Code, by.near.Link.Field, key, here.s.ID}
					end := relatedEnd{Database: by.far.Link.Database, Field: by.far.Link.Field, Value: value(s.Data, by.far.ids)}
					there, other, err := w.at(by.far.Link, end.Value)
					if err != nil {
						return nil, err
					}
					if other != nil {
						end.Database, end.Record = there.d.Code, other.ID
						if !place[other.ID] {
							place[other.ID] = true
							content, err := there.show(*other)
							if err != nil {
								return nil, err
							}
							w.shows(there, other.ID)
							nodes = append(nodes, relatedNode{there.d.Code, other.ID, at, content})
							next = append(next, stop{there, *other})
						}
					}
					line := relatedLine{by.lines.d.Code, s.ID, near, end, content}
					if !by.outgoing {
						line.From, line.To = end, near
					}
					lines = append(lines, line)
				}
			}
		}
		now = next
	}
	for _, one := range w.told {
		if err := g.wasRead(one, "read", w.read[one], one.told(), nil); err != nil {
			return nil, err
		}
	}
	return map[string]any{"records": nodes, "lines": lines, "more": more}, nil
}

func (w *walker) shows(u *use, record string) {
	if _, there := w.read[u]; !there {
		w.told = append(w.told, u)
	}
	w.read[u] = append(w.read[u], record)
}

// of is the use of another database by the same caller, nil when it is not
// theirs: that there is such a relation is then not told either.
func (w *walker) of(code, name string) (*use, error) {
	key := strings.ToLower(code) + " " + name
	if u, there := w.uses[key]; there {
		return u, nil
	}
	w.uses[key] = nil
	d, err := w.byCode(w.from.Context(), w.from.tx, code, lockNone)
	if err != nil || d == nil || d.latest() == nil {
		return nil, err
	}
	r := w.from.request
	u, err := w.usingOf(r, w.from.tx, d, name, "latest")
	var p problem
	var needed needsConsent
	switch {
	case errors.As(err, &p), errors.As(err, &needed):
		return nil, nil
	case err != nil:
		return nil, err
	}
	u.service.Name, u.open = w.from.service.Name, false
	w.uses[key] = u
	return u, nil
}

// inFull is a field that a use shows whole.
func inFull(u *use, id int) bool {
	p, there := (&Schema{Properties: u.view.Properties}).byID()[id]
	return there && !p.masked && !p.Secret
}

// waysFrom are the relations that a database's records can be in.
func (w *walker) waysFrom(u *use) ([]way, error) {
	if all, there := w.ways[u.d.ID]; there {
		return all, nil
	}
	rows, err := w.from.tx.Query(w.from.Context(), `SELECT DISTINCT d.code FROM versions v JOIN databases d ON d.id = v.database_id
		WHERE d.deleted_at IS NULL AND v.schema ? 'relation' AND EXISTS (SELECT FROM jsonb_path_query(v.schema, '$.**.link.database') l WHERE lower(l #>> '{}') = lower($1)) ORDER BY d.code`, u.d.Code)
	if err != nil {
		return nil, err
	}
	codes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	all := []way{}
	for _, code := range codes {
		if w.only != "" && w.only != strings.ToLower(code) {
			continue
		}
		lines, err := w.of(code, "data-list")
		if err != nil {
			return nil, err
		}
		if lines == nil || lines.v.Schema.Relation == nil {
			continue
		}
		s := lines.v.Schema
		fields := s.byID()
		_, from := s.find(s.Relation.From)
		_, to := s.find(s.Relation.To)
		if !inFull(lines, from.ID) || !inFull(lines, to.ID) {
			continue
		}
		for _, one := range []way{{near: fields[from.ID], far: fields[to.ID], outgoing: true}, {near: fields[to.ID], far: fields[from.ID]}} {
			if !strings.EqualFold(one.near.Link.Database, u.d.Code) || u.d.latest() == nil {
				continue
			}
			at, key := u.d.latest().Schema.find(one.near.Link.Field)
			if key == nil || !inFull(u, key.ID) {
				continue
			}
			one.lines, one.nearKey = lines, placed{at: at, Field: key}
			all = append(all, one)
		}
	}
	w.ways[u.d.ID] = all
	return all, nil
}

func (w *walker) linesAt(by way, key any, limit int) ([]stored, error) {
	var a args
	want := doc{}
	put(want, by.near.ids, key)
	conditions := append(by.lines.where(&a), live, `r.data @> `+a.add(string(encode(want)))+`::jsonb`)
	return w.find(by.lines, a, conditions, "", limit, "")
}

// at is the record that a link leads to, nil when the caller may not read it.
func (w *walker) at(link *Link, v any) (*use, *stored, error) {
	u, err := w.of(link.Database, "data-read")
	if err != nil || u == nil || isEmpty(v) {
		return nil, nil, err
	}
	_, f := u.v.Schema.find(link.Field)
	if f == nil || !inFull(u, f.ID) { // the line would tell the value that is masked there
		return nil, nil, nil
	}
	var a args
	conditions := append(u.where(&a), live, `r.id = (SELECT record_id FROM uniques WHERE database_id = `+a.add(u.d.ID)+` AND what = `+a.add(strconv.Itoa(f.ID))+` AND print = `+a.add(w.uniquePrint(v))+`)`)
	found, err := w.find(u, a, conditions, "", 1, "")
	if err != nil || len(found) == 0 {
		return nil, nil, err
	}
	return u, &found[0], nil
}

// sameRelation reports whether two versions draw the same lines.
func sameRelation(a, b *Schema) bool {
	ends := func(s *Schema) []int {
		if s.Relation == nil {
			return nil
		}
		_, from := s.find(s.Relation.From)
		_, to := s.find(s.Relation.To)
		return []int{from.ID, to.ID}
	}
	return slices.Equal(ends(a), ends(b))
}
