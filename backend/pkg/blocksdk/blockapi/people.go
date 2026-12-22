/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package blockapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// People and groups come here by SCIM 2.0 (RFC 7644), which OpenIAM and other
// identity management systems speak. A person's groups are their privileges: the
// block says what a group may do.

const (
	scimUser    = "urn:ietf:params:scim:schemas:core:2.0:User"
	scimGroup   = "urn:ietf:params:scim:schemas:core:2.0:Group"
	scimList    = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	scimError   = "urn:ietf:params:scim:api:messages:2.0:Error"
	scimPatch   = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	scimService = "urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"
	scimKind    = "urn:ietf:params:scim:schemas:core:2.0:ResourceType"
)

type scimName struct {
	Formatted  string `json:"formatted,omitempty"`
	FamilyName string `json:"familyName,omitempty"`
	GivenName  string `json:"givenName,omitempty"`
}

type scimEmail struct {
	Value   string `json:"value"`
	Type    string `json:"type,omitempty"`
	Primary bool   `json:"primary,omitempty"`
}

type scimRef struct {
	Value   string `json:"value"`
	Display string `json:"display,omitempty"`
	Ref     string `json:"$ref,omitempty"`
	Type    string `json:"type,omitempty"`
}

type scimMeta struct {
	ResourceType string    `json:"resourceType"`
	Created      time.Time `json:"created"`
	LastModified time.Time `json:"lastModified"`
	Location     string    `json:"location"`
}

// flag takes "true" for true as well, as some systems send it.
type flag bool

func (f *flag) UnmarshalJSON(b []byte) error {
	switch strings.ToLower(strings.Trim(string(b), `"`)) {
	case "true":
		*f = true
	case "false":
		*f = false
	default:
		return errors.New("active is true or false")
	}
	return nil
}

type scimPerson struct {
	Schemas     []string    `json:"schemas"`
	ID          string      `json:"id"`
	ExternalID  string      `json:"externalId,omitempty"`
	UserName    string      `json:"userName"`
	Name        *scimName   `json:"name,omitempty"`
	DisplayName string      `json:"displayName,omitempty"`
	Emails      []scimEmail `json:"emails,omitempty"`
	Active      *flag       `json:"active"`
	Groups      []scimRef   `json:"groups"`
	Meta        *scimMeta   `json:"meta"`
}

type scimGroupOf struct {
	Schemas     []string  `json:"schemas"`
	ID          string    `json:"id"`
	ExternalID  string    `json:"externalId,omitempty"`
	DisplayName string    `json:"displayName"`
	Members     []scimRef `json:"members"`
	Meta        *scimMeta `json:"meta"`
}

// personal is what is kept of a person only sealed.
type personal struct {
	Name        *scimName   `json:"name,omitempty"`
	DisplayName string      `json:"displayName,omitempty"`
	Emails      []scimEmail `json:"emails,omitempty"`
}

// scim answers as SCIM has it, also when something is wrona.
func (a API) scim(h Handler) http.HandlerFunc {
	return a.Route(a.PeoplePermission, func(r Request) (any, error) {
		out, err := h(r)
		var p Problem
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			err = Conflict("uniqueness", "the name is taken")
		}
		code := http.StatusOK
		if errors.As(err, &p) {
			body := map[string]any{"schemas": []string{scimError}, "status": strconv.Itoa(p.Status), "detail": p.Message}
			if p.Status == http.StatusConflict {
				body["scimType"] = "uniqueness"
			}
			code, out, err = p.Status, body, nil
		}
		if err != nil {
			return nil, err
		}
		if s, is := out.(Status); is {
			code, out = s.Code, s.Body
		}
		r.W.Header().Set("Content-Type", "application/scim+json")
		r.W.WriteHeader(code)
		if out != nil {
			_, _ = r.W.Write(Encode(out))
		}
		return Sent{}, nil
	})
}

var scimFilter = regexp.MustCompile(`(?i)^\s*(userName|displayName|externalId|id)\s+eq\s+"((?:[^"\\]|\\.)*)"\s*$`)

