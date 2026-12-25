package main

import (
	"bytes"
	"cmp"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/xuri/excelize/v2"
)

const (
	maxImport = 10_000
	maxExport = 50_000

	kindXLSX = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
)

// column is a field as a column of a table. What is not one value is there as
// JSON.
type column struct {
	name string
	path []string
	*Field
}

func columns(view *Field) []column {
	var all []column
	order := map[string][]string{}
	_ = walk(at{}, view, false, func(a at, f *Field) error {
		if !a.listed && !f.isGroup() {
			all = append(all, column{a.name(), a.names, f})
			order[a.name()] = a.ids
		}
		return nil
	})
	// As the fields were added, and not by name.
	slices.SortFunc(all, func(x, y column) int {
		return slices.CompareFunc(order[x.name], order[y.name], func(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b)) })
	})
	return all
}

// inside is a use of a database by the block itself, for somebody who manages
// it: all of its newest version.
func (g *registries) inside(r request, tx pgx.Tx, d *database, kind string) (*use, error) {
	v := d.latest()
	if v == nil {
		return nil, conflict("NOT_PUBLISHED", "the database is not published yet")
	}
	if d.archived && writes(kind) {
		return nil, conflict("ARCHIVED", "the database is archived, and is only read")
	}
	u := &use{request: r, tx: tx, d: d, v: v, service: service{Name: kind, Kind: kind}, root: d.marked(v.Schema.root()), by: map[string]any{}, scripts: g.scripting()}
	u.view = u.root
	var err error
	u.vault, err = g.vault(d.ID, d.sealed)
	return u, err
}

