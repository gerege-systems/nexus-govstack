package main

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/appsdk"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
)

// The headers of a request besides the key.
const (
	// headerMediator says through which member of the Information Mediator a
	// request comes: INSTANCE/CLASS/MEMBER/SUBSYSTEM.
	headerMediator = "Information-Mediator-Client"
	// headerPerson carries the access token that the Identity block gave a
	// service for the person who is there.
	headerPerson = "X-GovStack-AuthenticationToken"
	// The person at the calling system who asked, and why they may.
	headerReader  = "X-RegistriesBB-User"
	headerName    = "X-RegistriesBB-UserName"
	headerBasis   = "X-RegistriesBB-Basis"
	headerConsent = "X-RegistriesBB-Consent"
	// headerPersonAbout is the number of the person whose records are asked for, when
	// it is not the one who asks: somebody they act for, or who gave a consent.
	headerPersonAbout = "X-RegistriesBB-Person"
	// headerGroup says as a member of which group somebody asks, when several of
	// theirs may.
	headerGroup = "X-RegistriesBB-Group"
	// headerKey is the database's encryption key, to be shown its secrets.
	headerKey = "X-RegistriesBB-EncryptionKey"
)

const (
	subjectPeople = "people"
	subjectAnyone = "anyone"
)

// caller is who a request is from.
type caller struct {
	subject string // client:<id>, people, person:<id>, anyone; "" for an administrator
	known   *known // who they are here, if they were provisioned
	actor   string // as the log names it
	name    string
	admin   bool

	person      string // the citizen themselves, by their number
	reader      string // somebody at the calling system
	readerName  string
	institution string
	basis       string
	consent     string
	key         string
	about       string
	group       string
	consented   consented
}

// request is what a handler gets.
type request struct {
	*http.Request
	w http.ResponseWriter
	caller
}

func (r request) param(name string) string {
	v := chi.URLParam(r.Request, name)
	if r.URL.RawPath != "" { // then chi gives it as it was sent
		if plain, err := url.PathUnescape(v); err == nil {
			return plain
		}
	}
	return v
}

// decode reads one JSON value. Numbers stay as they were written.
func decode(from io.Reader, dst any) error {
	d := json.NewDecoder(from)
	d.UseNumber()
	d.DisallowUnknownFields()
	err := d.Decode(dst)
	if err == nil {
		if _, more := d.Token(); !errors.Is(more, io.EOF) {
			err = errors.New("there is more than one JSON value")
		}
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return problem{status: http.StatusRequestEntityTooLarge, code: "TOO_LARGE", message: "the body is too large"}
	}
	if err != nil {
		return problem{status: http.StatusBadRequest, code: "INVALID_BODY", message: "the body is not what this address takes: " + strings.TrimPrefix(err.Error(), "json: ")}
	}
	return nil
}

func (r request) read(dst any) error { return decode(r.Body, dst) }

// problem is a request that is answered with what is wrong with it.
type problem struct {
	status        int
	code, message string
	details       any
}

func (p problem) Error() string { return p.message }

func invalid(message string) error {
	return problem{status: http.StatusBadRequest, code: "INVALID", message: message}
}

func conflict(code, message string) error {
	return problem{status: http.StatusConflict, code: code, message: message}
}

func forbidden(message string) error {
	return problem{status: http.StatusForbidden, code: "FORBIDDEN", message: message}
}

func missing(what string) error {
	return problem{status: http.StatusNotFound, code: "NOT_FOUND", message: "no such " + what}
}

// raw is an answer that is not JSON.
type raw struct {
	kind, name string
	body       []byte
}

// status is an answer other than 200.
type status struct {
	code int
	body any
}

type handler func(r request) (any, error)

