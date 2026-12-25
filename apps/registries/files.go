package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

const maxFile = 10 << 20

func fileAbout(id int64) string { return "file:" + strconv.FormatInt(id, 10) }

// sender is who a file belongs to until a record has it: the system, or the
// person who is there with it, by their own token or as one of its staff.
func (g *registries) sender(u *use) string {
	switch {
	case u.person != "":
		return u.actor + "/" + hex.EncodeToString(g.ownerPrint(u.person))
	case u.staff:
		return u.actor + "/" + hex.EncodeToString(g.ownerPrint(prefixStaff+strings.ToLower(u.reader)))
	}
	return u.actor
}

// upload keeps a file until a record has it. It belongs to whoever sent it
// until then.
func (g *registries) upload(u *use) (any, error) {
	var body struct {
		Name    string `json:"name"`
		Type    string `json:"type"`
		Content []byte `json:"content"`
	}
	if err := u.read(&body); err != nil {
		return nil, err
	}
	kind, _, err := mime.ParseMediaType(body.Type)
	switch {
	case body.Name == "" || len(body.Name) > 255 || !utf8.ValidString(body.Name) || strings.ContainsAny(body.Name, "/\\\r\n\x00"):
		return nil, invalid("name is the file's name, without folders")
	case err != nil:
		return nil, invalid("type is the file's media type, like application/pdf")
	case len(body.Content) == 0 || len(body.Content) > maxFile:
		return nil, invalid("content is the file in base64, of at most 10 MB")
	}
	// Its number is part of how it is sealed, so it comes first.
	var id int64
	if err := u.tx.QueryRow(u.Context(), `INSERT INTO files (database_id, name, type, size, sealed, created_by) VALUES ($1, $2, $3, $4, '', $5) RETURNING id`,
		u.d.ID, body.Name, kind, len(body.Content), g.sender(u)).Scan(&id); err != nil {
		return nil, err
	}
	if _, err := u.tx.Exec(u.Context(), `UPDATE files SET sealed = $2 WHERE id = $1`, id, g.Seal(body.Content, fileAbout(id))); err != nil {
		return nil, err
	}
	return status{http.StatusCreated, map[string]any{keyFile: id, "originalName": body.Name, "type": kind, "size": len(body.Content)}}, nil
}

// eachFile replaces every file of a record by what fn makes of it.
func eachFile(group *Field, record doc, fn func(f *Field, file doc) (any, error)) error {
	one := func(f *Field, v any) (any, error) {
		m, ok := v.(doc)
		switch {
		case ok && f.Format == formatFile && !isSealed(v):
			return fn(f, m)
		case ok && f.isGroup():
			m = clone(m)
			return m, eachFile(f, m, fn)
		}
		return v, nil
	}
	for key, f := range group.Properties {
		v, there := record[key]
		if !there {
			continue
		}
		var err error
		if l, ok := v.([]any); ok && f.Items != nil {
			l = slices.Clone(l)
			for i := range l {
				if l[i], err = one(f.Items, l[i]); err != nil {
					return err
				}
			}
			record[key] = l
			continue
		}
		if record[key], err = one(f, v); err != nil {
			return err
		}
	}
	return nil
}

func fileID(file doc) int64 {
	n, _ := file[keyFile].(json.Number)
	id, _ := n.Int64()
	return id
}

// attach checks that the files of a record are its own, or that its writer has
// just sent them, and notes what they are.
func (g *registries) attach(u *use, record string, after doc) error {
	return eachFile(u.d.stored, after, func(f *Field, file doc) (any, error) {
		id := fileID(file)
		var name, kind string
		var size int64
		// A system can also write what a person sent by it.
		err := u.tx.QueryRow(u.Context(), `SELECT name, type, size FROM files WHERE id = $1 AND database_id = $2
			AND (record_id::text = $3 OR record_id IS NULL AND (created_by = $4 OR starts_with(created_by, $4 || '/')))`,
			id, u.d.ID, record, g.sender(u)).Scan(&name, &kind, &size)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, invalid("there is no file " + strconv.FormatInt(id, 10) + " that you sent for this record")
		}
		if err != nil {
			return nil, err
		}
		if len(f.Accept) > 0 && !slices.Contains(f.Accept, kind) {
			return nil, invalid(name + ": the field takes " + strings.Join(f.Accept, ", "))
		}
		return doc{keyFile: json.Number(strconv.FormatInt(id, 10)), "originalName": name, "type": kind, "size": json.Number(strconv.FormatInt(size, 10))}, nil
	})
}

// keepFiles gives a record its files, and deletes those that it had and has no
// more.
func (g *registries) keepFiles(u *use, record string, after doc) error {
	ids := []int64{}
	if err := eachFile(u.d.stored, after, func(_ *Field, file doc) (any, error) {
		ids = append(ids, fileID(file))
		return file, nil
	}); err != nil {
		return err
	}
	if len(ids) > 0 {
		tag, err := u.tx.Exec(u.Context(), `UPDATE files SET record_id = $1 WHERE id = ANY ($2) AND (record_id IS NULL OR record_id = $1)`, record, ids)
		if err != nil {
			return err
		}
		slices.Sort(ids)
		if int(tag.RowsAffected()) != len(slices.Compact(ids)) {
			return conflict("FILE_TAKEN", "another record was given the file at the same time")
		}
	}
	_, err := u.tx.Exec(u.Context(), `DELETE FROM files WHERE record_id = $1 AND NOT id = ANY ($2)`, record, ids)
	return err
}

// download is a file of a record that the caller sees, in a field they see.
func (g *registries) download(u *use) (any, error) {
	id, err := number(u.param("file"))
	if err != nil {
		return nil, err
	}
	var a args
	conditions := append(u.where(&a), `r.id = (SELECT record_id FROM files WHERE id = `+a.add(id)+`)`)
	found, err := g.find(u, a, conditions, "", 1, "")
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, missing("file")
	}
	field := 0
	if err := eachFile(visible(u.view), clone(found[0].Data), func(f *Field, file doc) (any, error) {
		if fileID(file) == id {
			field = f.ID
		}
		return file, nil
	}); err != nil {
		return nil, err
	}
	if field == 0 {
		return nil, missing("file")
	}
	var out raw
	var sealed []byte
	if err := u.tx.QueryRow(u.Context(), `SELECT name, type, sealed FROM files WHERE id = $1`, id).Scan(&out.name, &out.kind, &sealed); err != nil {
		return nil, err
	}
	if out.body, err = g.Open(sealed, fileAbout(id)); err != nil {
		return nil, err
	}
	return out, g.wasRead(u, "read", []string{found[0].ID}, []int{field}, nil)
}

// visible is a view by the ids of its fields, without what is masked.
func visible(view *Field) *Field {
	out := *view
	out.Properties = map[string]*Field{}
	for _, f := range view.Properties {
		if f.masked {
			continue
		}
		one := *f
		if f.isGroup() {
			one = *visible(f)
		}
		if f.Items != nil && f.Items.isGroup() {
			one.Items = visible(f.Items)
		}
		out.Properties[strconv.Itoa(f.ID)] = &one
	}
	return &out
}

func disposition(name string) string {
	return mime.FormatMediaType("attachment", map[string]string{"filename": name})
}
