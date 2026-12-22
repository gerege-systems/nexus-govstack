/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package chat

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

// What a question may carry.
const (
	MaxFiles     = 4
	MaxImage     = 5 << 20
	MaxDocument  = 256 << 10
	CodeBadFile  = "unsupported_file"
	CodeNoFile   = "no_such_file"
	maxNameRunes = 200
)

// images a model may be shown; documents whose text it reads, by mime and by
// the extension a browser leaves without one.
var (
	images    = map[string]bool{"image/png": true, "image/jpeg": true, "image/webp": true, "image/gif": true}
	documents = map[string]bool{"text/plain": true, "text/markdown": true, "text/csv": true, "application/json": true}
	byExt     = map[string]string{".txt": "text/plain", ".md": "text/markdown", ".csv": "text/csv", ".json": "application/json"}
)

// Upload is a file as a question carries it: Data is base64.
type Upload struct {
	Name string `json:"name"`
	Mime string `json:"mime"`
	Data string `json:"data"`
}

// File is an attachment ready to keep and to ask about.
type File struct {
	Name string
	Mime string
	Data []byte
}

// Image reports whether the file is a picture rather than a document.
func (f File) Image() bool { return images[f.Mime] }

// Attachment is a kept file as a message lists it; its bytes are at
// GET /conversations/{id}/files/{file}.
type Attachment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Mime string `json:"mime"`
	Size int    `json:"size"`
}

// errFile is an upload refused; its text is the client's to read.
type errFile struct{ msg string }

func (e errFile) Error() string { return e.msg }