func (g *registries) answer(r request, h handler) {
	out, err := h(r)
	var p problem
	var v errValue
	switch {
	case errors.As(err, &p):
		if p.details == nil {
			blocksdk.Fail(r.w, p.status, p.code, p.message)
			return
		}
		blocksdk.Answer(r.w, p.status, map[string]any{"error": p.message, "code": p.code, "details": p.details})
	case errors.As(err, &v):
		blocksdk.Answer(r.w, http.StatusBadRequest, map[string]any{"error": v.Error(), "code": "INVALID", "details": []errValue{v}})
	case err != nil:
		blocksdk.Broken(r.w, r.Request, err)
	default:
		switch out := out.(type) {
		case raw:
			h := r.w.Header()
			h.Set("Content-Type", out.kind)
			h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
			if out.name != "" {
				h.Set("Content-Disposition", disposition(out.name))
			}
			_, _ = r.w.Write(out.body)
		case status:
			if out.body == nil {
				r.w.WriteHeader(out.code)
				return
			}
			blocksdk.Answer(r.w, out.code, out.body)
		default:
			blocksdk.Answer(r.w, http.StatusOK, out)
		}
	}
}

// route lets through a system whose key has the permission, an administrator of
// the workspace that runs the block, and, to the data of a database that is
// open to them, a person with their own token or anyone at all.
func (g *registries) route(permission string, h handler) http.HandlerFunc {
	byKey := g.For(permission, func(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
		who := caller{subject: "client:" + c.ID, actor: c.Actor(), name: c.Name}
		if err := who.fill(r); err != nil {
			g.answer(request{r, w, who}, func(request) (any, error) { return nil, err })
			return
		}
		if token := r.Header.Get(headerPerson); token != "" {
			var err error
			if who.person, err = g.personOf(r, token); err != nil {
				g.answer(request{r, w, who}, func(request) (any, error) { return nil, err })
				return
			}
			who.subject, who.reader, who.readerName = subjectPeople, who.person, ""
			if who.known, err = g.someone(r.Context(), g.DB(), byExternalID, who.person); err != nil {
				g.answer(request{r, w, who}, func(request) (any, error) { return nil, err })
				return
			}
		}
		g.answer(request{r, w, who}, h)
	})
	var bySignIn http.HandlerFunc
	if g.HasAdmins() {
		signedIn := func(w http.ResponseWriter, r *http.Request, a appsdk.Caller) {
			who := caller{actor: "user:" + a.UserID, name: a.Name}
			err := who.fill(r)
			who.admin, who.reader, who.readerName, who.key = a.IsAdmin(), a.UserID, a.Name, ""
			if err == nil && !who.admin {
				// Anybody else of the workspace is who was provisioned under their address.
				who.known, err = g.someone(r.Context(), g.DB(), byUserName, a.Email)
				if err == nil && who.known == nil {
					err = forbidden("nobody was provisioned here as " + a.Email)
				}
				if err == nil {
					who.subject = prefixPerson + who.known.id
				}
			}
			if err != nil {
				g.answer(request{r, w, who}, func(request) (any, error) { return nil, err })
				return
			}
			g.answer(request{r, w, who}, h)
		}
		bySignIn = g.ForAdmin(signedIn)
		if permission == permData {
			bySignIn = g.ForMember(signedIn)
		}
	}
	return func(w http.ResponseWriter, r *http.Request) {
		key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch {
		case key == "" && permission == permData && strings.HasPrefix(r.URL.Path, "/data/"):
			// An open database has a limit of its own, so that one that is asked too
			// much does not take the others with it.
			anyone := request{r, w, caller{subject: subjectAnyone, actor: "anonymous", name: "Anonymous"}}
			if !g.within(anyone, subjectAnyone, `SELECT d.id::text FROM databases d JOIN grants g ON g.database_id = d.id AND g.subject = 'anyone'
				WHERE lower(d.code) = lower($1) AND d.deleted_at IS NULL AND d.classification = 'open'`, anyone.param("registryName")) {
				return
			}
			g.answer(anyone, h)
		case bySignIn != nil && key != "" && !strings.HasPrefix(key, "blk_"):
			bySignIn(w, r)
		default:
			byKey(w, r)
		}
	}
}

