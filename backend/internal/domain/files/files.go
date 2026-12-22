/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package files is the platform's nexus.FileStore: a module's evidence, kept
// per workspace in workspace.files (migration 00148).
package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/quota"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

const (
	defaultMaxMB = 25
	// ceilingMB is the table's own CHECK (files_size_bounded). FILES_MAX_MB
	// above it would only move the refusal from here to the database.
	ceilingMB = 100
)

// allowed is what http.DetectContentType must answer for a file to be kept.
// Nothing that a browser would render as active content: no HTML, no SVG.
var allowed = map[string]bool{
	"application/pdf": true,
	"image/png":       true,
	"image/jpeg":      true,
	"image/webp":      true,
	"text/plain":      true,
}

// MaxBytes is the largest file Put keeps: FILES_MAX_MB megabytes, 25 by
// default, never above the table's 100.
func MaxBytes() int64 {
	mb, err := strconv.Atoi(strings.TrimSpace(os.Getenv("FILES_MAX_MB")))
	if err != nil || mb <= 0 {
		mb = defaultMaxMB
	}
	return int64(min(mb, ceilingMB)) << 20
}

// Store keeps files in Postgres.
//
// ponytail: BYTEA in the workspace's own table is the ceiling — every Put holds
// the file in memory and every Open reads it whole, which is fine at 25 MB and
// a few thousand files per workspace. The upgrade is an S3/MinIO store
// behind the same nexus.FileStore, keeping this table for the metadata.
type Store struct{ db nexus.DB }

// New returns the store over the guarded pool, which binds every query to the
// workspace the context is acting in.
func New(db nexus.DB) *Store { return &Store{db: db} }

const refColumns = `id::text, workspace_id::text, name, content_type, size, sha256,
	COALESCE(created_by::text, ''), created_at`

func scanRef(row pgx.Row, extra ...any) (nexus.FileRef, error) {
	var f nexus.FileRef
	err := row.Scan(append([]any{&f.ID, &f.WorkspaceID, &f.Name, &f.ContentType, &f.Size,
		&f.SHA256, &f.CreatedBy, &f.CreatedAt}, extra...)...)
	return f, err
}

// actingIn refuses a workspaceID that is not the one the context is bound to.
// The guarded pool would hide the rows anyway; this makes it an error a module
// can see rather than a file that silently is not there.
func actingIn(ctx context.Context, workspaceID string) error {
	bound, err := nexus.WorkspaceID(ctx)
	if err != nil {
		return err
	}
	if workspaceID != bound {
		return nexus.ErrForbidden
	}
	return nil
}