type rowProblem struct {
	Row     int    `json:"row"` // as a person counts them, without the heading
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

var errUndo = errors.New("nothing is kept")

// importRecords writes the records of a file: all of them, or none when
// something is wrong with one.
func (g *registries) importRecords(r request) (any, error) {
	var body struct {
		Format  string `json:"format"`
		Content []byte `json:"content"`
		// Update changes the record that has the same primary key, instead of
		// saying that there is one.
		Update bool `json:"update"`
		DryRun bool `json:"dryRun"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	if len(body.Content) > maxFile {
		return nil, invalid("the file is larger than 10 MB")
	}
	problems := []rowProblem{}
	created, updated := 0, 0
	err := pgx.BeginFunc(r.Context(), g.DB(), func(tx pgx.Tx) error {
		d, err := g.managed(r, tx, lockShare)
		if err != nil {
			return err
		}
		u, err := g.inside(r, tx, d, "import")
		if err != nil {
			return err
		}
		rows, err := readTable(body.Format, body.Content, columns(u.view))
		if err != nil {
			return err
		}
		if len(rows) == 0 || len(rows) > maxImport {
			return invalid(fmt.Sprintf("a file has 1 to %d records", maxImport))
		}
		for i, row := range rows {
			isNew := false
			err := pgx.BeginFunc(r.Context(), tx, func(one pgx.Tx) error {
				of := *u
				of.tx = one
				var err error
				_, isNew, err = g.put(&of, row, body.Update)
				return err
			})
			var p problem
			var v errValue
			switch {
			case errors.As(err, &v):
				problems = append(problems, rowProblem{i + 1, v.Field, v.Message})
			case errors.As(err, &p):
				if list, ok := p.details.([]errValue); ok {
					for _, v := range list {
						problems = append(problems, rowProblem{i + 1, v.Field, v.Message})
					}
				} else {
					problems = append(problems, rowProblem{i + 1, "", p.message})
				}
			case err != nil:
				return err
			case isNew:
				created++
			default:
				updated++
			}
			if len(problems) >= 100 {
				break
			}
		}
		if len(problems) > 0 || body.DryRun {
			return errUndo
		}
		return g.write(r.Context(), tx, r.entry(d.ID, "import", map[string]any{"format": body.Format, "created": created, "updated": updated}))
	})
	switch {
	case len(problems) > 0 && errors.Is(err, errUndo):
		return nil, problem{status: http.StatusUnprocessableEntity, code: "ROWS", message: "nothing was imported: some of the records are not right", details: problems}
	case err != nil && !errors.Is(err, errUndo):
		return nil, err
	}
	return map[string]any{"created": created, "updated": updated, "dryRun": body.DryRun}, nil
}

// put writes a record by names. With update it changes the one that has the
// same primary key.
func (g *registries) put(u *use, content map[string]any, update bool) (s *stored, isNew bool, err error) {
	change, err := parse(u.view, content, "")
	if err != nil {
		return nil, false, err
	}
	if update {
		for _, f := range u.view.Properties {
			v := change[strconv.Itoa(f.ID)]
			if !f.PrimaryKey || isEmpty(v) {
				continue
			}
			rows, err := u.tx.Query(u.Context(), `SELECT `+recordColumns+` FROM records r JOIN uniques q ON q.record_id = r.id
				WHERE q.database_id = $1 AND q.what = $2 AND q.print = $3 FOR UPDATE OF r`, u.d.ID, strconv.Itoa(f.ID), g.uniquePrint(v))
			if err != nil {
				return nil, false, err
			}
			found, err := pgx.CollectRows(rows, scanStored)
			if err != nil {
				return nil, false, err
			}
			if len(found) == 1 {
				s, err := g.store(u, &found[0], change)
				return s, false, err
			}
		}
	}
	s, err = g.store(u, nil, change)
	return s, true, err
}

// readTable is a file's records, by names, with values of the fields' types.
func readTable(format string, content []byte, to []column) ([]map[string]any, error) {
	var table [][]string
	var used []int // the columns of a workbook that have a name
	switch format {
	case "json":
		var all []map[string]any
		return all, decode(bytes.NewReader(content), &all)
	case "csv":
		content = bytes.TrimPrefix(content, []byte("\ufeff"))
		read := csv.NewReader(bytes.NewReader(content))
		if heading, _, _ := bytes.Cut(content, []byte("\n")); bytes.Count(heading, []byte(";")) > bytes.Count(heading, []byte(",")) {
			read.Comma = ';' // as Excel writes it where a comma is for decimals
		}
		var err error
		if table, err = read.ReadAll(); err != nil {
			return nil, invalid("the file is not CSV: " + err.Error())
		}
	case "xlsx":
		book, err := excelize.OpenReader(bytes.NewReader(content), excelize.Options{RawCellValue: true, UnzipSizeLimit: 200 << 20, UnzipXMLSizeLimit: 100 << 20})
		if err != nil {
			return nil, invalid("the file is not an XLSX workbook")
		}
		defer func() { _ = book.Close() }()
		rows, err := book.Rows(book.GetSheetName(0))
		if err != nil {
			return nil, invalid("the workbook's first sheet cannot be read")
		}
		for rows.Next() && len(table) <= maxImport+1 {
			cells, err := rows.Columns()
			if err != nil {
				return nil, invalid("the workbook's first sheet cannot be read")
			}
			if len(table) == 0 {
				for i, name := range cells {
					if strings.TrimSpace(name) != "" {
						used = append(used, i)
					}
				}
			}
			// Only those: a row can say that it is 16 384 cells wide, with one in it.
			var line []string
			for _, i := range used {
				if i < len(cells) {
					line = append(line, cells[i])
				}
			}
			if table = append(table, line); len(used) > len(to)+1 {
				break // than there are fields, and a record's number: one is wrong
			}
		}
	default:
		return nil, invalid("format is json, csv or xlsx")
	}
	if len(table) == 0 {
		return nil, nil
	}
	heading := make([]*column, len(table[0]))
	for i, name := range table[0] {
		at := slices.IndexFunc(to, func(c column) bool { return c.name == strings.TrimSpace(name) })
		switch {
		case strings.TrimSpace(name) == "" || name == keyRecord:
		case at < 0:
			return nil, invalid("the column " + name + " is no field of the database")
		default:
			heading[i] = &to[at]
		}
	}
	if len(used) > len(to)+1 {
		return nil, invalid("a column is there twice")
	}
	var all []map[string]any
	for n, cells := range table[1:] {
		row := map[string]any{}
		for i, cell := range cells {
			if i >= len(heading) || heading[i] == nil || cell == "" {
				continue
			}
			v, err := heading[i].fromCell(cell)
			if err != nil {
				return nil, invalid(fmt.Sprintf("record %d, %s: %s", n+1, heading[i].name, err))
			}
			in := row
			for _, step := range heading[i].path[:len(heading[i].path)-1] {
				inside, ok := in[step].(map[string]any)
				if !ok {
					inside = map[string]any{}
					in[step] = inside
				}
				in = inside
			}
			in[heading[i].path[len(heading[i].path)-1]] = v
		}
		if len(row) > 0 {
			all = append(all, row)
		}
	}
	return all, nil
}

func (c column) fromCell(cell string) (any, error) {
	switch {
	case c.Type == "string" && c.Format != formatFile:
		// An export puts this before what a spreadsheet would run.
		if len(cell) > 1 && cell[0] == '\'' && runs(cell[1:]) {
			cell = cell[1:]
		}
		return cell, nil
	case c.Type == "number" || c.Type == "integer":
		return json.Number(strings.TrimSpace(cell)), nil
	case c.Type == "boolean":
		switch strings.ToLower(strings.TrimSpace(cell)) {
		case "true", "1":
			return true, nil
		case "false", "0":
			return false, nil
		}
		return nil, errors.New("is true or false")
	}
	var v any
	if err := decode(strings.NewReader(cell), &v); err != nil {
		return nil, errors.New("is not JSON")
	}
	return v, nil
}

// runs reports whether a spreadsheet would take a text for a formula.
func runs(s string) bool { return s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) }

// export is what a list is of, all of it, as a file.
func (g *registries) export(u *use) (any, error) {
	format := u.URL.Query().Get("format")
	if format == "" {
		format = "csv"
	}
	if !slices.Contains([]string{"csv", "xlsx", "json"}, format) {
		return nil, invalid("format is csv, xlsx or json")
	}
	a, conditions, order, err := g.searching(u)
	if err != nil {
		return nil, err
	}
	found, err := g.find(u, a, conditions, order, maxExport+1, "")
	if err != nil {
		return nil, badSearch(err)
	}
	if len(found) > maxExport {
		return nil, conflict("MANY", fmt.Sprintf("there are more than %d records: ask for them in parts", maxExport))
	}
	records := make([]map[string]any, len(found))
	ids := make([]string, len(found))
	for i, s := range found {
		if records[i], err = u.show(s); err != nil {
			return nil, err
		}
		ids[i] = s.ID
	}
	out := raw{name: u.d.Code + "-" + u.v.Version + "." + format}
	switch format {
	case "json":
		out.kind, out.body = "application/json", encode(records)
	case "csv":
		out.kind = "text/csv; charset=utf-8"
		var b bytes.Buffer
		b.WriteString("\ufeff") // Excel reads it as UTF-8 then
		err = writeCSV(&b, columns(u.view), records)
		out.body = b.Bytes()
	case "xlsx":
		out.kind = kindXLSX
		out.body, err = workbook(columns(u.view), records)
	}
	if err != nil {
		return nil, err
	}
	return out, g.wasRead(u, "export", ids, u.told(), map[string]any{"format": format, "found": len(found)})
}

func cellOf(c column, record map[string]any) any {
	var v any = record
	for _, step := range c.path {
		m, _ := v.(map[string]any)
		v = m[step]
	}
	switch v := v.(type) {
	case nil, string, bool:
		return v
	case json.Number:
		return v
	}
	return string(encode(v))
}

func writeCSV(to io.Writer, all []column, records []map[string]any) error {
	w := csv.NewWriter(to)
	line := []string{keyRecord}
	for _, c := range all {
		line = append(line, c.name)
	}
	if err := w.Write(line); err != nil {
		return err
	}
	for _, r := range records {
		line = []string{text(r[keyRecord])}
		for _, c := range all {
			v := cellOf(c, r)
			s := text(v)
			if _, is := v.(string); is && runs(s) {
				s = "'" + s
			}
			line = append(line, s)
		}
		if err := w.Write(line); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

func workbook(all []column, records []map[string]any) ([]byte, error) {
	book := excelize.NewFile()
	defer func() { _ = book.Close() }()
	w, err := book.NewStreamWriter(book.GetSheetName(0))
	if err != nil {
		return nil, err
	}
	line := []any{keyRecord}
	for _, c := range all {
		line = append(line, c.name)
	}
	if err := w.SetRow("A1", line); err != nil {
		return nil, err
	}
	for i, r := range records {
		line = []any{r[keyRecord]}
		for _, c := range all {
			v := cellOf(c, r)
			if n, ok := v.(json.Number); ok {
				// A spreadsheet has 15 digits: a longer number stays whole as text.
				if x, err := n.Float64(); err == nil && len(n) <= 15 {
					v = x
				} else {
					v = n.String()
				}
			}
			if s, ok := v.(string); ok && len(s) > excelize.TotalCellChars {
				v = strings.ToValidUTF8(s[:excelize.TotalCellChars], "")
			}
			line = append(line, v)
		}
		if err := w.SetRow("A"+strconv.Itoa(i+2), line); err != nil {
			return nil, err
		}
	}
	if err := w.Flush(); err != nil {
		return nil, err
	}
	b, err := book.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
