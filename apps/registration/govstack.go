package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk/blockapi"
	"github.com/jackc/pgx/v5"
)

// GovStack's API of the Registration building block, as its document has it.

type property struct {
	Code  string `json:"code"`
	Value string `json:"value"`
}

type serviceAnswer struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Version      string     `json:"version"`
	Type         string     `json:"type"`
	IsExecutable bool       `json:"isExecutable"`
	IsClosed     bool       `json:"isClosed"`
	Description  string     `json:"description"`
	ServiceBody  []property `json:"serviceBody"`
}

const publishedServices = `SELECT DISTINCT ON (s.id) s.id, v.id, v.version, s.enabled FROM services s JOIN versions v ON v.service_id = s.id WHERE v.version > 0 AND ($1 = '' OR lower($1) IN (s.id::text, s.key)) ORDER BY s.id, v.version DESC`

func (g *registration) govServices(r request, id string) ([]serviceAnswer, error) {
	rows, err := g.DB().Query(r.Context(), publishedServices, id)
	if err != nil {
		return nil, err
	}
	type found struct {
		ID, VersionID string
		Version       int
		Enabled       bool
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[found])
	if err != nil {
		return nil, err
	}
	all := []serviceAnswer{}
	for _, f := range list {
		s, err := g.model(r.Context(), g.DB(), f.VersionID)
		if err != nil {
			return nil, err
		}
		a := serviceAnswer{ID: f.ID, Name: s.title(s.Name), Version: strconv.Itoa(f.Version), Type: s.Type, IsExecutable: f.Enabled, IsClosed: true, Description: s.title(s.Description),
			ServiceBody: []property{{"key", s.Key}}}
		for _, x := range s.Registrations {
			a.ServiceBody = append(a.ServiceBody, property{"registration", s.title(x.Name)})
		}
		all = append(all, a)
	}
	slices.SortFunc(all, func(a, b serviceAnswer) int { return strings.Compare(a.Name, b.Name) })
	return all, nil
}

func (g *registration) govListServices(r request) (any, error) {
	all, err := g.govServices(r, "")
	if name := r.URL.Query().Get("name"); name != "" {
		all = slices.DeleteFunc(all, func(a serviceAnswer) bool { return !strings.EqualFold(a.Name, name) })
	}
	return all, err
}

func (g *registration) govService(r request) (any, error) {
	all, err := g.govServices(r, r.Param("serviceId"))
	if err == nil && len(all) == 0 {
		err = missing("service")
	}
	if err != nil {
		return nil, err
	}
	return all[0], nil
}

