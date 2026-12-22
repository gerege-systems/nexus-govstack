package main

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// statistics counts a database: its records, what was done with them by day,
// how much each service is used, and the records by the values of a field.
func (g *registries) statistics(r request) (any, error) {
	d, err := g.byCode(r.Context(), g.DB(), r.param("code"), lockNone)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, missing("database")
	}
	q := r.URL.Query()
	days := 30
	if v := q.Get("days"); v != "" {
		if days, err = strconv.Atoi(v); err != nil || days < 1 || days > 366 {
			return nil, invalid("days is 1 to 366")
		}
	}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	since := today.AddDate(0, 0, 1-days)

	var live, archived, files, size int64
	if err := g.DB().QueryRow(r.Context(), `SELECT count(*) FILTER (WHERE archived_at IS NULL), count(archived_at),
			(SELECT count(*) FROM files WHERE database_id = $1), (SELECT coalesce(sum(size), 0) FROM files WHERE database_id = $1)
		FROM records WHERE database_id = $1`, d.ID).Scan(&live, &archived, &files, &size); err != nil {
		return nil, err
	}
	done, err := g.actions(r.Context(), d, since)
	if err != nil {
		return nil, err
	}
	type day struct {
		Day     string           `json:"day"`
		Actions map[string]int64 `json:"actions"`
	}
	series := make([]day, days)
	for i := range series {
		name := since.AddDate(0, 0, i).Format(time.DateOnly)
		series[i] = day{name, done[name]}
		if series[i].Actions == nil {
			series[i].Actions = map[string]int64{}
		}
	}

	type used struct {
		Service string `json:"service"`
		Calls   int64  `json:"calls"`
		Refused int64  `json:"refused"`
	}
	rows, err := g.DB().Query(r.Context(), `SELECT service, sum(calls)::bigint, sum(refused)::bigint FROM usage WHERE database_id = $1 AND day >= $2 GROUP BY service ORDER BY 2 DESC, 1`, d.ID, since)
	if err != nil {
		return nil, err
	}
	services, err := pgx.CollectRows(rows, pgx.RowToStructByPos[used])
	if err != nil {
		return nil, err
	}
	out := map[string]any{"records": live, "archived": archived, "files": files, "fileBytes": size, "days": series, "services": services, "groupable": groupable(d)}
	if by := q.Get("groupBy"); by != "" {
		if out["groups"], err = g.groups(r, d, by); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// canGroup reports whether records are counted by a field: one that says
// nothing of a person, as a group of one would tell it.
func canGroup(p placed) bool {
	return p.single() && !p.listed && !p.Secret && !p.PersonalData && !p.PersonalDataID && p.Format != formatFile
}

func groupable(d *database) []string {
	out := []string{}
	for p := range valuesOf(d.fields) {
		if canGroup(p) {
			out = append(out, p.name())
		}
	}
	slices.Sort(out)
	return out
}

type group struct {
	Value string `json:"value"`
	Count int64  `json:"count"`
}

func (g *registries) groups(r request, d *database, by string) ([]group, error) {
	for p := range valuesOf(d.fields) {
		if p.name() != strings.TrimPrefix(by, "/") || !canGroup(p) {
			continue
		}
		cut := 100_000
		switch r.URL.Query().Get("period") {
		case "":
		case "year":
			cut = 4
		case "month":
			cut = 7
		default:
			return nil, invalid("period is year or month, of a field that is a date")
		}
		rows, err := g.DB().Query(r.Context(), `SELECT left(coalesce(data #>> $2::text[], ''), $3), count(*) FROM records WHERE database_id = $1 AND archived_at IS NULL
			GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 100`, d.ID, p.ids, cut)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[group])
	}
	return nil, invalid(by + " is not one of " + strings.Join(groupable(d), ", "))
}