func (s *Store) Put(ctx context.Context, workspaceID, name, contentType string, r io.Reader) (nexus.FileRef, error) {
	if err := actingIn(ctx, workspaceID); err != nil {
		return nexus.FileRef{}, err
	}
	limit := MaxBytes()
	// One byte past the limit is how an oversized body is told apart from one
	// exactly at it, and the read stops there.
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) || int64(len(data)) > limit {
		return nexus.FileRef{}, fmt.Errorf("%w: the limit is %d MB", nexus.ErrFileTooLarge, limit>>20)
	}
	if err != nil {
		return nexus.FileRef{}, err
	}
	if len(data) == 0 {
		return nexus.FileRef{}, fmt.Errorf("%w: the file is empty", nexus.ErrFileType)
	}

	sniffed := mediaType(http.DetectContentType(data))
	if !allowed[sniffed] {
		return nexus.FileRef{}, fmt.Errorf("%w: %s", nexus.ErrFileType, sniffed)
	}
	// application/octet-stream is what a browser sends when it does not know,
	// which is a statement of nothing rather than a disagreement.
	if declared := mediaType(contentType); declared != "" && declared != "application/octet-stream" && declared != sniffed {
		return nexus.FileRef{}, fmt.Errorf("%w: said %s, is %s", nexus.ErrFileType, declared, sniffed)
	}

	if err := quota.Storage(ctx, s.db, workspaceID, int64(len(data))); err != nil {
		return nexus.FileRef{}, err
	}

	var createdBy string
	claims, err := nexus.UserFromContext(ctx)
	if err == nil {
		createdBy = claims.UserID
	}
	digest := sha256.Sum256(data)
	appID := nexus.AppID(ctx)

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nexus.FileRef{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	ref, err := scanRef(tx.QueryRow(ctx,
		`INSERT INTO workspace.files (workspace_id, app_id, name, content_type, size, sha256, content, created_by)
		 VALUES ($1::uuid, NULLIF($2, ''), $3, $4, $5, $6, $7, NULLIF($8, '')::uuid)
		 RETURNING `+refColumns,
		workspaceID, appID, sanitizeName(name), sniffed, len(data), hex.EncodeToString(digest[:]), data, createdBy))
	if err != nil {
		return nexus.FileRef{}, err
	}

	if scanner, err := nexus.Capability[nexus.FileScanner](); err == nil {
		if err := scanner.Scan(ctx, ref, bytes.NewReader(data)); err != nil {
			return nexus.FileRef{}, fmt.Errorf("nexus: the file was refused: %w", err)
		}
	}

	// In the same transaction as the file: a stored file with no row saying
	// who stored it is the one thing evidence must not be.
	details := map[string]any{
		"name": ref.Name, "content_type": ref.ContentType, "size": ref.Size,
		"sha256": ref.SHA256, "app_id": appID,
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO workspace.audit_events (workspace_id, user_id, action, resource, details)
		 VALUES ($1::uuid, NULLIF($2, ''), 'files.put', $3, $4)`,
		workspaceID, createdBy, ref.ID, details); err != nil {
		return nexus.FileRef{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nexus.FileRef{}, err
	}
	return ref, nil
}

func (s *Store) Open(ctx context.Context, workspaceID, id string) (nexus.FileRef, io.ReadCloser, error) {
	var content []byte
	ref, err := s.get(ctx, workspaceID, id, ", content", &content)
	if err != nil {
		return nexus.FileRef{}, nil, err
	}
	return ref, io.NopCloser(bytes.NewReader(content)), nil
}

func (s *Store) Stat(ctx context.Context, workspaceID, id string) (nexus.FileRef, error) {
	return s.get(ctx, workspaceID, id, "")
}

// get reads one row. column is a constant from Open, never caller input.
//
// A request served by a module (nexus.AppID, set by the app gate) reads the
// files that module stored, and the ones stored with no module at all. Another
// module's file is not there for it — the same answer as a file that does not
// exist, so an id carried from one app's screen to another's route says
// nothing. A caller outside every app gate is the platform itself and reads
// the workspace's files whoever stored them.
func (s *Store) get(ctx context.Context, workspaceID, id, column string, extra ...any) (nexus.FileRef, error) {
	if err := actingIn(ctx, workspaceID); err != nil {
		return nexus.FileRef{}, err
	}
	if _, err := uuid.Parse(id); err != nil {
		return nexus.FileRef{}, nexus.ErrFileNotFound
	}
	ref, err := scanRef(s.db.QueryRow(ctx,
		`SELECT `+refColumns+column+` FROM workspace.files
		  WHERE id = $1::uuid AND workspace_id = $2::uuid
		    AND ($3::text = '' OR app_id IS NULL OR app_id = $3::text)`,
		id, workspaceID, nexus.AppID(ctx)), extra...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nexus.FileRef{}, nexus.ErrFileNotFound
	}
	return ref, err
}

func mediaType(value string) string {
	parsed, _, err := mime.ParseMediaType(value)
	if err != nil {
		return ""
	}
	return parsed
}

// unsafeName is the signing upload's rule (signing.sanitizeFileName): nothing
// that could escape a directory or break a Content-Disposition header.
var unsafeName = regexp.MustCompile(`[^\p{L}\p{N}._\- ]+`)

func sanitizeName(name string) string {
	name = filepath.Base(strings.TrimSpace(strings.ReplaceAll(name, `\`, "/")))
	name = unsafeName.ReplaceAllString(name, "")
	name = strings.TrimSpace(strings.Trim(name, "."))
	if name == "" {
		return "file"
	}
	if runes := []rune(name); len(runes) > 120 {
		ext := filepath.Ext(name)
		if len([]rune(ext)) > 10 {
			ext = ""
		}
		name = string(runes[:120-len([]rune(ext))]) + ext
	}
	return name
}
