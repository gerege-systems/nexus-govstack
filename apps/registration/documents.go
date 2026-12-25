package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk/blockapi"
	"github.com/jackc/pgx/v5"
)

const maxFileMB = 10

const unknownType = "application/octet-stream"

var usualTypes = []string{"application/pdf", "image/jpeg", "image/png"}

// document is a file, without what is in it.
type document struct {
	ID         string     `json:"id"`
	Document   string     `json:"document"`
	Given      bool       `json:"given"` // by the office, not the applicant
	Result     bool       `json:"result"`
	Name       string     `json:"name"`
	Type       string     `json:"type"`
	Size       int        `json:"size"`
	CreatedAt  time.Time  `json:"createdAt"`
	CreatedBy  string     `json:"createdBy"`
	Number     *string    `json:"number"`
	Code       *string    `json:"code"`
	HandedAt   *time.Time `json:"handedAt"`
	ValidUntil *time.Time `json:"validUntil"`
	RevokedAt  *time.Time `json:"revokedAt"`
	Signed     bool       `json:"signed"`

	application *string
	client      string
	template    string
}

type documentMeta struct {
	Name     string `json:"name"`
	Signed   bool   `json:"signed,omitempty"`   // an operator put it there
	About    string `json:"about,omitempty"`    // what GovStack's API was told of it
	Template string `json:"template,omitempty"` // from which an action made it
}

func metaAbout(id string) string { return "document:" + id }
func bodyAbout(id string) string { return "document-body:" + id }

const documentColumns = `SELECT id, application_id, client, document, given, result, meta, type, size, created_at, created_by, number, code, handed_at, valid_until, revoked_at FROM documents `

func (g *registration) documents(ctx context.Context, db querier, where string, args ...any) ([]*document, error) {
	rows, err := db.Query(ctx, documentColumns+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*document, error) {
		var d document
		var sealed []byte
		if err := row.Scan(&d.ID, &d.application, &d.client, &d.Document, &d.Given, &d.Result, &sealed, &d.Type, &d.Size, &d.CreatedAt, &d.CreatedBy, &d.Number, &d.Code,
			&d.HandedAt, &d.ValidUntil, &d.RevokedAt); err != nil {
			return nil, err
		}
		var m documentMeta
		err := g.Unseal(sealed, metaAbout(d.ID), &m)
		d.Name, d.Signed, d.template = m.Name, m.Signed, m.Template
		return &d, err
	})
}

// incoming is a file as it is sent: in JSON, with its content in base64.
type incoming struct {
	Document string `json:"document"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Content  []byte `json:"content"`

	template string // from which an action made it
}

// fits checks a file against what the service takes for that document.
func (f *incoming) fits(kind *Document) error {
	media, _, err := mime.ParseMediaType(f.Type)
	accept, most := usualTypes, maxFileMB
	if kind != nil && len(kind.Accept) > 0 {
		accept = kind.Accept
	}
	if kind != nil && kind.MaxMB > 0 {
		most = kind.MaxMB
	}
	switch {
	case f.Name == "" || len(f.Name) > 255 || !utf8.ValidString(f.Name) || strings.ContainsAny(f.Name, "/\\\r\n\x00"):
		return invalid("name is the file's name, without folders")
	case err != nil || !slices.Contains(accept, media):
		return problem{Status: http.StatusBadRequest, Code: "FILE_TYPE", Message: "the document is to be " + strings.Join(accept, " or ")}
	case len(f.Content) == 0:
		return invalid("content is the file in base64")
	case len(f.Content) > most<<20:
		return problem{Status: http.StatusBadRequest, Code: "FILE_SIZE", Message: "the file is at most " + strconv.Itoa(most) + " MB"}
	}
	// What says that it is a picture or a PDF has to be one.
	if slices.Contains(usualTypes, media) && http.DetectContentType(f.Content) != media {
		return problem{Status: http.StatusBadRequest, Code: "FILE_TYPE", Message: "the file is not the " + media + " that it says it is"}
	}
	f.Type = media
	return nil
}

// keep writes a file for an application, or for none yet.
func (g *registration) keep(ctx context.Context, db querier, application *string, f incoming, m documentMeta, given, result bool, by who) (string, error) {
	id := uuid.NewString()
	m.Name = f.Name
	hash := sha256.Sum256(f.Content)
	_, err := db.Exec(ctx, `INSERT INTO documents (id, application_id, client, document, given, result, meta, type, size, body, sha256, created_by) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		id, application, by.Actor, f.Document, given, result, g.Seal(encode(m), metaAbout(id)), f.Type, len(f.Content), g.Seal(f.Content, bodyAbout(id)), hash[:], by.Person)
	return id, err
}

