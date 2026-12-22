package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	schemaPolicy    = "Policy"
	schemaAgreement = "DataAgreement"
	schemaRecord    = "ConsentRecord"

	actionCreate = "create"
	actionUpdate = "update"
	actionDelete = "delete"

	// chainLock is held from choosing a revision's number to the end of its
	// transaction. Rows are locked before it and never after, or two requests
	// could wait for each other.
	chainLock = 0x636f6e73656e74
)

// snapshot is what a revision's hash is over.
type snapshot struct {
	ObjectData             json.RawMessage `json:"objectData"`
	SchemaName             string          `json:"schemaName"`
	ObjectID               string          `json:"objectId"`
	SignedWithoutObjectID  bool            `json:"signedWithoutObjectId"`
	Action                 string          `json:"action"` // ours
	Timestamp              string          `json:"timestamp"`
	AuthorizedByIndividual *string         `json:"authorizedByIndividual"`
	AuthorizedByOther      string          `json:"authorizedByOther"`
}

func digest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func chain(previous, hash string) string { return digest(previous + "\n" + hash) }

func keyID(public ed25519.PublicKey) string { return digest(string(public))[:16] }

// revise keeps the state of an object as its next revision. individual is the
// person whose act it was, or empty.
func (c *consent) revise(ctx context.Context, tx pgx.Tx, by caller, individual, schema, objectID, action string, data any) (int64, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(chainLock)); err != nil {
		return 0, err
	}
	var last int64
	var previousChain string
	if err := tx.QueryRow(ctx, `SELECT id, chain_hash FROM revisions ORDER BY id DESC LIMIT 1`).Scan(&last, &previousChain); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	var predecessorHash, predecessorSignature string
	if err := tx.QueryRow(ctx, `SELECT hash, signature FROM revisions WHERE schema_name = $1 AND object_id = $2 ORDER BY id DESC LIMIT 1`, schema, objectID).
		Scan(&predecessorHash, &predecessorSignature); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	at := time.Now().UTC().Truncate(time.Microsecond) // what the database keeps
	s := snapshot{ObjectData: raw, SchemaName: schema, ObjectID: objectID, Action: action, Timestamp: at.Format(time.RFC3339Nano), AuthorizedByOther: by.name()}
	if individual != "" {
		s.AuthorizedByIndividual = &individual
	}
	text, err := json.Marshal(s)
	if err != nil {
		return 0, err
	}
	key := c.SigningKey()
	public := key.Public().(ed25519.PublicKey)
	if _, err := tx.Exec(ctx, `INSERT INTO signing_keys (id, public) VALUES ($1, $2) ON CONFLICT DO NOTHING`, keyID(public), []byte(public)); err != nil {
		return 0, err
	}
	hash := digest(string(text))
	chainHash := chain(previousChain, hash)
	id := last + 1
	_, err = tx.Exec(ctx, `INSERT INTO revisions (id, schema_name, object_id, snapshot, hash, at, by_individual, by_other,
			predecessor_hash, predecessor_signature, previous_chain_hash, chain_hash, signature, key_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
		id, schema, objectID, string(text), hash, at, s.AuthorizedByIndividual, s.AuthorizedByOther,
		predecessorHash, predecessorSignature, previousChain, chainHash,
		base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte(chainHash))), keyID(public))
	return id, err
}

const revisionColumns = `v.id, v.schema_name, v.object_id, COALESCE(v.snapshot, ''), v.hash, v.at, v.by_individual::text, v.by_other,
	v.predecessor_hash, v.predecessor_signature, v.previous_chain_hash, v.chain_hash, v.signature, v.key_id,
	(SELECT min(n.id) FROM revisions n WHERE n.schema_name = v.schema_name AND n.object_id = v.object_id AND n.id > v.id)`

type revisionRow struct {
	ID                                             int64
	Schema, ObjectID, Snapshot, Hash               string
	At                                             time.Time
	ByIndividual                                   *string
	ByOther                                        string
	PredecessorHash, PredecessorSignature          string
	PreviousChainHash, ChainHash, Signature, KeyID string
	Successor                                      *int64
}

func (r revisionRow) revision() *Revision {
	v := &Revision{
		ID: strconv.FormatInt(r.ID, 10), SchemaName: r.Schema, ObjectID: r.ObjectID, SerializedSnapshot: r.Snapshot, SerializedHash: r.Hash,
		Timestamp: r.At.UTC().Format(time.RFC3339Nano), AuthorizedByOther: r.ByOther,
		PredecessorHash: r.PredecessorHash, PredecessorSignature: r.PredecessorSignature,
		PreviousChainHash: r.PreviousChainHash, ChainHash: r.ChainHash, Signature: r.Signature, SigningKey: r.KeyID,
	}
	if r.ByIndividual != nil {
		v.AuthorizedByIndividual = &Individual{ID: *r.ByIndividual}
	}
	if r.Successor != nil {
		v.Successor = &Revision{ID: strconv.FormatInt(*r.Successor, 10)}
	}
	return v
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// revisionsWhere is for a condition written in this program: only args may
// come from a caller.
func revisionsWhere(ctx context.Context, q querier, where string, args ...any) ([]*Revision, error) {
	rows, err := q.Query(ctx, `SELECT `+revisionColumns+` FROM revisions v WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Revision, error) {
		r, err := pgx.RowToStructByPos[revisionRow](row)
		return r.revision(), err
	})
}