// within counts a request without a key in the limit of the one thing that it
// asks for, which sql finds the id of, and answers it when that is over. What
// is not there has one limit for all.
func (g *registries) within(r request, kind, sql string, arg any) bool {
	var id string
	if err := g.DB().QueryRow(r.Context(), sql, arg).Scan(&id); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		blocksdk.Broken(r.w, r.Request, err)
		return false
	}
	if !g.Within(blocksdk.Client{ID: kind + ":" + id}) {
		blocksdk.TooMany(r.w)
		return false
	}
	return true
}

func (c *caller) fill(r *http.Request) error {
	for header, to := range map[string]*string{headerReader: &c.reader, headerName: &c.readerName, headerBasis: &c.basis, headerConsent: &c.consent, headerKey: &c.key,
		headerPersonAbout: &c.about, headerGroup: &c.group} {
		if *to = strings.TrimSpace(r.Header.Get(header)); len(*to) > 500 || !utf8.ValidString(*to) {
			return invalid(header + " is at most 500 characters of UTF-8")
		}
	}
	if member := strings.Split(r.Header.Get(headerMediator), "/"); len(member) == 4 && len(r.Header.Get(headerMediator)) <= 500 {
		c.institution = strings.Join(member[:3], "/")
	} else if r.Header.Get(headerMediator) != "" {
		return invalid(headerMediator + " is INSTANCE/CLASS/MEMBER/SUBSYSTEM")
	}
	return nil
}

func (g *registries) personOf(r *http.Request, token string) (string, error) {
	if !g.identity.set() {
		return "", problem{status: http.StatusServiceUnavailable, code: "NO_IDENTITY", message: "this block was not given an Identity block to check the token at"}
	}
	person, err := g.identity.whose(r.Context(), token)
	if err == nil && person == "" {
		slog.WarnContext(r.Context(), "a person's token was refused")
		err = problem{status: http.StatusUnauthorized, code: "NOT_AUTHENTICATED", message: headerPerson + " is not known, has run out, or is without the scope registries"}
	}
	return person, err
}

// scope is a part of a database: which fields, which of those only masked, and
// which records.
type scope struct {
	Fields []int   `json:"fields"` // nil is all
	Masked []int   `json:"masked"`
	Filter *Filter `json:"filter"`
}

// named is a scope as people write it, with names for fields.
type named struct {
	Fields []string `json:"fields"`
	Masked []string `json:"masked"`
	Filter *Filter  `json:"filter"`
}

func (n named) bind(fields map[int]placed) (scope, error) {
	ids := func(names []string) ([]int, error) {
		out := []int{}
		for _, name := range names {
			found := false
			for id, p := range fields {
				if p.name() == strings.TrimPrefix(name, "/") {
					out, found = append(out, id), true
				}
			}
			if !found {
				return nil, invalid("there is no field " + name)
			}
		}
		slices.Sort(out)
		return out, nil
	}
	var s scope
	var err error
	if n.Fields != nil {
		if s.Fields, err = ids(n.Fields); err != nil {
			return s, err
		}
	}
	if s.Masked, err = ids(n.Masked); err != nil {
		return s, err
	}
	if n.Filter != nil {
		if err := n.Filter.bind(fields, 0); err != nil {
			return s, invalid("filter: " + err.Error())
		}
		s.Filter = n.Filter
	}
	return s, nil
}

func (s scope) named(fields map[int]placed) named {
	names := func(ids []int) []string {
		out := []string{}
		for _, id := range ids {
			if p, ok := fields[id]; ok {
				out = append(out, p.name())
			}
		}
		slices.Sort(out)
		return out
	}
	n := named{Masked: names(s.Masked), Filter: s.Filter}
	if s.Fields != nil {
		n.Fields = names(s.Fields)
	}
	return n
}

