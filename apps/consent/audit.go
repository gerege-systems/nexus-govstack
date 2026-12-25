package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var sorts = map[string]string{"timestamp": "v.id", "schemaName": "v.schema_name", "objectId": "v.object_id", "authorizedByOther": "v.by_other"}

// auditRevisions is every object's history, filtered and sorted as asked.
func (c *consent) auditRevisions(r request) (any, error) {
	offset, limit, err := r.page()
	if err != nil {
		return nil, err
	}
	where := []string{"true"}
	var args []any
	add := func(condition string, value any) {
		args = append(args, value)
		where = append(where, fmt.Sprintf(condition, len(args)))
	}
	if v := r.query("schemaName"); v != "" {
		add(`v.schema_name = $%d`, v)
	}
	if v := r.query("objectId"); v != "" {
		add(`v.object_id = $%d`, v)
	}
	if v := r.query("authorizedByOther"); v != "" {
		add(`strpos(v.by_other, $%d) > 0`, v)
	}
	if r.query("individualId") != "" || r.Header.Get(headerIndividual) != "" {
		individual, err := r.individual()
		if err != nil {
			return nil, err
		}
		add(`v.by_individual = $%d`, individual)
	}
	for name, condition := range map[string]string{"from": `v.at >= $%d`, "to": `v.at < $%d`} {
		if v := r.query(name); v != "" {
			at, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return nil, invalid(name + " must be a time like 2026-12-01T00:00:00Z")
			}
			add(condition, at)
		}
	}
	name, down := strings.CutPrefix(r.query("sort"), "-")
	if name == "" {
		name, down = "timestamp", true
	}
	order, known := sorts[name]
	if !known {
		return nil, invalid("sort must be timestamp, schemaName, objectId or authorizedByOther, with - before it for the other direction")
	}
	if down {
		order += " DESC"
	}
	args = append(args, offset, limit)
	all, err := revisionsWhere(r.Context(), c.DB(), strings.Join(where, " AND ")+
		fmt.Sprintf(` ORDER BY %s, v.id DESC OFFSET $%d LIMIT $%d`, order, len(args)-1, len(args)), args...)
	return map[string]any{"revisions": all}, err
}

type signingKey struct {
	ID        string    `json:"id"`
	PublicKey string    `json:"publicKey"`
	Algorithm string    `json:"algorithm"`
	Current   bool      `json:"current"`
	CreatedAt time.Time `json:"createdAt"`
}

func (c *consent) keys(ctx context.Context) ([]signingKey, map[string]ed25519.PublicKey, error) {
	now := c.SigningKey().Public().(ed25519.PublicKey)
	byID := map[string]ed25519.PublicKey{keyID(now): now}
	rows, err := c.DB().Query(ctx, `SELECT id, public, created_at FROM signing_keys ORDER BY created_at`)
	if err != nil {
		return nil, nil, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (signingKey, error) {
		var k signingKey
		var public []byte
		if err := row.Scan(&k.ID, &public, &k.CreatedAt); err != nil {
			return k, err
		}
		k.Algorithm, k.PublicKey, k.Current = "Ed25519", base64.StdEncoding.EncodeToString(public), k.ID == keyID(now)
		// A key that is not what its id says was put there by somebody else.
		if len(public) == ed25519.PublicKeySize && keyID(public) == k.ID {
			byID[k.ID] = public
		}
		return k, nil
	})
	return all, byID, err
}

func (c *consent) auditKeys(r request) (any, error) {
	all, _, err := c.keys(r.Context())
	return map[string]any{"keys": all}, err
}

type wrongRevision struct {
	RevisionID string   `json:"revisionId"`
	Reasons    []string `json:"reasons"`
}

type chainHead struct {
	RevisionID string `json:"revisionId"`
	ChainHash  string `json:"chainHash"`
}