// revisionOf is one revision, which must be of that object.
func revisionOf(ctx context.Context, q querier, id int64, schema, objectID string) (*Revision, error) {
	found, err := revisionsWhere(ctx, q, `v.id = $1 AND v.schema_name = $2 AND v.object_id = $3`, id, schema, objectID)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, missing("revision of it")
	}
	return found[0], nil
}

// data reads the object that a revision is of.
func (r *Revision) data(dst any) error {
	var s snapshot
	if err := json.Unmarshal([]byte(r.SerializedSnapshot), &s); err != nil {
		return fmt.Errorf("revision %s: %w", r.ID, err)
	}
	if err := json.Unmarshal(s.ObjectData, dst); err != nil {
		return fmt.Errorf("revision %s: %w", r.ID, err)
	}
	return nil
}

func (r *Revision) policy() (*Policy, error) {
	p := &Policy{}
	err := r.data(p)
	p.ID = r.ObjectID
	return p, err
}

func (r *Revision) agreement() (*DataAgreement, error) {
	a := &DataAgreement{}
	err := r.data(a)
	a.ID = r.ObjectID
	return a, err
}

// check says what is wrong with a revision in itself: with its hashes, its
// signature, and what it says beside its snapshot.
func (r *Revision) check(keys map[string]ed25519.PublicKey) []string {
	var wrong []string
	// Without a snapshot the person was forgotten, and the hash is left.
	if r.SerializedSnapshot != "" {
		if digest(r.SerializedSnapshot) != r.SerializedHash {
			wrong = append(wrong, "the snapshot is not the one that was hashed")
		}
		var s snapshot
		err := json.Unmarshal([]byte(r.SerializedSnapshot), &s)
		by := ""
		if r.AuthorizedByIndividual != nil {
			by = r.AuthorizedByIndividual.ID
		}
		snapshotBy := ""
		if s.AuthorizedByIndividual != nil {
			snapshotBy = *s.AuthorizedByIndividual
		}
		if err != nil || s.SchemaName != r.SchemaName || s.ObjectID != r.ObjectID || s.Timestamp != r.Timestamp || s.AuthorizedByOther != r.AuthorizedByOther || snapshotBy != by {
			wrong = append(wrong, "the revision says something else than its snapshot")
		}
	} else if r.SchemaName != schemaRecord {
		wrong = append(wrong, "the snapshot is gone")
	}
	if chain(r.PreviousChainHash, r.SerializedHash) != r.ChainHash {
		wrong = append(wrong, "the chain hash does not follow")
	}
	signature, err := base64.StdEncoding.DecodeString(r.Signature)
	if key, known := keys[r.SigningKey]; !known || err != nil || !ed25519.Verify(key, []byte(r.ChainHash), signature) {
		wrong = append(wrong, "the signature is not this block's")
	}
	return wrong
}