// of is what a scope leaves of a group of fields.
func (s scope) of(group *Field, whole bool) *Field {
	out := *group
	out.Properties = map[string]*Field{}
	for name, f := range group.Properties {
		all := whole || s.Fields == nil || slices.Contains(s.Fields, f.ID)
		one := *f
		switch {
		case slices.Contains(s.Masked, f.ID):
			if !all {
				continue
			}
			one = *f.hidden()
		case f.isGroup():
			one = *s.of(f, all)
			if len(one.Properties) == 0 {
				continue
			}
		case f.Items != nil && f.Items.isGroup():
			one.Items = s.of(f.Items, all)
			if len(one.Items.Properties) == 0 {
				continue
			}
			one.partial = f.partial || shows(one.Items) < shows(f.Items)
		case !all:
			continue
		}
		out.Properties[name] = &one
	}
	return &out
}

// marked is a group of a version with what is known of its fields by now: what
// was found to be personal or a secret later is so in the older versions too.
func (d *database) marked(group *Field) *Field {
	out := *group
	out.Properties = map[string]*Field{}
	for name, f := range group.Properties {
		one := *f
		if f.isGroup() {
			one = *d.marked(f)
		}
		if f.Items != nil && f.Items.isGroup() {
			one.Items = d.marked(f.Items)
		}
		if now, ok := d.fields[f.ID]; ok {
			one.PersonalData = f.PersonalData || now.PersonalData
			one.PersonalDataID = f.PersonalDataID || now.PersonalDataID
			one.Secret = f.Secret || now.Secret
		}
		out.Properties[name] = &one
	}
	return &out
}

// hidden is a masked field. What is in it is masked too, so that nobody
// searches or orders by it.
func (f *Field) hidden() *Field {
	out := *f
	out.masked = true
	if f.Properties != nil {
		out.Properties = map[string]*Field{}
		for name, one := range f.Properties {
			out.Properties[name] = one.hidden()
		}
	}
	if f.Items != nil {
		out.Items = f.Items.hidden()
	}
	return &out
}

// public is what of a group anyone may see: nothing personal and no secrets.
func public(group *Field) *Field {
	out := *group
	out.Properties = map[string]*Field{}
	for name, f := range group.Properties {
		if f.PersonalData || f.PersonalDataID || f.Secret {
			continue
		}
		one := *f
		if f.isGroup() {
			one = *public(f)
		}
		if f.Items != nil && f.Items.isGroup() {
			one.Items = public(f.Items)
		}
		out.Properties[name] = &one
	}
	return &out
}

// shows counts the fields that a view has in full.
func shows(group *Field) int {
	n := 0
	for _, f := range group.Properties {
		if !f.masked {
			n++
		}
		n += shows(f)
		if f.Items != nil {
			n += shows(f.Items)
		}
	}
	return n
}

// kinds are the services that every database has. A service's place here is its
// number in GovStack's API, so a new one goes to the end. GovStack's names for them are data-create and so on.
var kinds = []string{"list", "read", "exists", "read-value", "create", "create-entries", "update", "update-entries", "update-or-create",
	"validate", "delete", "archive", "schema", "export", "upload", "download", "delete-entries", "related"}

var serviceName = regexp.MustCompile(`^[a-z][a-z0-9-]{1,59}$`)

func writes(kind string) bool {
	return !slices.Contains([]string{"list", "read", "exists", "read-value", "schema", "export", "download", "related"}, kind)
}

// service is one way to use a database, as it was set up.
type service struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	Visible     bool   `json:"visible"`
	Deleted     bool   `json:"-"`
	scope
}

func (g *registries) services(r request, db querier, id int64) (map[string]service, error) {
	all := map[string]service{}
	for _, k := range kinds {
		all["data-"+k] = service{Name: "data-" + k, Kind: k, Visible: true}
	}
	rows, err := db.Query(r.Context(), `SELECT name, kind, description, visible, deleted, fields, masked, filter FROM services WHERE database_id = $1`, id)
	if err != nil {
		return nil, err
	}
	changed, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (service, error) {
		var s service
		return s, row.Scan(&s.Name, &s.Kind, &s.Description, &s.Visible, &s.Deleted, &s.Fields, &s.Masked, &s.Filter)
	})
	for _, s := range changed {
		all[s.Name] = s
	}
	return all, err
}