type eform struct {
	ID          string         `json:"eFormId"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Version     string         `json:"version"`
	Latest      bool           `json:"latest"`
	Schema      map[string]any `json:"schema,omitempty"`

	part   string
	isRole bool
	model  string
}

func (g *registration) eforms(ctx context.Context, where string, args ...any) ([]eform, error) {
	rows, err := g.DB().Query(ctx, `SELECT e.id, e.part, e.is_role, v.id, v.version::text, v.version = (SELECT max(version) FROM versions w WHERE w.service_id = v.service_id)
		FROM eforms e JOIN versions v ON v.id = e.version_id `+where, args...)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (eform, error) {
		var f eform
		return f, row.Scan(&f.ID, &f.part, &f.isRole, &f.model, &f.Version, &f.Latest)
	})
	if err != nil {
		return nil, err
	}
	for i := range all {
		f := &all[i]
		s, err := g.model(ctx, g.DB(), f.model)
		if err != nil {
			return nil, err
		}
		if f.isRole {
			f.Name, f.Description = s.title(s.role(f.part).Name), "Filled in by those who process the application"
		} else {
			f.Name, f.Description = s.title(byID(s.Screens, f.part, func(c *Screen) string { return c.ID }).Name), "Filled in by the applicant"
		}
	}
	return all, nil
}

func (g *registration) govForms(r request) (any, error) {
	if _, err := g.govService(r); err != nil {
		return nil, err
	}
	return g.eforms(r.Context(), `JOIN services s ON s.id = v.service_id WHERE (lower($1) IN (s.id::text, s.key)) AND v.version > 0 ORDER BY v.version DESC, e.is_role, e.position`, r.Param("serviceId"))
}

func (g *registration) govForm(r request) (any, error) {
	all, err := g.eforms(r.Context(), `WHERE e.id::text = $1`, r.Param("eFormId"))
	if err == nil && len(all) == 0 {
		err = missing("form")
	}
	if err != nil {
		return nil, err
	}
	f := all[0]
	s, err := g.model(r.Context(), g.DB(), f.model)
	if err != nil {
		return nil, err
	}
	catalogs, err := g.catalogs(r.Context(), g.DB(), s)
	if err != nil {
		return nil, err
	}
	var elements []*Element
	if f.isRole {
		elements = s.role(f.part).Elements
	} else {
		elements = byID(s.Screens, f.part, func(c *Screen) string { return c.ID }).Elements
	}
	f.Schema = schema(s, elements, catalogs)
	f.Schema["$schema"], f.Schema["title"] = "https://json-schema.org/draft/2020-12/schema", f.Name
	return f, nil
}

// schema is a JSON Schema of the fields. What is asked only of some is not
// required in it.
func schema(s *Service, all []*Element, catalogs map[string][]Option) map[string]any {
	properties, required := map[string]any{}, []string{}
	each(all, func(e *Element) {
		if !e.isField() {
			return
		}
		p := map[string]any{"title": s.title(e.Label)}
		if hint := s.title(e.Hint); hint != "" {
			p["description"] = hint
		}
		if e.Formula != "" || e.ReadOnly {
			p["readOnly"] = true
		}
		options := e.Options
		if e.Catalog != "" {
			options = catalogs[e.Catalog]
		}
		choices := map[string]any{"type": "string"}
		if len(options) > 0 {
			one := []any{}
			for _, o := range options {
				one = append(one, map[string]any{"const": o.Value, "title": s.title(o.Label)})
			}
			choices["oneOf"] = one
		}
		switch e.Type {
		case typeNumber:
			p["type"] = "number"
		case typeCheck:
			p["type"] = "boolean"
		case typeDate:
			p["type"], p["format"] = "string", "date"
		case "email":
			p["type"], p["format"] = "string", "email"
		case typeMany:
			p["type"], p["items"], p["uniqueItems"] = "array", choices, true
		case typeTable:
			p["type"], p["items"] = "array", schema(s, e.Elements, catalogs)
		default:
			p["type"] = "string"
			if choices["oneOf"] != nil {
				p["oneOf"] = choices["oneOf"]
			}
		}
		if r := e.Rules; r != nil {
			set := func(name string, on bool, v any) {
				if on {
					p[name] = v
				}
			}
			set("minimum", r.Min != nil, r.Min)
			set("maximum", r.Max != nil, r.Max)
			set("minLength", r.MinLength > 0, r.MinLength)
			set("maxLength", r.MaxLength > 0, r.MaxLength)
			set("pattern", r.Pattern != "", "^(?:"+r.Pattern+")$")
		}
		properties[e.ID] = p
		if e.Required && e.When == nil && len(e.Registrations) == 0 {
			required = append(required, e.ID)
		}
	})
	return map[string]any{"type": "object", "properties": properties, "required": required}
}

type govFormData struct {
	Data  map[string]any `json:"data"`
	EForm string         `json:"eFormId,omitempty"`
}

// govFile is an application as it is sent, and as it is answered.
type govFile struct {
	Name      string       `json:"applicationName"`
	Applicant string       `json:"applicantId"`
	Created   *time.Time   `json:"created,omitempty"`
	Form      *govFormData `json:"formData,omitempty"`
	Documents []string     `json:"documentUrls"`
}

type govStatus struct {
	Code  string `json:"code"`
	Title string `json:"title"`
}

func govState(state string) govStatus {
	switch state {
	case approved:
		return govStatus{"APPROVED", "Approved"}
	case rejected:
		return govStatus{"REJECTED", "Rejected"}
	case sentBack:
		return govStatus{"SENDBACK", "Sent back for correction"}
	case statePayment:
		return govStatus{"PENDING", "Waiting for a payment"}
	case stateDraft:
		return govStatus{"PENDING", "Draft"}
	}
	return govStatus{"PENDING", "Pending"}
}

type govApplication struct {
	FileID      string     `json:"fileId"`
	Registered  *time.Time `json:"registered,omitempty"`
	ServiceID   string     `json:"serviceId"`
	ServiceName string     `json:"serviceName"`
	Status      govStatus  `json:"status"`
	Ended       bool       `json:"ended"`
	Data        govFile    `json:"applicationData"`
}

// readGovFile takes JSON, and a form as GovStack's tests send it.
func readGovFile(r request) (govFile, error) {
	var in govFile
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media == "application/x-www-form-urlencoded" || media == "multipart/form-data" {
		in.Applicant, in.Name = r.FormValue("applicantId"), r.FormValue("applicationName")
		if text := r.FormValue("created"); text != "" {
			t, err := time.Parse(time.RFC3339, text)
			if err != nil {
				return in, invalid("created is a time like 2026-12-22T09:00:00Z")
			}
			in.Created = &t
		}
		in.Documents = r.Form["documentUrls"]
		if text := r.FormValue("formData"); text != "" {
			if json.Unmarshal([]byte(text), &in.Form) != nil {
				return in, invalid("formData is JSON")
			}
		}
	} else if err := r.ReadLoose(&in); err != nil {
		return in, err
	}
	if in.Applicant = strings.TrimSpace(in.Applicant); in.Applicant == "" || len(in.Applicant) > 500 {
		return in, invalid("applicantId says who applies")
	}
	return in, nil
}

func (g *registration) govSubmit(r request) (any, error) {
	in, err := readGovFile(r)
	if err != nil {
		return nil, err
	}
	service, version, s, err := g.live(r.Context(), g.DB(), r.Param("serviceId"))
	if err != nil {
		return nil, err
	}
	by := applying(r)
	var id string
	if err := g.InTx(r.Context(), func(tx pgx.Tx) error {
		a, err := g.begin(r.Context(), tx, by, service, version, false, file{Applicant: in.Applicant, Name: cut(in.Name, 200), Created: in.Created})
		if err != nil {
			return err
		}
		id = a.ID
		if in.Form != nil {
			if err := a.fillIn(in.Form.Data, false); err != nil {
				return err
			}
			a.Chosen = chosenIn(s, in.Form.Data)
		}
		if err := g.attach(r.Context(), tx, a, in.Documents, false, by); err != nil {
			return err
		}
		return g.sendChecked(r.Context(), tx, a, "en", by)
	}); err != nil {
		return nil, err
	}
	return g.govShow(r, id, false)
}

// chosenIn is what "registrations" of the data says, or every one that the
// applicant may have: GovStack's API has no other place for the choice.
func chosenIn(s *Service, data map[string]any) []string {
	out := []string{}
	list, said := data["registrations"].([]any)
	for _, x := range s.Registrations {
		if !said || slices.ContainsFunc(list, func(v any) bool { return asText(v) == x.ID }) {
			out = append(out, x.ID)
		}
	}
	return out
}

// govShow is an application as it is answered. What the office keeps to itself is
// for those that process: the fields of roles, and a result that was not handed
// over.
func (g *registration) govShow(r request, id string, office bool) (any, error) {
	a, err := g.application(r.Context(), g.DB(), id, "")
	if err == nil && a.Trial {
		err = missing("application")
	}
	if err != nil {
		return nil, err
	}
	values := maps.Clone(a.Values)
	if !office {
		for _, o := range a.service.Roles {
			each(o.Elements, func(e *Element) { delete(values, e.ID) })
		}
	}
	out := govApplication{FileID: a.ID, Registered: a.SentAt, ServiceID: a.ServiceID, ServiceName: a.service.title(a.service.Name), Status: govState(a.State), Ended: a.ended(),
		Data: govFile{Name: a.Name, Applicant: a.Applicant, Created: a.Created, Form: &govFormData{Data: values}}}
	if out.Data.Created == nil {
		out.Data.Created = &a.CreatedAt
	}
	out.Data.Documents, err = g.urls(r.Context(), a, office)
	return out, err
}

// urls are the addresses of an application's documents.
func (g *registration) urls(ctx context.Context, a *application, office bool) ([]string, error) {
	all, err := g.documents(ctx, g.DB(), `WHERE application_id = $1 ORDER BY created_at`, a.ID)
	out := nonNil(slices.Clone(a.Links))
	for _, d := range all {
		if !office && d.Result && d.HandedAt == nil {
			continue
		}
		out = append(out, g.address()+"/documents/"+d.ID)
	}
	return out, err
}

// govRead lets a system see what came through it, and one that processes see
// all.
func (g *registration) govRead(r request) (any, error) {
	office, err := g.maySee(r, r.Param("fileId"))
	if err != nil {
		return nil, err
	}
	return g.govShow(r, r.Param("fileId"), office)
}

type mayProcess struct{}

// noted is what is kept of who asks where a portal and an office both may: an
// operator who was provisioned by their user name, and nobody else as they are.
func (g *registration) noted(r request) (who, error) {
	if r.Admin || r.By.Person == "" {
		return r.By, nil
	}
	if r.Context().Value(mayProcess{}) != nil {
		_, err := g.Person(r, g.DB())
		var unknown problem
		if err == nil || !errors.As(err, &unknown) {
			return r.By, err
		}
	}
	return applying(r), nil
}

// maySee is whether the caller may see an application, and whether as the office
// that processes it or as the system that it came through. An operator who is
// named sees those that their groups have a task of.
func (g *registration) maySee(r request, id string) (office bool, err error) {
	if r.Admin || r.Context().Value(mayProcess{}) != nil {
		everybody, p, err := g.govPeople(r)
		var unknown problem
		switch {
		case everybody:
			return true, nil
		case err == nil:
			if yes, err := g.concerned(r, id, p); yes || err != nil {
				return yes, err
			}
		case !errors.As(err, &unknown):
			return false, err
		}
		// Whoever it names may be an applicant, of a system that also applies.
	}
	var client string
	err = g.DB().QueryRow(r.Context(), `SELECT client FROM applications WHERE id::text = $1`, strings.ToLower(id)).Scan(&client)
	if none(err) || err == nil && client != r.By.Actor {
		return false, missing("application")
	}
	return false, err
}

// concerned is whether the groups of an operator have a task of an application,
// or had one.
func (g *registration) concerned(r request, id string, p person) (yes bool, err error) {
	err = g.DB().QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM tasks WHERE application_id::text = $1 AND NOT bot AND groups && $2)`, strings.ToLower(id), nonNil(p.Groups)).Scan(&yes)
	return yes, err
}

