/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import (
	"context"
	"errors"
	"io"
	"time"
)

// Keeping a file: a certificate, a permit, a contract's PDF, a photograph taken
// on site, an official reply.
//
// Before this, the only bytes the platform kept were the signing rail's PDFs,
// and a module that had to keep evidence had nowhere to put it but a BYTEA
// column of its own — with its own size check, its own idea of a file type and
// no workspace isolation it had not written itself. Documents (documents.go) is
// metadata about a filing, not the file.
//
// A stored file is evidence, so it is append-only: there is no Delete and no
// overwrite, and the database refuses both. It leaves with its workspace
// when the workspace is deleted, and not otherwise.
type FileStore interface {
	// Put stores what r yields and returns it as stored.
	//
	// workspaceID must be the workspace the context is acting in;
	// anything else is ErrForbidden, and a context with no workspace is
	// ErrWorkspaceMissing. The body is read up to the deployment's limit and
	// no further (ErrFileTooLarge); its type is sniffed from the bytes and
	// must be an allowed one that agrees with contentType (ErrFileType). An
	// empty contentType takes the sniffed one. name is reduced to a safe file
	// name. The FileScanner, when the deployment provides one, sees the file
	// before it is committed, and its refusal stores nothing.
	Put(ctx context.Context, workspaceID, name, contentType string, r io.Reader) (FileRef, error)

	// Open returns a stored file and its bytes. The caller closes the reader.
	// A file of another workspace is ErrFileNotFound, the same as one that
	// does not exist — and so, in a request a module is serving (AppID), is a
	// file another module stored. Files stored outside every app gate (a
	// background job, the platform) are readable by the workspace's modules.
	Open(ctx context.Context, workspaceID, id string) (FileRef, io.ReadCloser, error)

	// Stat returns a stored file without its bytes, under Open's rules.
	Stat(ctx context.Context, workspaceID, id string) (FileRef, error)
}

// FileRef is a stored file as a module sees it. Keep the ID; the SHA256 is
// what to print on a certificate or compare against a copy someone brings in.
type FileRef struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	Name        string `json:"name"`
	// ContentType is the sniffed media type, never the one the client sent.
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	// SHA256 is the hex digest of the bytes.
	SHA256 string `json:"sha256"`
	// CreatedBy is the user who stored it, empty for a caller with no user.
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// FileScanner inspects a file before it is kept — an antivirus, a check that
// a PDF opens. A distribution provides one with Provide[FileScanner]; with
// none provided, files are kept on the type check alone.
//
// An error refuses the file and Put returns it wrapped. The FileRef is the row
// that will exist if Scan says yes; r is the whole body.
type FileScanner interface {
	Scan(ctx context.Context, file FileRef, r io.Reader) error
}

var (
	// ErrNoFileStore is returned by Files when this binary provides none.
	ErrNoFileStore = errors.New("nexus: this deployment has no file store")
	// ErrFileTooLarge is a body over the deployment's limit. Answer 413.
	ErrFileTooLarge = errors.New("nexus: the file is too large")
	// ErrFileType is a body that is empty, of a type the store does not keep,
	// or not of the type it was said to be. Answer 415.
	ErrFileType = errors.New("nexus: the file is not of an accepted type")
	// ErrFileNotFound is a file that does not exist in this workspace.
	ErrFileNotFound = errors.New("nexus: file not found")
)

// Files returns the file store, or ErrNoFileStore.
func Files() (FileStore, error) {
	store, err := Capability[FileStore]()
	if err != nil {
		return nil, ErrNoFileStore
	}
	return store, nil
}

// UploadRoutes is a module whose routes take files larger than the platform's
// ordinary request body (one megabyte).
//
// The body cap is decided before any route is matched, so it is decided by
// path: a POST under UploadPrefix may carry a file up to the file store's
// limit. Everything else the module serves keeps the ordinary cap.
type UploadRoutes interface {
	// UploadPrefix is a path such as "/api/v1/property/files".
	UploadPrefix() string
}

// WithAppID records which module a request is being served by. The app gate
// calls it; a module has no reason to.
func WithAppID(ctx context.Context, appID string) context.Context {
	return context.WithValue(ctx, appIDKey, appID)
}

// AppID returns the module the request is being served by, or "" outside an
// app gate. It is provenance, not a permission: the file store records it with
// a file, and hands a file a module stored back only to that module's requests
// (and to callers outside every gate).
func AppID(ctx context.Context) string {
	appID, _ := ctx.Value(appIDKey).(string)
	return appID
}

const appIDKey contextKey = "app_id"