// contents is a file for whoever was found to be allowed to have it.
func (g *registration) contents(ctx context.Context, db querier, d *document) (any, error) {
	var sealed []byte
	if err := db.QueryRow(ctx, `SELECT body FROM documents WHERE id = $1`, d.ID).Scan(&sealed); err != nil {
		return nil, err
	}
	body, err := g.Open(sealed, bodyAbout(d.ID))
	if err != nil {
		return nil, err
	}
	return blockapi.File(d.Type, d.Name, body), nil
}

// add puts a file into an application, in place of the one that was there.
func (g *registration) add(ctx context.Context, tx pgx.Tx, a *application, f incoming, given bool, by who) (string, error) {
	kind := a.service.document(f.Document)
	if kind == nil {
		return "", invalid("the service has no document " + f.Document)
	}
	if err := f.fits(kind); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM documents WHERE application_id = $1 AND document = $2 AND NOT result`, a.ID, f.Document); err != nil {
		return "", err
	}
	var size int64
	if err := tx.QueryRow(ctx, `SELECT coalesce(sum(size), 0) FROM documents WHERE application_id = $1`, a.ID).Scan(&size); err != nil {
		return "", err
	}
	if size+int64(len(f.Content)) > 100<<20 {
		return "", problem{Status: http.StatusBadRequest, Code: "FILE_SIZE", Message: "the files of an application are at most 100 MB"}
	}
	a.Marks = slices.DeleteFunc(a.Marks, func(m Mark) bool { return m.Document == f.Document })
	id, err := g.keep(ctx, tx, &a.ID, f, documentMeta{}, given, false, by)
	if err != nil {
		return "", err
	}
	return id, g.note(ctx, tx, by, &a.ID, a.service.Key, "document added", map[string]any{"document": f.Document})
}

// ---- What a registration gives ----

func newCode() string {
	const letters = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // without those that look alike
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = letters[int(b[i])%len(letters)]
	}
	return string(b[:4]) + "-" + string(b[4:8]) + "-" + string(b[8:12]) + "-" + string(b[12:])
}

func (g *registration) resultOf(ctx context.Context, db querier, a *application, id string) (*document, error) {
	all, err := g.documents(ctx, db, `WHERE application_id = $1 AND document = $2 AND result`, a.ID, id)
	if err != nil || len(all) == 0 {
		return nil, err
	}
	return all[0], nil
}

// prepare makes a result, or makes it again with the values as they are now. It
// keeps its number and its code. f is a file to take for it, nil to print the
// template.
func (g *registration) prepare(ctx context.Context, tx pgx.Tx, a *application, st *State, res ResultState, f *incoming, by who) (*document, error) {
	s := a.service
	name := s.title(s.document(res.Document).Name)
	have, err := g.resultOf(ctx, tx, a, res.Document)
	if err != nil {
		return nil, err
	}
	if have != nil && have.RevokedAt != nil {
		return nil, conflict("REVOKED", "it was revoked, and is not made again")
	}
	var number, code string
	if have != nil {
		number, code = *have.Number, *have.Code
	} else {
		n, err := nextNumber(ctx, tx, "result-"+s.Key+"-"+res.Document)
		if err != nil {
			return nil, err
		}
		number, code = strconv.FormatInt(n, 10), newCode()
		if res.result.Number != "" {
			number = limited(filled(res.result.Number, within(st.sc, "number", strings.Repeat("0", max(0, 6-len(number)))+number), nil))
		}
	}
	signed := f != nil
	if f == nil {
		f = &incoming{Name: name + ".pdf", Type: "application/pdf"}
		if f.Content, err = g.paper(ctx, tx, s, s.template(res.result.Template), within(st.sc, "certificate", g.certificate(number, code, res.result)), s.languages()[0]); err != nil {
			return nil, err
		}
	}
	f.Document = res.Document
	if have != nil {
		if _, err := tx.Exec(ctx, `DELETE FROM documents WHERE id = $1`, have.ID); err != nil {
			return nil, err
		}
	}
	id, err := g.keep(ctx, tx, &a.ID, *f, documentMeta{Signed: signed}, true, true, by)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE documents SET number = $2, code = $3 WHERE id = $1`, id, number, code); err != nil {
		return nil, err
	}
	if err := g.note(ctx, tx, by, &a.ID, s.Key, "result made", map[string]any{"document": res.Document, "number": number, "signed": signed}); err != nil {
		return nil, err
	}
	return g.resultOf(ctx, tx, a, res.Document)
}