// scimPage reads what of a list is wanted: a condition on one column, and where
// to begin.
func scimPage(r Request, columns map[string]string) (where string, arg any, start, count int, err error) {
	q := r.URL.Query()
	where, arg, start, count = "$1::text IS NULL", nil, 1, 100
	if text := q.Get("filter"); text != "" {
		found := scimFilter.FindStringSubmatch(text)
		column := ""
		if found != nil {
			column = columns[strings.ToLower(found[1])]
		}
		if column == "" {
			return "", nil, 0, 0, Invalid(`filter is like userName eq "bat"`)
		}
		var value string
		if err := json.Unmarshal([]byte(`"`+found[2]+`"`), &value); err != nil {
			return "", nil, 0, 0, Invalid("filter has a text that is not one")
		}
		where, arg = "lower("+column+") = lower($1::text)", value
	}
	for name, to := range map[string]*int{"startIndex": &start, "count": &count} {
		if text := q.Get(name); text != "" {
			if *to, err = strconv.Atoi(text); err != nil {
				return "", nil, 0, 0, Invalid(name + " is a number")
			}
		}
	}
	return where, arg, max(start, 1), min(max(count, 0), 200), nil
}

func (a API) listPeople(r Request) (any, error) {
	where, arg, start, count, err := scimPage(r, map[string]string{"username": "user_name", "externalid": "external_id", "id": "id::text"})
	if err != nil {
		return nil, err
	}
	return a.scimList(r, "people", where, arg, start, count, func(id string) (any, error) { return a.showPerson(r.Context(), a.DB(), id) })
}

func (a API) scimList(r Request, table, where string, arg any, start, count int, one func(string) (any, error)) (any, error) {
	var total int
	if err := a.DB().QueryRow(r.Context(), `SELECT count(*) FROM `+table+` WHERE `+where, arg).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := a.DB().Query(r.Context(), `SELECT id FROM `+table+` WHERE `+where+` ORDER BY created_at, id OFFSET $2 LIMIT $3`, arg, start-1, count)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	all := []any{}
	for _, id := range ids {
		v, err := one(id)
		if err != nil {
			return nil, err
		}
		all = append(all, v)
	}
	return map[string]any{"schemas": []string{scimList}, "totalResults": total, "startIndex": start, "itemsPerPage": len(all), "Resources": all}, nil
}

func (a API) showPerson(ctx context.Context, db Querier, id string) (*scimPerson, error) {
	p := &scimPerson{Schemas: []string{scimUser}, Active: new(flag), Meta: &scimMeta{ResourceType: "User"}}
	var sealed []byte
	err := db.QueryRow(ctx, `SELECT id, external_id, user_name, active, data, created_at, changed_at FROM people WHERE id::text = $1`, id).
		Scan(&p.ID, &p.ExternalID, &p.UserName, (*bool)(p.Active), &sealed, &p.Meta.Created, &p.Meta.LastModified)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, Missing("user")
	}
	if err != nil {
		return nil, err
	}
	var own personal
	if err := a.Unseal(sealed, "person:"+p.ID, &own); err != nil {
		return nil, err
	}
	p.Name, p.DisplayName, p.Emails, p.Meta.Location = own.Name, own.DisplayName, own.Emails, "/scim/v2/Users/"+p.ID
	rows, err := db.Query(ctx, `SELECT g.id, g.name FROM groups g JOIN members m ON m.group_id = g.id WHERE m.person_id = $1 ORDER BY g.name`, p.ID)
	if err != nil {
		return nil, err
	}
	p.Groups, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (scimRef, error) {
		var ref scimRef
		err := row.Scan(&ref.Value, &ref.Display)
		ref.Ref = "/scim/v2/Groups/" + ref.Value
		return ref, err
	})
	return p, err
}

func (a API) readPerson(r Request) (any, error) {
	return a.showPerson(r.Context(), a.DB(), r.Param("id"))
}