// grant is what somebody may do with a database.
type grant struct {
	Subject  string
	Services []string
	Own      bool
	Role     string
	Personal string
	// Consent is the agreement at the Consent block that a person has to have
	// agreed to before their records are used by this grant.
	Consent string
	scope

	// within is a second grant that has to allow it too: what a system may do for
	// its staff, beside what the one who is there may.
	within *grant
}

func scanGrant(row pgx.CollectableRow) (grant, error) {
	var a grant
	return a, row.Scan(&a.Subject, &a.Services, &a.Own, &a.Fields, &a.Masked, &a.Filter, &a.Role, &a.Personal, &a.Consent)
}

// view is what of a group of fields a grant shows.
func (a *grant) view(group *Field) *Field {
	out := minimized(a.of(group, false), a.Personal)
	if a.Subject == subjectAnyone {
		out = public(out)
	}
	if a.within != nil {
		out = a.within.view(out)
	}
	return out
}

func (a *grant) filters() []*Filter {
	var out []*Filter
	for one := a; one != nil; one = one.within {
		if one.Filter != nil {
			out = append(out, one.Filter)
		}
	}
	return out
}

// consents are the agreements that are needed, seldom more than one.
func (a *grant) consents() []string {
	var out []string
	for one := a; one != nil; one = one.within {
		if one.Consent != "" && !slices.Contains(out, one.Consent) {
			out = append(out, one.Consent)
		}
	}
	return out
}

const (
	// rights are the grants with what their roles say.
	rights = `(SELECT g.database_id, g.subject, CASE WHEN g.role IS NULL THEN coalesce(g.asked, g.services) ELSE r.services END AS services, g.own, g.fields, g.masked, g.filter,
		coalesce(g.role, '') AS role, coalesce(r.personal, 'show') AS personal, g.consent FROM grants g LEFT JOIN roles r ON r.code = g.role) g`
	grantColumns = `subject, services, own, fields, masked, filter, role, personal, consent`
	// everyService in a grant is all there are, now and later, and not
	// serviceManage.
	everyService = "*"
	// serviceManage lets a system change the database itself.
	serviceManage = "manage"
)

// granted finds the grant by which one of several subjects uses a service, nil
// when there is none. What is said of somebody themselves comes before what is
// said of a group of theirs, and that before what is said of everybody.
func (g *registries) granted(r request, db querier, d *database, name string, subjects []string) (*grant, error) {
	by := []string{name}
	if name != serviceManage { // it is no service, and is granted by its name
		by = append(by, everyService)
	}
	rows, err := db.Query(r.Context(), `SELECT `+grantColumns+` FROM `+rights+` WHERE database_id = $1 AND subject = ANY ($2) AND services && $3 ORDER BY subject`,
		d.ID, subjects, by)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, scanGrant)
	if err != nil {
		return nil, err
	}
	var groups []*grant
	var self, everybody *grant
	for i := range all {
		switch {
		case strings.HasPrefix(all[i].Subject, prefixGroup):
			groups = append(groups, &all[i])
		case all[i].Subject == subjectPeople || all[i].Subject == subjectAnyone:
			if everybody == nil || all[i].Subject == subjectPeople {
				everybody = &all[i]
			}
		default:
			self = &all[i]
		}
	}
	switch {
	case self != nil:
		return self, nil
	case len(groups) == 1:
		return groups[0], nil
	case len(groups) > 1:
		// Each shows other fields of other records, and to join them would show
		// what none of them does.
		return nil, conflict("WHICH_GROUP", headerGroup+" says as a member of which group: more than one of them may use "+name)
	}
	return everybody, nil
}