// corrects are the fields that an operator may change now: by a task of their
// groups whose role corrects. nil is that there is no such task.
func (g *registration) corrects(r request, tx pgx.Tx, a *application, p person) (map[string]bool, error) {
	open, err := g.readTasks(r, tx, `WHERE t.application_id = $1 AND t.state = 'open' AND NOT t.bot AND t.groups && $2 AND (t.assignee = '' OR lower(t.assignee) = lower($3))`, a.ID, nonNil(p.Groups), p.UserName)
	if err != nil {
		return nil, err
	}
	var may map[string]bool
	for _, t := range open {
		role := a.service.role(t.Role)
		if !role.Edits {
			continue
		}
		if may == nil {
			may = map[string]bool{}
		}
		each(slices.Concat(role.relevant(a.service.screenElements()), role.Elements), func(e *Element) { may[e.ID] = true })
	}
	return may, nil
}

// govDocument is the file behind an address of documentUrls.
func (g *registration) govDocument(r request) (any, error) {
	all, err := g.documents(r.Context(), g.DB(), `WHERE id::text = $1`, r.Param("id"))
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, missing("document")
	}
	d := all[0]
	if d.application == nil {
		if d.client != r.By.Actor {
			return nil, missing("document")
		}
	} else if office, err := g.maySee(r, *d.application); err != nil {
		return nil, err
	} else if !office && d.Result && d.HandedAt == nil {
		return nil, missing("document")
	} else if by, err := g.noted(r); err != nil {
		return nil, err
	} else if err := g.note(r.Context(), g.DB(), by, d.application, "", "document read", map[string]any{"document": d.Document}); err != nil {
		return nil, err
	}
	return g.contents(r.Context(), g.DB(), d)
}