// accept checks what a question carries: how many, which kinds, how large,
// and that a picture is the kind it says and a document is text.
func accept(uploads []Upload) ([]File, error) {
	if len(uploads) > MaxFiles {
		return nil, errFile{"at most " + strconv.Itoa(MaxFiles) + " files"}
	}
	out := make([]File, 0, len(uploads))
	for _, u := range uploads {
		name := strings.TrimSpace(path.Base(strings.ReplaceAll(u.Name, `\`, "/")))
		if name == "" || name == "." || name == "/" {
			name = "file"
		}
		if utf8.RuneCountInString(name) > maxNameRunes {
			name = string([]rune(name)[:maxNameRunes])
		}
		mime := strings.ToLower(strings.TrimSpace(strings.Split(u.Mime, ";")[0]))
		if !images[mime] && !documents[mime] {
			mime = byExt[strings.ToLower(path.Ext(name))]
		}
		data, err := base64.StdEncoding.DecodeString(u.Data)
		if err != nil {
			return nil, errFile{name + ": not base64"}
		}
		switch {
		case images[mime]:
			if len(data) > MaxImage {
				return nil, errFile{name + ": a picture is at most 5 MB"}
			}
			if http.DetectContentType(data) != mime {
				return nil, errFile{name + ": not the picture it says it is"}
			}
		case documents[mime]:
			if len(data) > MaxDocument {
				return nil, errFile{name + ": a document is at most 256 KB"}
			}
			// A NUL is valid UTF-8 but not text Postgres keeps: refused here,
			// not as a failed read on every later turn of the conversation.
			if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
				return nil, errFile{name + ": a document must be UTF-8 text"}
			}
		default:
			return nil, errFile{name + ": pictures (PNG, JPEG, WebP, GIF) and text documents (TXT, MD, CSV, JSON) only"}
		}
		out = append(out, File{Name: name, Mime: mime, Data: data})
	}
	return out, nil
}

// withDocuments is the question's text with its documents' text after it.
func withDocuments(text string, files []File) string {
	var b strings.Builder
	b.WriteString(text)
	for _, f := range files {
		if f.Image() {
			continue
		}
		b.WriteString("\n\n<file name=\"" + strings.ReplaceAll(f.Name, `"`, "'") + "\">\n")
		b.Write(f.Data)
		b.WriteString("\n</file>")
	}
	return b.String()
}

// pictures are the files a model is shown, as Ask carries them.
func pictures(files []File) []Picture {
	var out []Picture
	for _, f := range files {
		if f.Image() {
			out = append(out, Picture{Mime: f.Mime, Data: base64.StdEncoding.EncodeToString(f.Data)})
		}
	}
	return out
}

// keepFiles keeps a question's files in its transaction.
func keepFiles(ctx context.Context, tx pgx.Tx, message, workspaceID, userID string, files []File) ([]Attachment, error) {
	var out []Attachment
	for _, f := range files {
		var id string
		// A document's text is kept beside its bytes for search_my_files.
		var content *string
		if !f.Image() {
			text := strings.ToValidUTF8(strings.ReplaceAll(string(f.Data), "\x00", ""), "")
			content = &text
		}
		if err := tx.QueryRow(ctx,
			`INSERT INTO workspace.message_files (message_id, workspace_id, user_id, name, mime, size, data, content)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id::text`,
			message, workspaceID, userID, f.Name, f.Mime, len(f.Data), f.Data, content).Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, Attachment{ID: id, Name: f.Name, Mime: f.Mime, Size: len(f.Data)})
	}
	return out, nil
}

// filesOf are a question's kept files, to ask about it again.
func (h *Handlers) filesOf(ctx context.Context, message, workspaceID, userID string) ([]File, error) {
	rows, err := h.db.Query(ctx,
		`SELECT name, mime, data FROM workspace.message_files
		  WHERE message_id = $1 AND workspace_id = $2 AND user_id = $3 ORDER BY created_at, id`, message, workspaceID, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (File, error) {
		var f File
		err := row.Scan(&f.Name, &f.Mime, &f.Data)
		return f, err
	})
}

// attachments lists the files of a conversation's messages, by message.
func (h *Handlers) attachments(ctx context.Context, conversation, workspaceID, userID string) (map[string][]Attachment, error) {
	rows, err := h.db.Query(ctx,
		`SELECT f.message_id::text, f.id::text, f.name, f.mime, f.size FROM workspace.message_files f
		   JOIN workspace.messages m ON m.id = f.message_id
		  WHERE m.conversation_id = $1 AND f.workspace_id = $2 AND f.user_id = $3
		  ORDER BY f.created_at, f.id`, conversation, workspaceID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]Attachment{}
	for rows.Next() {
		var message string
		var a Attachment
		if err := rows.Scan(&message, &a.ID, &a.Name, &a.Mime, &a.Size); err != nil {
			return nil, err
		}
		out[message] = append(out[message], a)
	}
	return out, rows.Err()
}

// HandleFile answers GET /conversations/{id}/files/{file}: an attachment's
// bytes, to its owner only. A picture is shown; anything else is downloaded,
// and neither is run.
func (h *Handlers) HandleFile(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	file, ok := pathID(w, r, "file")
	if !ok {
		return
	}
	var f File
	err := h.db.QueryRow(r.Context(),
		`SELECT f.name, f.mime, f.data FROM workspace.message_files f
		   JOIN workspace.messages m ON m.id = f.message_id
		  WHERE f.id = $1 AND m.conversation_id = $2 AND f.workspace_id = $3 AND f.user_id = $4`,
		file, id, workspaceID, userID).Scan(&f.Name, &f.Mime, &f.Data)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.ErrorCode(w, http.StatusNotFound, CodeNoFile, "no such file")
		return
	} else if err != nil {
		httpx.ServerError(w, r, err, "failed to read the file")
		return
	}
	head := w.Header()
	head.Set("Content-Type", f.Mime)
	head.Set("X-Content-Type-Options", "nosniff")
	head.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	head.Set("Cache-Control", "private, max-age=3600")
	disposition := "attachment"
	if f.Image() {
		disposition = "inline"
	}
	head.Set("Content-Disposition", disposition+`; filename*=UTF-8''`+urlEscape(f.Name))
	_, _ = w.Write(f.Data)
}

// urlEscape percent-encodes a file name for Content-Disposition (RFC 5987).
func urlEscape(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-._~", c) >= 0 {
			b.WriteByte(c)
		} else {
			b.WriteString("%" + strings.ToUpper(strconv.FormatInt(int64(c)|0x100, 16)[1:]))
		}
	}
	return b.String()
}