// savePerson writes what was sent, for a new person when id is "".
func (a API) savePerson(r Request, tx pgx.Tx, id string, p *scimPerson) (string, error) {
	if p.UserName = strings.TrimSpace(p.UserName); p.UserName == "" || len(p.UserName) > 200 {
		return "", Invalid("a user has a userName, of at most 200 bytes")
	}
	action := "person.changed"
	if id == "" {
		id, action = uuid.NewString(), "person.added"
	}
	active := p.Active == nil || bool(*p.Active)
	if _, err := tx.Exec(r.Context(), `INSERT INTO people (id, user_name, external_id, active, data) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (id) DO UPDATE SET user_name = $2, external_id = $3, active = $4, data = $5, changed_at = now()`,
		id, p.UserName, p.ExternalID, active, a.Seal(Encode(personal{p.Name, p.DisplayName, p.Emails}), "person:"+id)); err != nil {
		return "", err
	}
	return id, blocksdk.Audit(r.Context(), tx, blocksdk.Entry{Actor: r.By.Actor, Action: action, Target: id, Detail: map[string]any{"active": active}})
}

func (a API) addPerson(r Request) (any, error) {
	var p scimPerson
	if err := r.ReadLoose(&p); err != nil {
		return nil, err
	}
	var id string
	err := a.InTx(r.Context(), func(tx pgx.Tx) (err error) {
		id, err = a.savePerson(r, tx, "", &p)
		return err
	})
	if err != nil {
		return nil, err
	}
	out, err := a.showPerson(r.Context(), a.DB(), id)
	return Status{http.StatusCreated, out}, err
}

// lockRow holds a person or a group for this transaction.
func lockRow(r Request, tx pgx.Tx, table string) error {
	var id string
	err := tx.QueryRow(r.Context(), `SELECT id FROM `+table+` WHERE id::text = $1 FOR UPDATE`, r.Param("id")).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Missing(strings.TrimSuffix(table, "s"))
	}
	return err
}

func (a API) replacePerson(r Request) (any, error) {
	var p scimPerson
	if err := r.ReadLoose(&p); err != nil {
		return nil, err
	}
	if err := a.InTx(r.Context(), func(tx pgx.Tx) error {
		if err := lockRow(r, tx, "people"); err != nil {
			return err
		}
		_, err := a.savePerson(r, tx, r.Param("id"), &p)
		return err
	}); err != nil {
		return nil, err
	}
	return a.readPerson(r)
}

type patch struct {
	Operations []struct {
		Op    string          `json:"op"`
		Path  string          `json:"path"`
		Value json.RawMessage `json:"value"`
	} `json:"Operations"`
}

// attributes are what of a person can be changed, by their lower-case names.
var attributes = map[string]string{"username": "userName", "displayname": "displayName", "externalid": "externalId", "active": "active", "emails": "emails", "name": "name",
	"name.formatted": "formatted", "name.familyname": "familyName", "name.givenname": "givenName"}

func (a API) patchPerson(r Request) (any, error) {
	var in patch
	if err := r.ReadLoose(&in); err != nil {
		return nil, err
	}
	if err := a.InTx(r.Context(), func(tx pgx.Tx) error {
		if err := lockRow(r, tx, "people"); err != nil {
			return err
		}
		old, err := a.showPerson(r.Context(), tx, r.Param("id"))
		if err != nil {
			return err
		}
		now := map[string]any{}
		if err := json.Unmarshal(Encode(old), &now); err != nil {
			return err
		}
		set := func(path string, value json.RawMessage, remove bool) error {
			attribute, known := attributes[strings.ToLower(path)]
			if !known {
				return Invalid("the path " + path + " is not one that this block changes")
			}
			at := now
			if strings.Contains(path, ".") {
				name, _ := now["name"].(map[string]any)
				if name == nil {
					name = map[string]any{}
				}
				now["name"], at = name, name
			}
			if remove {
				delete(at, attribute)
				return nil
			}
			var v any
			if err := json.Unmarshal(value, &v); err != nil {
				return Invalid("the value of " + path + " is not valid")
			}
			at[attribute] = v
			return nil
		}
		for _, op := range in.Operations {
			what := strings.ToLower(op.Op)
			if what != "add" && what != "replace" && what != "remove" {
				return Invalid("op is add, replace or remove")
			}
			if op.Path != "" {
				if err := set(op.Path, op.Value, what == "remove"); err != nil {
					return err
				}
				continue
			}
			var several map[string]json.RawMessage
			if what == "remove" || json.Unmarshal(op.Value, &several) != nil {
				return Invalid("without a path, value has the attributes that are changed")
			}
			for path, value := range several {
				if attributes[strings.ToLower(path)] == "" {
					continue // schemas, id and whatever else is not kept here
				}
				if err := set(path, value, false); err != nil {
					return err
				}
			}
		}
		var p scimPerson
		if err := json.Unmarshal(Encode(now), &p); err != nil {
			return Invalid("one of the values is not valid")
		}
		_, err = a.savePerson(r, tx, old.ID, &p)
		return err
	}); err != nil {
		return nil, err
	}
	return a.readPerson(r)
}