func (g *registration) govUpdate(r request) (any, error) {
	in, err := readGovFile(r)
	if err != nil {
		return nil, err
	}
	id := r.Param("fileId")
	everybody, p, err := g.govPeople(r)
	if err != nil {
		return nil, err
	}
	if !everybody {
		sees, err := g.concerned(r, id, p)
		if err == nil && !sees {
			err = missing("application")
		}
		if err != nil {
			return nil, err
		}
	}
	if err := g.InTx(r.Context(), func(tx pgx.Tx) error {
		a, err := g.application(r.Context(), tx, id, forUpdate)
		if err != nil {
			return err
		}
		var may map[string]bool
		if !everybody {
			if may, err = g.corrects(r, tx, a, p); err != nil {
				return err
			}
			if may == nil && !a.ended() {
				return forbidden("this operator has no task in which to correct it")
			}
		}
		switch {
		case a.Trial:
			return missing("application")
		case a.ended():
			return conflict("OVER", "the application was decided already")
		case a.Applicant != in.Applicant:
			return conflict("ANOTHER_APPLICANT", "the application is of somebody else")
		}
		if in.Name != "" {
			a.Name = cut(in.Name, 200)
		}
		if in.Form != nil {
			fields := a.service.fields()
			for name, v := range in.Form.Data {
				if f := fields[name]; f == nil && !identifier.MatchString(name) || f != nil && f.Formula != "" {
					return invalid(cut(name, 100) + " is not to be filled in")
				}
				if fields[name] != nil {
					if err := notTooLong(name, v, a.Values[name]); err != nil {
						return err
					}
				}
				if fields[name] != nil && !equal(a.Values[name], v) {
					if !everybody && !may[name] {
						return forbidden(name + " is not for this operator to change")
					}
					if a.Changed == nil {
						a.Changed = map[string]change{}
					}
					c, before := a.Changed[name]
					if !before {
						c.From = a.Values[name]
					}
					c.By, c.At = firstOf(r.By.Person, "GovStack API"), time.Now()
					a.Changed[name] = c
				}
				if v == nil {
					delete(a.Values, name)
				} else {
					a.Values[name] = v
				}
			}
		}
		if in.Documents != nil {
			if err := g.attach(r.Context(), tx, a, in.Documents, true, r.By); err != nil {
				return err
			}
		}
		if err := g.note(r.Context(), tx, r.By, &a.ID, a.service.Key, "values changed", nil); err != nil {
			return err
		}
		if a.State == statePayment {
			// With other values there may be nothing to pay any more.
			return g.paidUp(r.Context(), tx, a, r.By)
		}
		return g.save(r.Context(), tx, a)
	}); err != nil {
		return nil, err
	}
	return g.govShow(r, id, true)
}