// auditChain checks a part of the chain of all revisions, from the one after
// the given. Nobody can change, take out or put in one without its showing
// here, but the newest could be cut off: an auditor keeps the head and asks
// next time from there.
func (c *consent) auditChain(r request) (any, error) {
	after, err := optionalNumber(r.query("after"), "after")
	if err != nil {
		return nil, err
	}
	limit := 1000
	if raw := r.query("limit"); raw != "" {
		if limit, err = strconv.Atoi(raw); err != nil || limit < 1 || limit > 10000 {
			return nil, invalid("limit is between 1 and 10000")
		}
	}
	_, keys, err := c.keys(r.Context())
	if err != nil {
		return nil, err
	}
	previous := chainHead{RevisionID: "0"}
	if after > 0 {
		found, err := revisionsWhere(r.Context(), c.DB(), `v.id = $1`, after)
		if err != nil {
			return nil, err
		}
		if len(found) == 0 {
			return nil, missing("revision")
		}
		previous = chainHead{found[0].ID, found[0].ChainHash}
	}
	// An auditor's own copy of the head goes before what the database says.
	if kept := r.query("chainHash"); kept != "" && kept != previous.ChainHash {
		return map[string]any{"valid": false, "checked": 0, "more": false, "head": previous,
			"wrong": []wrongRevision{{previous.RevisionID, []string{"the chain hash is not the one that was kept"}}}}, nil
	}
	found, err := revisionsWhere(r.Context(), c.DB(), `v.id > $1 ORDER BY v.id LIMIT $2`, after, limit)
	if err != nil {
		return nil, err
	}
	wrong := []wrongRevision{}
	for i, v := range found {
		reasons := v.check(keys)
		if v.ID != strconv.FormatInt(after+int64(i)+1, 10) || v.PreviousChainHash != previous.ChainHash {
			reasons = append(reasons, "it does not follow the revision before it")
			after, _ = strconv.ParseInt(v.ID, 10, 64) // go on from here, to say it once
			after -= int64(i) + 1
		}
		if len(reasons) > 0 {
			wrong = append(wrong, wrongRevision{v.ID, reasons})
		}
		previous = chainHead{v.ID, v.ChainHash}
	}
	return map[string]any{"valid": len(wrong) == 0, "checked": len(found), "more": len(found) == limit, "head": previous, "wrong": wrong}, nil
}

// auditShared checks a revision that somebody was given, an agreement with a
// citizen's name on it for example: is it this block's, and unchanged.
func (c *consent) auditShared(r request) (any, error) {
	var body struct {
		Revision *Revision `json:"revision"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	if body.Revision == nil {
		return nil, invalid("the body has no revision")
	}
	id, err := number(body.Revision.ID, "the revision's id")
	if err != nil {
		return nil, err
	}
	_, keys, err := c.keys(r.Context())
	if err != nil {
		return nil, err
	}
	reasons := body.Revision.check(keys)
	kept, err := revisionsWhere(r.Context(), c.DB(), `v.id = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(kept) == 0 || kept[0].ChainHash != body.Revision.ChainHash || kept[0].SerializedHash != body.Revision.SerializedHash {
		reasons = append(reasons, "this block has no such revision")
	} else {
		reasons = append(reasons, body.Revision.differs(*kept[0])...)
	}
	return map[string]any{"valid": len(reasons) == 0, "reasons": append([]string{}, reasons...), "latest": len(kept) > 0 && kept[0].Successor == nil}, nil
}

// differs says where a shared revision is not the kept one, which its hashes
// are of. What came after it does not matter.
func (r Revision) differs(kept Revision) []string {
	if r.SerializedSnapshot == "" && kept.SerializedSnapshot != "" {
		return []string{"the snapshot is left out"}
	}
	r.Successor, kept.Successor = nil, nil
	if kept.SerializedSnapshot == "" && r.SerializedSnapshot != "" {
		// The person was forgotten since, and check has compared who it was with the snapshot.
		kept.SerializedSnapshot = r.SerializedSnapshot
		if by := r.AuthorizedByIndividual; by != nil {
			kept.AuthorizedByIndividual = &Individual{ID: by.ID}
		}
	}
	if !reflect.DeepEqual(r, kept) {
		return []string{"it says something else than the revision that was kept"}
	}
	return nil
}