func (a API) deletePerson(r Request) (any, error) { return a.deleteScim(r, "people", "person") }
func (a API) deleteGroup(r Request) (any, error)  { return a.deleteScim(r, "groups", "group") }

func (a API) deleteScim(r Request, table, what string) (any, error) {
	return Status{Code: http.StatusNoContent}, a.InTx(r.Context(), func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `DELETE FROM `+table+` WHERE id::text = $1`, r.Param("id"))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return Missing(what)
		}
		return blocksdk.Audit(r.Context(), tx, blocksdk.Entry{Actor: r.By.Actor, Action: what + ".deleted", Target: r.Param("id")})
	})
}

func (a API) listGroups(r Request) (any, error) {
	where, arg, start, count, err := scimPage(r, map[string]string{"displayname": "name", "externalid": "external_id", "id": "id::text"})
	if err != nil {
		return nil, err
	}
	return a.scimList(r, "groups", where, arg, start, count, func(id string) (any, error) { return a.showGroup(r.Context(), a.DB(), id) })
}

func (a API) showGroup(ctx context.Context, db Querier, id string) (*scimGroupOf, error) {
	o := &scimGroupOf{Schemas: []string{scimGroup}, Meta: &scimMeta{ResourceType: "Group"}}
	err := db.QueryRow(ctx, `SELECT id, external_id, name, created_at, changed_at FROM groups WHERE id::text = $1`, id).Scan(&o.ID, &o.ExternalID, &o.DisplayName, &o.Meta.Created, &o.Meta.LastModified)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, Missing("group")
	}
	if err != nil {
		return nil, err
	}
	o.Meta.Location = "/scim/v2/Groups/" + o.ID
	rows, err := db.Query(ctx, `SELECT p.id, p.user_name FROM people p JOIN members m ON m.person_id = p.id WHERE m.group_id = $1 ORDER BY p.user_name`, o.ID)
	if err != nil {
		return nil, err
	}
	o.Members, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (scimRef, error) {
		ref := scimRef{Type: "User"}
		err := row.Scan(&ref.Value, &ref.Display)
		ref.Ref = "/scim/v2/Users/" + ref.Value
		return ref, err
	})
	return o, err
}

func (a API) readGroup(r Request) (any, error) {
	return a.showGroup(r.Context(), a.DB(), r.Param("id"))
}

func (a API) saveGroup(r Request, tx pgx.Tx, id string, o *scimGroupOf) (string, error) {
	if o.DisplayName = strings.TrimSpace(o.DisplayName); o.DisplayName == "" || len(o.DisplayName) > 200 || strings.Contains(o.DisplayName, ",") {
		return "", Invalid("a group has a displayName, of at most 200 bytes and without commas")
	}
	action := "group.changed"
	if id == "" {
		id, action = uuid.NewString(), "group.added"
	}
	if _, err := tx.Exec(r.Context(), `INSERT INTO groups (id, name, external_id) VALUES ($1, $2, $3) ON CONFLICT (id) DO UPDATE SET name = $2, external_id = $3, changed_at = now()`, id, o.DisplayName, o.ExternalID); err != nil {
		return "", err
	}
	members := []string{}
	for _, m := range o.Members {
		if _, err := uuid.Parse(m.Value); err != nil {
			return "", Invalid("there is no user " + m.Value)
		}
		members = append(members, strings.ToLower(m.Value))
	}
	slices.Sort(members)
	members = slices.Compact(members)
	if _, err := tx.Exec(r.Context(), `DELETE FROM members WHERE group_id = $1 AND NOT person_id = ANY ($2::uuid[])`, id, members); err != nil {
		return "", err
	}
	var known int
	if err := tx.QueryRow(r.Context(), `SELECT count(*) FROM people WHERE id = ANY ($1::uuid[])`, members).Scan(&known); err != nil {
		return "", err
	}
	if known != len(members) {
		return "", Invalid("one of the members is not a user here")
	}
	if _, err := tx.Exec(r.Context(), `INSERT INTO members (group_id, person_id) SELECT $1, unnest($2::uuid[]) ON CONFLICT DO NOTHING`, id, members); err != nil {
		return "", err
	}
	return id, blocksdk.Audit(r.Context(), tx, blocksdk.Entry{Actor: r.By.Actor, Action: action, Target: id, Detail: map[string]any{"members": len(members)}})
}