// allowed finds the grant by which a caller uses a service, nil when there is
// none.
func (g *registries) allowed(r request, db querier, d *database, name string) (*grant, error) {
	if r.admin {
		return &grant{}, nil
	}
	if name == serviceManage {
		// Nobody manages a database because it is open, or as a member of a group.
		return g.granted(r, db, d, name, []string{r.subject})
	}
	if r.subject == subjectAnyone && d.Classification != "open" { // one that was and is not any more is read by nobody because of it
		return nil, nil
	}
	subjects, err := r.known.as(r.group)
	if err != nil {
		return nil, err
	}
	if r.known == nil || r.group == "" {
		subjects = append(subjects, r.subject)
	}
	if d.Classification == "open" {
		subjects = append(subjects, subjectAnyone)
	}
	a, err := g.granted(r, db, d, name, subjects)
	id, isClient := strings.CutPrefix(r.subject, prefixClient)
	if err != nil || a != nil && a.Subject != subjectAnyone || !isClient || r.reader == "" {
		return a, err
	}
	// A system without a grant of its own for this can have one for its staff:
	// then whoever it says is there uses it, as far as both may.
	staff, err := g.granted(r, db, d, name, []string{prefixStaff + id})
	if err != nil || staff == nil {
		return a, err
	}
	who, err := g.someone(r.Context(), db, byUserName, r.reader)
	if err != nil {
		return nil, err
	}
	if who == nil {
		return a, nil
	}
	if subjects, err = who.as(r.group); err != nil {
		return nil, err
	}
	theirs, err := g.granted(r, db, d, name, subjects)
	if err != nil || theirs == nil {
		return a, err
	}
	theirs.within = staff
	return theirs, nil
}

// as are the subjects that somebody is, or only the group that they name.
func (k *known) as(group string) ([]string, error) {
	if k == nil || group == "" {
		return k.subjects(), nil
	}
	i := slices.IndexFunc(k.groups, func(m membership) bool { return strings.EqualFold(m.Name, group) || m.ID == group })
	if i < 0 {
		return nil, forbidden(headerGroup + " names a group that this person is not in")
	}
	return []string{prefixGroup + k.groups[i].ID}, nil
}

func (g *registries) listServices(r request) (any, error) {
	d, err := g.managed(r, g.DB(), lockNone)
	if err != nil {
		return nil, err
	}
	all, err := g.services(r, g.DB(), d.ID)
	if err != nil {
		return nil, err
	}
	used, err := g.used(r, d.ID)
	if err != nil {
		return nil, err
	}
	type line struct {
		service
		named
		Used int64 `json:"usedCount"`
	}
	out := []line{}
	for _, name := range slices.Sorted(maps.Keys(all)) {
		if s := all[name]; !s.Deleted {
			out = append(out, line{s, s.named(d.fields), used[name]})
		}
	}
	return map[string]any{"services": out}, nil
}

func (g *registries) used(r request, id int64) (map[string]int64, error) {
	rows, err := g.DB().Query(r.Context(), `SELECT service, sum(calls)::bigint FROM usage WHERE database_id = $1 GROUP BY service`, id)
	if err != nil {
		return nil, err
	}
	used := map[string]int64{}
	var name string
	var n int64
	_, err = pgx.ForEachRow(rows, []any{&name, &n}, func() error { used[name] = n; return nil })
	return used, err
}