// page is firstResult, maxResult, sortBy and sortOrder.
func page(r request, columns map[string]string) (order string, from, count int, err error) {
	q := r.URL.Query()
	count = 100
	for name, to := range map[string]*int{"firstResult": &from, "maxResult": &count} {
		if text := q.Get(name); text != "" {
			n, err := number(text)
			if err != nil {
				return "", 0, 0, err
			}
			*to = int(min(n, 1_000_000))
		}
	}
	by, known := columns[q.Get("sortBy")]
	if q.Get("sortBy") == "" {
		by, known = columns["created"], true
	}
	if !known {
		return "", 0, 0, invalid("it cannot be sorted by " + cut(q.Get("sortBy"), 50))
	}
	switch strings.ToLower(q.Get("sortOrder")) {
	case "", "desc":
		by += " DESC"
	case "asc":
	default:
		return "", 0, 0, invalid("sortOrder is asc or desc")
	}
	return by, from, min(count, 500), nil
}

type govListed struct {
	FileID      string         `json:"fileId"`
	MainTaskID  string         `json:"mainTaskId"`
	TaskTitle   string         `json:"taskTitle"`
	RoleID      string         `json:"roleId"`
	RoleName    string         `json:"roleName"`
	AssigneeID  string         `json:"assigneeId"`
	Operator    string         `json:"operatorName"`
	Status      govStatus      `json:"status"`
	ApplicantID string         `json:"applicantId"`
	Created     time.Time      `json:"created"`
	Registered  *time.Time     `json:"registered,omitempty"`
	Description string         `json:"description"`
	ServiceName string         `json:"serviceName"`
	ServiceID   string         `json:"serviceId"`
	EFormID     string         `json:"eformId"`
	Documents   []string       `json:"documentUrls"`
	Meta        map[string]any `json:"additionalMeta"`
}

// eformOf finds the form of a role in the version that an application goes by.
func (g *registration) eformOf(ctx context.Context, version, role string) (string, error) {
	var id string
	err := g.DB().QueryRow(ctx, `SELECT id FROM eforms WHERE version_id = $1 AND is_role AND part = $2`, version, role).Scan(&id)
	if none(err) {
		err = nil
	}
	return id, err
}