func (a API) addGroup(r Request) (any, error) {
	var o scimGroupOf
	if err := r.ReadLoose(&o); err != nil {
		return nil, err
	}
	var id string
	err := a.InTx(r.Context(), func(tx pgx.Tx) (err error) {
		id, err = a.saveGroup(r, tx, "", &o)
		return err
	})
	if err != nil {
		return nil, err
	}
	out, err := a.showGroup(r.Context(), a.DB(), id)
	return Status{http.StatusCreated, out}, err
}

func (a API) replaceGroup(r Request) (any, error) {
	var o scimGroupOf
	if err := r.ReadLoose(&o); err != nil {
		return nil, err
	}
	if err := a.InTx(r.Context(), func(tx pgx.Tx) error {
		if err := lockRow(r, tx, "groups"); err != nil {
			return err
		}
		_, err := a.saveGroup(r, tx, r.Param("id"), &o)
		return err
	}); err != nil {
		return nil, err
	}
	return a.readGroup(r)
}

var memberPath = regexp.MustCompile(`(?i)^members\[\s*value\s+eq\s+"([^"]+)"\s*\]$`)

func (a API) patchGroup(r Request) (any, error) {
	var in patch
	if err := r.ReadLoose(&in); err != nil {
		return nil, err
	}
	if err := a.InTx(r.Context(), func(tx pgx.Tx) error {
		if err := lockRow(r, tx, "groups"); err != nil {
			return err
		}
		o, err := a.showGroup(r.Context(), tx, r.Param("id"))
		if err != nil {
			return err
		}
		for _, op := range in.Operations {
			what, path := strings.ToLower(op.Op), strings.ToLower(op.Path)
			bad := Invalid("the value of " + op.Path + " is not valid")
			var given scimGroupOf
			switch {
			case what != "add" && what != "replace" && what != "remove":
				return Invalid("op is add, replace or remove")
			case path == "members" && len(op.Value) > 0:
				if json.Unmarshal(op.Value, &given.Members) != nil {
					var one scimRef
					if json.Unmarshal(op.Value, &one) != nil {
						return bad
					}
					given.Members = []scimRef{one}
				}
			case path == "displayname" && json.Unmarshal(op.Value, &given.DisplayName) != nil,
				path == "externalid" && what != "remove" && json.Unmarshal(op.Value, &given.ExternalID) != nil,
				path == "" && json.Unmarshal(op.Value, &given) != nil:
				return bad
			}
			found := memberPath.FindStringSubmatch(op.Path)
			gone := func(m scimRef) bool {
				return found != nil && strings.EqualFold(m.Value, found[1]) || slices.ContainsFunc(given.Members, func(o scimRef) bool { return strings.EqualFold(o.Value, m.Value) })
			}
			switch {
			case what == "remove" && (found != nil || path == "members"):
				if found == nil && len(op.Value) == 0 {
					o.Members = nil
				}
				o.Members = slices.DeleteFunc(o.Members, gone)
			case what == "remove" && path == "externalid":
				o.ExternalID = ""
			case what == "remove" || path != "" && path != "members" && path != "displayname" && path != "externalid":
				return Invalid("the path " + op.Path + " is not one that this block changes")
			default:
				if given.DisplayName != "" {
					o.DisplayName = given.DisplayName
				}
				if given.ExternalID != "" {
					o.ExternalID = given.ExternalID
				}
				if what == "replace" && given.Members != nil {
					o.Members = given.Members
				} else {
					o.Members = append(o.Members, given.Members...)
				}
			}
		}
		_, err = a.saveGroup(r, tx, o.ID, o)
		return err
	}); err != nil {
		return nil, err
	}
	return a.readGroup(r)
}