// saveService hides or limits a service that every database has, or makes one
// more: a copy of another, with its own fields and records.
func (g *registries) saveService(r request) (any, error) {
	name := r.param("service")
	var body struct {
		Kind        string `json:"kind"`
		Description string `json:"description"`
		Visible     *bool  `json:"visible"`
		named
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	generic, isGeneric := strings.CutPrefix(name, "data-")
	isGeneric = isGeneric && slices.Contains(kinds, generic)
	kind := body.Kind
	if isGeneric && kind == "" {
		kind = generic
	}
	switch {
	case isGeneric && kind != generic:
		return nil, invalid(name + " is of the kind " + generic)
	case !isGeneric && (!serviceName.MatchString(name) || strings.HasPrefix(name, "data-") || name == serviceManage):
		return nil, invalid("a service's name is lower-case Latin letters, digits and hyphens, and does not start with data-")
	case !slices.Contains(kinds, kind):
		return nil, invalid("kind is one of " + strings.Join(kinds, ", "))
	case !isGeneric && slices.Contains([]string{"read-value", "upload", "download", "schema", "export", "related"}, kind):
		return nil, invalid("there is no copy of " + kind)
	case len(body.Description) > 2000:
		return nil, invalid("the description is too long")
	}
	var s scope
	err := g.change(r, "service.save", map[string]any{"service": name}, func(tx pgx.Tx, d *database) error {
		var err error
		if s, err = body.bind(d.fields); err != nil {
			return err
		}
		_, err = tx.Exec(r.Context(), `INSERT INTO services (database_id, name, kind, description, visible, fields, masked, filter) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (database_id, name) DO UPDATE SET kind = $3, description = $4, visible = $5, deleted = false, fields = $6, masked = $7, filter = $8`,
			d.ID, name, kind, body.Description, body.Visible == nil || *body.Visible, s.Fields, s.Masked, s.Filter)
		return err
	})
	if err != nil {
		return nil, err
	}
	return g.listServices(r)
}

func (g *registries) deleteService(r request) (any, error) {
	name := r.param("service")
	err := g.change(r, "service.delete", map[string]any{"service": name}, func(tx pgx.Tx, d *database) error {
		all, err := g.services(r, tx, d.ID)
		if err != nil {
			return err
		}
		s, ok := all[name]
		if !ok || s.Deleted {
			return missing("service")
		}
		if name == "data-"+s.Kind {
			_, err = tx.Exec(r.Context(), `INSERT INTO services (database_id, name, kind, deleted) VALUES ($1, $2, $3, true)
				ON CONFLICT (database_id, name) DO UPDATE SET deleted = true`, d.ID, name, s.Kind)
			return err
		}
		_, err = tx.Exec(r.Context(), `DELETE FROM services WHERE database_id = $1 AND name = $2`, d.ID, name)
		return err
	})
	return status{code: http.StatusNoContent}, err
}

type grantAnswer struct {
	Subject  string   `json:"subject"`
	Name     string   `json:"name,omitempty"`
	Services []string `json:"services"`
	Role     string   `json:"role,omitempty"`
	Consent  string   `json:"consent,omitempty"`
	Own      bool     `json:"own"`
	named
}

func (g *registries) listGrants(r request) (any, error) {
	d, err := g.managed(r, g.DB(), lockNone)
	if err != nil {
		return nil, err
	}
	rows, err := g.DB().Query(r.Context(), `SELECT coalesce(c.name, p.user_name, m.name, ''), g.subject, g.services, g.own, g.fields, g.masked, g.filter, g.role, g.consent FROM `+rights+`
		LEFT JOIN block_clients c ON g.subject IN ('client:' || c.id::text, 'staff:' || c.id::text)
		LEFT JOIN people p ON g.subject = 'person:' || p.id::text LEFT JOIN groups m ON g.subject = 'group:' || m.id::text
		WHERE g.database_id = $1 ORDER BY g.subject`, d.ID)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (grantAnswer, error) {
		var a grantAnswer
		var s scope
		err := row.Scan(&a.Name, &a.Subject, &a.Services, &a.Own, &s.Fields, &s.Masked, &s.Filter, &a.Role, &a.Consent)
		a.named = s.named(d.fields)
		return a, err
	})
	return map[string]any{"grants": all}, err
}

// holders says what a grant can be for, and where it is known.
var holders = map[string]struct{ what, there string }{
	prefixClient: {"key", `SELECT EXISTS (SELECT FROM block_clients WHERE id::text = $1 AND revoked_at IS NULL)`},
	prefixStaff:  {"key", `SELECT EXISTS (SELECT FROM block_clients WHERE id::text = $1 AND revoked_at IS NULL)`},
	prefixPerson: {"person", `SELECT EXISTS (SELECT FROM people WHERE id::text = $1)`},
	prefixGroup:  {"group", `SELECT EXISTS (SELECT FROM groups WHERE id::text = $1)`},
}

