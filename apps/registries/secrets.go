package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
)

// vault encrypts the secrets of one database, with the key that an analyst
// gave it. That key is itself kept only sealed with the block's own.
type vault struct {
	key  []byte
	aead cipher.AEAD
}

func (g *registries) vault(id int64, sealed []byte) (*vault, error) {
	if sealed == nil {
		return nil, nil
	}
	key, err := g.Open(sealed, keyAbout(id))
	if err != nil {
		return nil, err
	}
	derived, err := hkdf.Key(sha256.New, key, nil, "registries-secret", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(derived)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	return &vault{key, aead}, err
}

func (v *vault) is(key string) bool {
	return v != nil && subtle.ConstantTimeCompare(v.key, []byte(key)) == 1
}

func secretAbout(record string, field int) []byte {
	return []byte(record + ":" + strconv.Itoa(field))
}

func (v *vault) opener(record string) opener {
	return func(field int, sealed string) (any, error) {
		if v == nil {
			return nil, errors.New("a secret is there and no key")
		}
		b, err := base64.StdEncoding.DecodeString(sealed)
		if err != nil {
			return nil, err
		}
		plain, err := v.aead.Open(nil, nil, b, secretAbout(record, field))
		if err != nil {
			return nil, errors.New("a secret was encrypted with another key, or for something else")
		}
		var out any
		err = decode(bytes.NewReader(plain), &out)
		return out, err
	}
}

// each goes through the values of a record by how records are kept, and
// replaces every secret by what fn makes of it.
func each(group *Field, record doc, fn func(f *Field, v any) (any, error)) error {
	for key, f := range group.Properties {
		v, there := record[key]
		if !there {
			continue
		}
		if f.Secret || isSealed(v) {
			made, err := fn(f, v)
			if err != nil {
				return err
			}
			record[key] = made
			continue
		}
		switch inside := v.(type) {
		case doc:
			if f.isGroup() {
				if err := each(f, inside, fn); err != nil {
					return err
				}
			}
		case []any:
			if f.Items == nil || !f.Items.isGroup() {
				continue
			}
			lines := make([]any, len(inside))
			for i, one := range inside {
				m, _ := one.(doc)
				m = clone(m)
				if err := each(f.Items, m, fn); err != nil {
					return err
				}
				lines[i] = m
			}
			record[key] = lines
		}
	}
	return nil
}

// opened is a record with its secrets in plain, for the block's own use.
func (v *vault) opened(d *database, id string, record doc) (doc, error) {
	out := clone(record)
	open := v.opener(id)
	return out, each(d.stored, out, func(f *Field, value any) (any, error) {
		if !isSealed(value) {
			return value, nil
		}
		sealed, _ := value.(doc)[keySealed].(string)
		plain, err := open(f.ID, sealed)
		if err != nil && f.Format == formatJSON && !f.Secret {
			return value, nil // somebody wrote it so, when that was not refused yet
		}
		return plain, err
	})
}

// closed is the record as it is kept.
func (v *vault) closed(stored *Field, id string, record doc) (doc, error) {
	out := clone(record)
	return out, each(stored, out, func(f *Field, value any) (any, error) {
		if isEmpty(value) || !f.Secret {
			return value, nil
		}
		if v == nil {
			return nil, conflict("NO_KEY", "the database has no encryption key for its secrets")
		}
		plain := encode(value)
		return doc{keySealed: base64.StdEncoding.EncodeToString(v.aead.Seal(nil, nil, plain, secretAbout(id, f.ID)))}, nil
	})
}

// restore writes all records of a database again, when what is secret, unique
// or searched has changed, or the key has. was is how they were kept, nil when
// only the key is new.
func (g *registries) restore(ctx context.Context, tx querierExec, d *database, was *Field, sealed []byte) error {
	if was != nil && signature(was) == signature(d.stored) && len(d.latest().Schema.Uniques) == 0 {
		return nil
	}
	old, err := g.vault(d.ID, d.sealed)
	if err != nil {
		return err
	}
	now, err := g.vault(d.ID, sealed)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM uniques WHERE database_id = $1`, d.ID); err != nil {
		return err
	}
	for after := int64(0); ; {
		all, last, err := g.page(ctx, tx, d.ID, after)
		if err != nil || len(all) == 0 {
			return err
		}
		after = last
		for _, one := range all {
			plain, err := old.opened(d, one.ID, one.Data)
			if err != nil {
				return err
			}
			kept, err := now.closed(d.stored, one.ID, plain)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE records SET data = $2, words = to_tsvector('simple', $3), owners = $4 WHERE id = $1`,
				one.ID, encode(kept), words(d.stored, plain), g.owners(d, plain)); err != nil {
				return err
			}
			if err := g.unique(ctx, tx, d, one.ID, plain); err != nil {
				return err
			}
		}
	}
}

// signature is what of the fields decides how a record is kept.
func signature(group *Field) string {
	var b strings.Builder
	var visit func(group *Field)
	visit = func(group *Field) {
		for _, key := range sortedKeys(group.Properties) {
			f := group.Properties[key]
			b.WriteString(key)
			for _, is := range []bool{f.Secret, f.Unique || f.PrimaryKey, f.PersonalDataID, f.inWords()} {
				b.WriteString(strconv.FormatBool(is)[:1])
			}
			visit(f)
			if f.Items != nil {
				visit(f.Items)
			}
		}
	}
	visit(group)
	return b.String()
}