// needsHand is a result that no template can make by itself.
func (r *Result) needsHand() bool { return r.Template == "" || r.Signed }

// give hands a result over, or puts it by until what is owed is paid: it is made
// now, so that it says what the role saw that gave it. One that an operator has
// to put there and did not is left out: their decision was not let through
// without it. anew is that a role gives it now, with the values as they are.
func (m *mover) give(ctx context.Context, res ResultState, anew bool) error {
	flow := &m.a.Flow
	d, err := m.g.resultOf(ctx, m.tx, m.a, res.Document)
	waits := d != nil && slices.Contains(flow.Unpaid, d.ID)
	switch {
	case err != nil:
		return err
	case d != nil && d.HandedAt != nil:
		return nil
	case d == nil || !d.Signed && (anew || !waits):
		if res.result.needsHand() {
			return nil
		}
		if waits {
			flow.Unpaid = slices.DeleteFunc(flow.Unpaid, func(id string) bool { return id == d.ID })
			waits = false
		}
		if d, err = m.g.prepare(ctx, m.tx, m.a, m.st, res, nil, m.by); err != nil {
			return err
		}
	}
	if m.owed() {
		if waits {
			return nil
		}
		flow.Unpaid = append(flow.Unpaid, d.ID)
		_, err := m.tx.Exec(ctx, `UPDATE documents SET valid_until = $2 WHERE id = $1`, d.ID, res.result.until())
		return err
	}
	flow.Unpaid = slices.DeleteFunc(flow.Unpaid, func(id string) bool { return id == d.ID })
	if _, err := m.tx.Exec(ctx, `UPDATE documents SET handed_at = now(), valid_until = coalesce(valid_until, $2) WHERE id = $1`, d.ID, res.result.until()); err != nil {
		return err
	}
	return m.g.note(ctx, m.tx, m.by, &m.a.ID, m.a.service.Key, "result given", map[string]any{"document": res.Document, "number": *d.Number})
}

// verify says whether a certificate is real, to whoever has its code. It says
// nothing about the person.
func (g *registration) verify(ctx context.Context, code string) (map[string]any, error) {
	var id, number, document string
	var handed time.Time
	var until, revoked *time.Time
	var hash []byte
	err := g.DB().QueryRow(ctx, `SELECT d.application_id, d.number, d.document, d.handed_at, d.valid_until, d.revoked_at, d.sha256 FROM documents d JOIN applications a ON a.id = d.application_id
		WHERE d.code = $1 AND d.handed_at IS NOT NULL AND NOT a.trial`, strings.ToUpper(strings.TrimSpace(code))).Scan(&id, &number, &document, &handed, &until, &revoked, &hash)
	if none(err) {
		return nil, missing("certificate")
	}
	if err != nil {
		return nil, err
	}
	a, err := g.application(ctx, g.DB(), id, "")
	if err != nil {
		return nil, err
	}
	state := "valid"
	if until != nil && until.Before(today()) {
		state = "expired"
	}
	if revoked != nil {
		state = "revoked"
	}
	return map[string]any{"state": state, "number": number, "name": a.service.document(document).Name, "service": a.service.Name, "givenAt": handed, "validUntil": until, "revokedAt": revoked,
		"sha256": base64.StdEncoding.EncodeToString(hash)}, nil
}

// ---- GovStack's /documents ----