func (g *registries) saveGrant(r request) (any, error) {
	subject := r.param("subject")
	var body struct {
		Services []string `json:"services"`
		// Role is a set of services that is said elsewhere, in place of services.
		Role    string `json:"role"`
		Consent string `json:"consent"`
		Own     bool   `json:"own"`
		named
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	kind, id, _ := strings.Cut(subject, ":")
	holder, isHolder := holders[kind+":"]
	everybody := subject == subjectPeople || subject == subjectAnyone
	switch {
	case !isHolder && !everybody:
		return nil, invalid("a grant is for client:<the id of a key>, staff:<the id of a key>, person:<id>, group:<id>, people or anyone")
	case (len(body.Services) == 0) == (body.Role == ""):
		return nil, invalid("a grant has services, which may be used, * for all, or a role that says them")
	case body.Role != "" && subject == subjectAnyone:
		return nil, invalid("a role can change, so anyone is given services one by one")
	case body.Own && subject != subjectPeople:
		return nil, invalid("own is for people: only they have records about themselves")
	case body.Consent != "" && everybody:
		return nil, invalid("a consent is for a system, a person or a group that uses others' records")
	case len(body.Consent) > 200:
		return nil, invalid("consent is the number of an agreement at the Consent block")
	case body.Consent != "" && !g.consents.set():
		return nil, conflict("NO_CONSENT_BLOCK", "this block was not given a Consent block to ask, CONSENT_URL")
	}
	err := g.change(r, "grant.save", map[string]any{"subject": subject, "services": body.Services, "role": body.Role, "consent": body.Consent}, func(tx pgx.Tx, d *database) error {
		if isHolder {
			var there bool
			if err := tx.QueryRow(r.Context(), holder.there, id).Scan(&there); err != nil {
				return err
			}
			if !there {
				return missing(holder.what)
			}
		}
		all, err := g.services(r, tx, d.ID)
		if err != nil {
			return err
		}
		for _, name := range body.Services {
			s, ok := all[name]
			switch {
			case name == serviceManage && kind+":" == prefixClient && body.Consent == "":
			case name == serviceManage:
				return invalid("only a key is given manage, and without a consent")
			case name == everyService && everybody:
				return invalid("name the services that " + subject + " may use, one by one")
			case name == everyService:
			case !ok || s.Deleted:
				return invalid("there is no service " + name)
			case subject == subjectAnyone && writes(s.Kind):
				return invalid("anyone can only read")
			}
		}
		var role *string
		if body.Role != "" {
			var there bool
			if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT FROM roles WHERE code = $1)`, body.Role).Scan(&there); err != nil {
				return err
			}
			if !there {
				return missing("role")
			}
			role = &body.Role
		}
		if subject == subjectAnyone && d.Classification != "open" {
			return conflict("NOT_OPEN", "only a database that is classified as open is read by anyone")
		}
		s, err := body.bind(d.fields)
		if err != nil {
			return err
		}
		// Where the services are said says who reads them: see the migration.
		plain, asked := body.Services, []string(nil)
		if body.Consent != "" && role == nil {
			plain, asked = []string{}, body.Services
		}
		if plain == nil {
			plain = []string{}
		}
		_, err = tx.Exec(r.Context(), `INSERT INTO grants (database_id, subject, services, own, fields, masked, filter, role, consent, asked) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			ON CONFLICT (database_id, subject) DO UPDATE SET services = $3, own = $4, fields = $5, masked = $6, filter = $7, role = $8, consent = $9, asked = $10`,
			d.ID, subject, plain, body.Own, s.Fields, s.Masked, s.Filter, role, body.Consent, asked)
		return err
	})
	if err != nil {
		return nil, err
	}
	return g.listGrants(r)
}

func (g *registries) deleteGrant(r request) (any, error) {
	subject := r.param("subject")
	err := g.change(r, "grant.delete", map[string]any{"subject": subject}, func(tx pgx.Tx, d *database) error {
		tag, err := tx.Exec(r.Context(), `DELETE FROM grants WHERE database_id = $1 AND subject = $2`, d.ID, subject)
		if err == nil && tag.RowsAffected() == 0 {
			err = missing("grant")
		}
		return err
	})
	return status{code: http.StatusNoContent}, err
}

func number(raw string) (int64, error) {
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, invalid("it is not a number: " + raw)
	}
	return n, nil
}