func (a API) scimConfig(Request) (any, error) {
	no := map[string]any{"supported": false}
	return map[string]any{"schemas": []string{scimService}, "patch": map[string]any{"supported": true}, "bulk": map[string]any{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter": map[string]any{"supported": true, "maxResults": 200}, "changePassword": no, "sort": no, "etag": no,
		"authenticationSchemes": []any{map[string]any{"type": "oauthbearertoken", "name": "Key", "description": "A key of this block with the permission " + a.PeoplePermission}}}, nil
}

func (a API) scimKinds(Request) (any, error) {
	kind := func(name, path, schema string) any {
		return map[string]any{"schemas": []string{scimKind}, "id": name, "name": name, "endpoint": path, "schema": schema}
	}
	all := []any{kind("User", "/Users", scimUser), kind("Group", "/Groups", scimGroup)}
	return map[string]any{"schemas": []string{scimList}, "totalResults": len(all), "startIndex": 1, "itemsPerPage": len(all), "Resources": all}, nil
}

// Person is somebody who was provisioned here, with their groups.
type Person struct {
	ID, UserName, Name string
	Groups             []string
}

// Person is whoever the calling system says is there. That system answers for
// having the right one; the block knows what they may do. db is the transaction
// that the handler is in: with the pool in its place it would hold one
// connection and wait for another.
func (a API) Person(r Request, db Querier) (Person, error) {
	if r.By.Person == "" {
		return Person{}, Invalid(a.PersonHeader + " says which person this is for")
	}
	var p Person
	var sealed []byte
	err := db.QueryRow(r.Context(), `SELECT p.id, p.user_name, p.data, coalesce(array_agg(g.name ORDER BY g.name) FILTER (WHERE g.id IS NOT NULL), '{}') FROM people p
		LEFT JOIN members m ON m.person_id = p.id LEFT JOIN groups g ON g.id = m.group_id WHERE lower(p.user_name) = lower($1) AND p.active GROUP BY p.id`, r.By.Person).Scan(&p.ID, &p.UserName, &sealed, &p.Groups)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, Forbidden("nobody was provisioned here as " + r.By.Person)
	}
	if err != nil {
		return p, err
	}
	var own personal
	if err := a.Unseal(sealed, "person:"+p.ID, &own); err != nil {
		return p, err
	}
	p.Name = own.name(p.UserName)
	return p, nil
}

// name is what to call somebody, or their user name.
func (p personal) name(userName string) string {
	if p.DisplayName != "" {
		return p.DisplayName
	}
	if p.Name != nil {
		if p.Name.Formatted != "" {
			return p.Name.Formatted
		}
		if whole := strings.TrimSpace(p.Name.GivenName + " " + p.Name.FamilyName); whole != "" {
			return whole
		}
	}
	return userName
}

// ProvisioningRoutes adds SCIM at /scim/v2.
func (a API) ProvisioningRoutes() {
	at := func(method, path string, h Handler) { a.Router.Method(method, "/scim/v2"+path, a.scim(h)) }
	at(http.MethodGet, "/ServiceProviderConfig", a.scimConfig)
	at(http.MethodGet, "/ResourceTypes", a.scimKinds)
	at(http.MethodGet, "/Users", a.listPeople)
	at(http.MethodPost, "/Users", a.addPerson)
	at(http.MethodGet, "/Users/{id}", a.readPerson)
	at(http.MethodPut, "/Users/{id}", a.replacePerson)
	at(http.MethodPatch, "/Users/{id}", a.patchPerson)
	at(http.MethodDelete, "/Users/{id}", a.deletePerson)
	at(http.MethodGet, "/Groups", a.listGroups)
	at(http.MethodPost, "/Groups", a.addGroup)
	at(http.MethodGet, "/Groups/{id}", a.readGroup)
	at(http.MethodPut, "/Groups/{id}", a.replaceGroup)
	at(http.MethodPatch, "/Groups/{id}", a.patchGroup)
	at(http.MethodDelete, "/Groups/{id}", a.deleteGroup)
}