func (g *registration) govApplications(r request) (any, error) {
	q := r.URL.Query()
	order, from, count, err := page(r, map[string]string{"created": "a.created_at", "registered": "a.sent_at", "fileId": "a.id", "status": "a.state"})
	if err != nil {
		return nil, err
	}
	var by []byte
	if id := q.Get("applicantId"); id != "" {
		by = g.fingerprint(id)
	}
	everybody, p, err := g.govPeople(r)
	if err != nil {
		return nil, err
	}
	all, err := g.applications(r.Context(), g.DB(), `JOIN services s ON s.id = a.service_id WHERE NOT a.trial AND a.state <> 'draft' AND ($1 = '' OR lower($1) IN (s.id::text, s.key)) AND ($2::bytea IS NULL OR a.applicant = $2)
		AND ($5 OR EXISTS (SELECT 1 FROM tasks t WHERE t.application_id = a.id AND NOT t.bot AND t.groups && $6)) ORDER BY `+order+`, a.id OFFSET $3 LIMIT $4`, q.Get("serviceId"), by, from, count, everybody, nonNil(p.Groups))
	if err != nil {
		return nil, err
	}
	out := []govListed{}
	for _, a := range all {
		l := govListed{FileID: a.ID, MainTaskID: a.ID, TaskTitle: a.Name, Status: govState(a.State), ApplicantID: a.Applicant, Created: a.CreatedAt, Registered: a.SentAt,
			Description: a.service.title(a.service.Description), ServiceName: a.service.title(a.service.Name), ServiceID: a.ServiceID, Meta: map[string]any{"data": map[string]any{}}}
		if a.Created != nil {
			l.Created = *a.Created
		}
		open, err := g.readTasks(r, g.DB(), `WHERE t.application_id = $1 AND t.state = 'open' ORDER BY t.created_at LIMIT 1`, a.ID)
		if err != nil {
			return nil, err
		}
		for _, t := range open {
			l.RoleID, l.RoleName, l.AssigneeID, l.Operator = t.Role, t.RoleName, t.Assignee, t.Operator
			if l.EFormID, err = g.eformOf(r.Context(), a.VersionID, t.Role); err != nil {
				return nil, err
			}
		}
		if l.Documents, err = g.urls(r.Context(), a, true); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

type govTask struct {
	ID          string         `json:"taskId"`
	Main        string         `json:"mainTaskId,omitempty"`
	Name        string         `json:"name,omitempty"`
	TaskName    string         `json:"taskName,omitempty"`
	Assignee    string         `json:"assigneeId"`
	Role        string         `json:"roleId"`
	Created     time.Time      `json:"created"`
	Description string         `json:"description"`
	ServiceID   string         `json:"serviceId"`
	ServiceName string         `json:"serviceName"`
	FileID      string         `json:"fileId"`
	EFormID     string         `json:"eFormId"`
	Variables   map[string]any `json:"formVariables,omitempty"`
	Status      govStatus      `json:"status"`
	Data        map[string]any `json:"data,omitempty"`
}

// govPeople holds a caller that says which operator it is for to what that
// operator may see. Without one it is a system that processes for all.
func (g *registration) govPeople(r request) (all bool, p person, err error) {
	if r.Admin || r.By.Person == "" {
		return true, p, nil
	}
	p, err = g.Person(r, g.DB())
	return false, p, err
}

func (g *registration) govAsTask(r request, t task) (govTask, *application, error) {
	a, err := g.application(r.Context(), g.DB(), t.Application, "")
	if err != nil {
		return govTask{}, nil, err
	}
	out := govTask{ID: t.ID, Main: a.ID, Name: t.RoleName, Assignee: t.Assignee, Role: t.Role, Created: t.CreatedAt, ServiceID: a.ServiceID, ServiceName: a.service.title(a.service.Name), FileID: a.ID, Status: govState(t.State)}
	if a.Number != nil {
		out.Description = *a.Number
	}
	out.EFormID, err = g.eformOf(r.Context(), a.VersionID, t.Role)
	return out, a, err
}

func (g *registration) govTasks(r request) (any, error) {
	q := r.URL.Query()
	order, from, count, err := page(r, map[string]string{"created": "t.created_at", "name": "t.role_name", "taskId": "t.id", "status": "t.state"})
	if err != nil {
		return nil, err
	}
	everybody, p, err := g.govPeople(r)
	if err != nil {
		return nil, err
	}
	all, err := g.readTasks(r, g.DB(), `WHERE t.state <> 'cancelled' AND NOT t.trial AND NOT t.bot AND ($1 = '' OR t.application_id::text = $1) AND ($2 = '' OR t.application_id::text = $2) AND ($3 = '' OR lower(t.assignee) = lower($3))
		AND ($4 OR t.groups && $5) ORDER BY `+order+`, t.id OFFSET $6 LIMIT $7`, q.Get("fileId"), q.Get("mainTaskId"), q.Get("assigneeId"), everybody, nonNil(p.Groups), from, count)
	if err != nil {
		return nil, err
	}
	out := []govTask{}
	for _, t := range all {
		one, _, err := g.govAsTask(r, t)
		if err != nil {
			return nil, err
		}
		out = append(out, one)
	}
	return out, nil
}

func (g *registration) govOneTask(r request) (*task, error) {
	everybody, p, err := g.govPeople(r)
	if err != nil {
		return nil, err
	}
	all, err := g.readTasks(r, g.DB(), `WHERE t.id::text = $1 AND NOT t.trial AND NOT t.bot AND ($2 OR t.groups && $3)`, r.Param("taskId"), everybody, nonNil(p.Groups))
	if err == nil && len(all) == 0 {
		err = missing("task")
	}
	if err != nil {
		return nil, err
	}
	return &all[0], nil
}

func (g *registration) govTask(r request) (any, error) {
	t, err := g.govOneTask(r)
	if err != nil {
		return nil, err
	}
	out, a, err := g.govAsTask(r, *t)
	if err != nil {
		return nil, err
	}
	out.TaskName, out.Name, out.Main = out.Name, "", ""
	_, st, err := g.judge(r.Context(), g.DB(), a, "en")
	if err != nil {
		return nil, err
	}
	role := a.service.role(t.Role)
	out.Variables, out.Data = map[string]any{}, map[string]any{}
	each(role.Elements, func(e *Element) {
		if e.isField() {
			out.Variables[e.ID] = map[string]any{"title": a.service.title(e.Label), "type": e.Type, "required": e.Required}
		}
	})
	each(slices.Concat(role.relevant(a.service.screenElements()), role.Elements), func(e *Element) {
		if v, there := st.Values[e.ID]; there {
			out.Data[e.ID] = v
		}
	})
	return out, g.note(r.Context(), g.DB(), r.By, &a.ID, a.service.Key, "looked at", map[string]any{"task": t.ID})
}

// govComplete decides a task: it is approved, unless data.decision says rejected
// or sentBack, with data.note. The other data are the fields of the role.
func (g *registration) govComplete(r request) (any, error) {
	var in govFormData
	if err := r.ReadLoose(&in); err != nil {
		return nil, err
	}
	t, err := g.govOneTask(r)
	if err != nil {
		return nil, err
	}
	want := decision{Decision: approved, Values: map[string]any{}}
	if text, said := in.Data["decision"].(string); said {
		want.Decision = text
	}
	want.Note, _ = in.Data["note"].(string)
	var out map[string]any
	if err := g.InTx(r.Context(), func(tx pgx.Tx) error {
		d := &desk{}
		if d.a, err = g.application(r.Context(), tx, t.Application, forUpdate); err != nil {
			return err
		}
		all, err := g.readTasks(r, tx, `WHERE t.id = $1`, t.ID)
		if err != nil {
			return err
		}
		d.task = all[0]
		answer := func() {
			out = map[string]any{"taskId": t.ID, "fileId": t.Application, "serviceId": t.ServiceID, "status": govState(want.Decision), "variables": map[string]any{"formVariables": map[string]any{"data": want.Values}}}
		}
		if d.State != "open" {
			// A system that did not get the answer asks again.
			if d.State == want.Decision && (r.By.Person == "" || strings.EqualFold(d.Assignee, r.By.Person)) {
				answer()
				return nil
			}
			return conflict("OVER", "it was decided already")
		}
		if r.By.Person != "" && !r.Admin {
			if d.me, err = g.Person(r, tx); err != nil {
				return err
			}
			if d.Assignee != "" && !strings.EqualFold(d.Assignee, d.me.UserName) {
				return conflict("TAKEN", "somebody else has taken it")
			}
		}
		d.role = d.a.service.role(d.Role)
		each(d.role.Elements, func(e *Element) {
			if v, there := in.Data[e.ID]; there && e.isField() {
				want.Values[e.ID] = v
			}
		})
		answer()
		return g.decideTask(r, tx, d, want)
	}); err != nil {
		return nil, err
	}
	return out, nil
}

// ---- Statistics ----

type govStatistics struct {
	Processed  int           `json:"processed"`
	Approved   int           `json:"approved"`
	SentBack   int           `json:"sentBack"`
	Rejected   int           `json:"rejected"`
	References govReferences `json:"references"`
}

type govReferences struct {
	StartDate    string `json:"startDate"`
	EndDate      string `json:"endDate"`
	Registration string `json:"registrationName"`
	Operator     string `json:"operator"`
	Role         string `json:"role"`
	Day          bool   `json:"timeframeDay"`
	Week         bool   `json:"timeframeWeek"`
	Month        bool   `json:"timeframeMonth"`
	Year         bool   `json:"timeframeYear"`
}

// govStatistic counts what operators decided. With a timeframe there is an entry
// for each day, week, month or year of it, and without one for the whole time.
func (g *registration) govStatistic(r request) (any, error) {
	if r.By.Affiliation == "" && !r.Admin || strings.HasSuffix(r.Header.Get(blockapi.HeaderMediator), "/") {
		return nil, invalid(blockapi.HeaderMediator + " is INSTANCE/CLASS/MEMBER/SUBSYSTEM")
	}
	q := r.URL.Query()
	from, to := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), today()
	for name, at := range map[string]*time.Time{"startDate": &from, "endDate": &to} {
		if text := q.Get(name); text != "" {
			t, ok := asDate(text)
			if !ok || len(text) > 10 {
				return nil, invalid(name + " is a date like 2026-12-22")
			}
			*at = t
		}
	}
	frame := q.Get("timeframe")
	if !slices.Contains([]string{"", "day", "week", "month", "year"}, frame) {
		return nil, invalid("timeframe is day, week, month or year")
	}
	name, operator, role := q.Get("registrationName"), q.Get("operator"), q.Get("role")
	if name != "" {
		// A registration that there never was is not the same as one that nobody
		// was registered for.
		var known bool
		if err := g.DB().QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM tasks WHERE $1 = ANY (registrations) AND NOT trial)`, name).Scan(&known); err != nil {
			return nil, err
		}
		if !known {
			ids, err := g.govNames(r)
			if err != nil {
				return nil, err
			}
			if !slices.Contains(ids, name) {
				return nil, missing("registration")
			}
		}
	}
	bucket := `'2000-01-01'::timestamp`
	if frame != "" {
		bucket = `date_trunc('` + frame + `', closed_at AT TIME ZONE $6)`
	}
	rows, err := g.DB().Query(r.Context(), `SELECT `+bucket+` AS at, count(*), count(*) FILTER (WHERE state = 'approved'), count(*) FILTER (WHERE state = 'sentBack'), count(*) FILTER (WHERE state = 'rejected') FROM tasks
		WHERE state IN ('approved', 'sentBack', 'rejected') AND NOT trial AND (closed_at AT TIME ZONE $6)::date BETWEEN $1 AND $2 AND ($3 = '' OR $3 = ANY (registrations)) AND ($4 = '' OR operator = $4)
		AND ($5 = '' OR role_name = $5 OR role = $5) GROUP BY 1 ORDER BY 1`, from, to, name, operator, role, zone.String())
	if err != nil {
		return nil, err
	}
	of := func(from, to time.Time) govReferences {
		return govReferences{from.Format(dateLayout), to.Format(dateLayout), name, operator, role, frame == "day", frame == "week", frame == "month", frame == "year"}
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (govStatistics, error) {
		var s govStatistics
		var at time.Time
		if err := row.Scan(&at, &s.Processed, &s.Approved, &s.SentBack, &s.Rejected); err != nil {
			return s, err
		}
		first, last := from, to
		if frame != "" {
			end := map[string]time.Time{"day": at, "week": at.AddDate(0, 0, 6), "month": at.AddDate(0, 1, -1), "year": at.AddDate(1, 0, -1)}[frame]
			if at.After(first) {
				first = at
			}
			if end.Before(last) {
				last = end
			}
		}
		s.References = of(first, last)
		return s, nil
	})
	if err == nil && len(all) == 0 {
		all = []govStatistics{{References: of(from, to)}}
	}
	return all, err
}

// govNames are the names of every registration that is published.
func (g *registration) govNames(r request) ([]string, error) {
	all, err := g.govServices(r, "")
	names := []string{}
	for _, s := range all {
		for _, p := range s.ServiceBody {
			if p.Code == "registration" {
				names = append(names, p.Value)
			}
		}
	}
	return names, err
}

// eitherRoute lets through a system that may process, or one that may apply:
// the second sees only what came through it.
func (g *registration) eitherRoute(h handler) http.HandlerFunc {
	may := g.Route(permProcess, func(r request) (any, error) {
		r.Request = r.WithContext(context.WithValue(r.Context(), mayProcess{}, true))
		return h(r)
	})
	apply := g.Route(permApply, h)
	return func(w http.ResponseWriter, r *http.Request) {
		key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if c, err := g.Authenticate(r.Context(), key); err == nil && !c.Can(permProcess) {
			apply(w, r)
			return
		}
		may(w, r)
	}
}
