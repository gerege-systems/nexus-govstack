/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package blocksdk

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// A sandbox is a block with nobody's real data, where a developer takes a key
// without asking anybody. The platform asks for the key, for a person who is
// signed in there. A block that is not told an issuer's key has no such routes.
const (
	// EnvIssuerKey is what the platform shows to be given keys.
	EnvIssuerKey = "BLOCK_ISSUER_KEY"
	// EnvIssued are the permissions of an issued key, separated by commas.
	EnvIssued = "BLOCK_ISSUED_PERMISSIONS"
)

const (
	issuedFor   = 90 * 24 * time.Hour
	issuedLimit = 3
)

// ErrTooManyKeys is a person who has as many keys in use as there may be.
var ErrTooManyKeys = errors.New("blocksdk: too many keys")

type issuer struct {
	hash        [sha256.Size]byte
	permissions []string
}

func (b *Block) issuerFromEnv() error {
	key := os.Getenv(EnvIssuerKey)
	if key == "" {
		return nil
	}
	if len(key) < 32 {
		return fmt.Errorf("blocksdk: %s needs at least 32 characters: openssl rand -hex 32", EnvIssuerKey)
	}
	i := &issuer{hash: sha256.Sum256([]byte(key))}
	for _, p := range strings.Split(os.Getenv(EnvIssued), ",") {
		p = strings.TrimSpace(p)
		if !slices.Contains(b.permissions(), p) {
			return fmt.Errorf("blocksdk: %s: no permission %q; there are: %s", EnvIssued, p, strings.Join(b.permissions(), ", "))
		}
		i.permissions = append(i.permissions, p)
	}
	b.issuer = i
	return nil
}

// IssueKey makes a key that ends by itself, for a person of the platform.
func (b *Block) IssueKey(ctx context.Context, owner, name string) (Client, string, error) {
	key, until := newKey(), time.Now().Add(issuedFor)
	c, err := b.addClient(ctx, newClient{actor: "user:" + owner, owner: owner, until: &until, name: name, permissions: b.issuer.permissions, key: key})
	return c, key, err
}

func (b *Block) issuedTo(ctx context.Context, owner string) ([]Client, error) {
	rows, err := b.db.Query(ctx, `SELECT `+clientColumns+` FROM block_clients
		WHERE owner = $1 AND revoked_at IS NULL AND expires_at > now() ORDER BY created_at DESC`, owner)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Client])
}

func (b *Block) issueRoutes(r chi.Router) {
	// owned is a request of the platform, on behalf of the person it names.
	owned := func(next func(w http.ResponseWriter, r *http.Request, owner string)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			hash := sha256.Sum256([]byte(token))
			owner := r.URL.Query().Get("owner")
			switch {
			case subtle.ConstantTimeCompare(hash[:], b.issuer.hash[:]) != 1:
				w.Header().Set("WWW-Authenticate", "Bearer")
				Fail(w, http.StatusUnauthorized, "UNAUTHORIZED", "only the platform issues keys")
			case owner == "" || len(owner) > 100:
				Fail(w, http.StatusBadRequest, "INVALID_OWNER", "whose key is it?")
			default:
				next(w, r, owner)
			}
		}
	}
	r.Get("/issued-keys", owned(func(w http.ResponseWriter, r *http.Request, owner string) {
		all, err := b.issuedTo(r.Context(), owner)
		if err != nil {
			Broken(w, r, err)
			return
		}
		Answer(w, http.StatusOK, map[string]any{"keys": all})
	}))
	r.Post("/issued-keys", owned(func(w http.ResponseWriter, r *http.Request, owner string) {
		var body struct {
			Name string `json:"name"`
		}
		if !Read(w, r, &body) {
			return
		}
		c, key, err := b.IssueKey(r.Context(), owner, body.Name)
		var invalid errInvalid
		switch {
		case errors.As(err, &invalid):
			Fail(w, http.StatusBadRequest, "INVALID_KEY", invalid.Error())
		case errors.Is(err, ErrTooManyKeys):
			Fail(w, http.StatusConflict, "TOO_MANY_KEYS", fmt.Sprintf("at most %d keys at a time; revoke one first", issuedLimit))
		case err != nil:
			Broken(w, r, err)
		default:
			Answer(w, http.StatusCreated, newKeyAnswer{c, key})
		}
	}))
	r.Delete("/issued-keys/{id}", owned(func(w http.ResponseWriter, r *http.Request, owner string) {
		found, err := b.revokeClient(r.Context(), "user:"+owner, chi.URLParam(r, "id"), owner)
		switch {
		case err != nil:
			Broken(w, r, err)
		case !found:
			Fail(w, http.StatusNotFound, "NOT_FOUND", "no such key in use")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
}