func (g *registration) uploadLoose(r request) (any, error) {
	f := incoming{Name: "document", Type: unknownType}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch media {
	case "application/json":
		var in struct {
			File json.RawMessage `json:"file"`
		}
		if err := r.ReadLoose(&in); err != nil {
			return nil, err
		}
		var several []string
		if json.Unmarshal(in.File, &several) != nil {
			several = make([]string, 1)
			_ = json.Unmarshal(in.File, &several[0])
		}
		if len(several) > 0 {
			f.Content = []byte(several[0])
		}
	case "multipart/form-data":
		part, head, err := r.FormFile("file")
		if err == nil {
			defer func() { _ = part.Close() }()
			f.Name = head.Filename
			if t := head.Header.Get("Content-Type"); t != "" {
				f.Type = t
			}
			f.Content, err = io.ReadAll(part)
		} else if errors.Is(err, http.ErrMissingFile) {
			f.Content, err = []byte(r.FormValue("file")), nil // as its document has it
		}
		if err != nil {
			return nil, blockapi.BadBody(err)
		}
	default:
		f.Content = []byte(r.FormValue("file")) // a form, as its tests send it
	}
	if plain, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(f.Content))); err == nil && len(plain) > 0 {
		f.Content = plain
	}
	if len(f.Content) == 0 {
		return blockapi.Status{Code: http.StatusBadRequest, Body: map[string]any{"traceId": uuid.NewString(), "code": "NO_FILE", "message": "there is no file in the request", "localizedMessage": "Файл алга."}}, nil
	}
	if len(f.Content) > maxFileMB<<20 || len(f.Name) > 255 {
		return nil, problem{Status: http.StatusBadRequest, Code: "FILE_SIZE", Message: "a file is at most 10 MB"}
	}
	by, err := g.noted(r)
	if err != nil {
		return nil, err
	}
	id, err := g.keep(r.Context(), g.DB(), nil, f, documentMeta{About: cut(r.URL.Query().Get("additionalMetadata"), 1000)}, false, false, by)
	return map[string]any{"code": 200, "type": f.Type, "message": "the document is kept until an application has it", "url": g.address() + "/documents/" + id}, err
}

func cut(s string, n int) string { return strings.ToValidUTF8(s[:min(len(s), n)], "") }

// attach gives an application the documents that GovStack's API names by their
// address. One that is not kept here stays an address. An applicant's are only
// those that applicants are asked for, office is that the caller processes.
func (g *registration) attach(ctx context.Context, tx pgx.Tx, a *application, urls []string, office bool, by who) error {
	if len(urls) > 100 {
		return invalid("an application has at most 100 documents")
	}
	a.Links = nil
	for _, u := range urls {
		at := strings.LastIndex(u, "/documents/")
		if at < 0 {
			a.Links = append(a.Links, cut(u, 2000))
			continue
		}
		var id, media string
		var sealed []byte
		var has *string
		err := tx.QueryRow(ctx, `SELECT id, meta, type, application_id FROM documents WHERE id::text = $1 AND (application_id = $2 OR application_id IS NULL AND client = $3) FOR UPDATE`,
			u[at+len("/documents/"):], a.ID, by.Actor).Scan(&id, &sealed, &media, &has)
		if none(err) {
			return invalid("there is no document " + cut(u, 200))
		}
		if err != nil {
			return err
		}
		if has != nil {
			continue
		}
		var m documentMeta
		if err := g.Unseal(sealed, metaAbout(id), &m); err != nil {
			return err
		}
		kind := ""
		if a.service.document(m.About) != nil && (office || a.service.asksFor(m.About)) {
			kind = m.About
			if media, err = g.takes(ctx, tx, a.service.document(kind), id, m.Name, media); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE documents SET application_id = $2, document = $3, type = $4 WHERE id = $1`, id, a.ID, kind, media); err != nil {
			return err
		}
	}
	return nil
}

// takes holds a file that is kept already to what the service takes for a
// document, and says its type. One that was sent without a type is looked at.
func (g *registration) takes(ctx context.Context, tx pgx.Tx, kind *Document, id, name, media string) (string, error) {
	var sealed []byte
	if err := tx.QueryRow(ctx, `SELECT body FROM documents WHERE id = $1`, id).Scan(&sealed); err != nil {
		return "", err
	}
	body, err := g.Open(sealed, bodyAbout(id))
	if err != nil {
		return "", err
	}
	f := incoming{Name: name, Type: media, Content: body}
	if media == unknownType {
		f.Type = http.DetectContentType(body)
		// Of others than the usual ones it cannot be seen which they are.
		other := slices.IndexFunc(kind.Accept, func(t string) bool { return !slices.Contains(usualTypes, t) })
		if other >= 0 && (f.Type == unknownType || f.Type == "application/zip") {
			f.Type = kind.Accept[other]
		}
	}
	err = f.fits(kind)
	return f.Type, err
}
