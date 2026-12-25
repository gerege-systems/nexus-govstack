/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package catalog

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	manifest "github.com/govstack-mn/nexus-govstack/backend/pkg/catalog"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

// signedCatalog is the registry's answer.
//
// apps is held as raw JSON because that is what the signature covers. Decoding
// and re-encoding it to verify would mean trusting this program's field order,
// number formatting and escaping to reproduce the publisher's bytes exactly —
// which is how signature checks quietly stop checking anything.
type signedCatalog struct {
	GeneratedAt string          `json:"generated_at"`
	KeyID       string          `json:"key_id"`
	Apps        json.RawMessage `json:"apps"`
	Signature   string          `json:"signature"`
}

// signedMessage is what the publisher signs and this verifies:
//
//	generated_at "\n" <the apps array, verbatim>
//
// generated_at is inside the signature so a captured older catalogue cannot be
// replayed at an instance as if it were current.
func signedMessage(doc signedCatalog) []byte {
	message := make([]byte, 0, len(doc.GeneratedAt)+1+len(doc.Apps))
	message = append(message, doc.GeneratedAt...)
	message = append(message, '\n')
	return append(message, doc.Apps...)
}

// parseSigned verifies a registry document and validates what it carries.
//
// A signature that does not check out is not a reason to read the document more
// carefully — it is a reason to stop reading it. Nothing from an unverified
// document reaches the rest of the platform, not even a field.
func (p *Provider) parseSigned(body []byte) ([]manifest.CatalogApp, time.Time, error) {
	doc, generatedAt, err := p.verifySigned(body)
	if err != nil {
		return nil, time.Time{}, err
	}

	var apps []manifest.CatalogApp
	if err := json.Unmarshal(doc.Apps, &apps); err != nil {
		return nil, time.Time{}, fmt.Errorf("unmarshal catalog apps: %w", err)
	}
	// A registry may still list a package published before its slug was refused
	// (manifest.IsPackageRoleSlug). That one is left out, and said, rather than
	// taking every other app of the registry with it.
	apps = slices.DeleteFunc(apps, func(app manifest.CatalogApp) bool {
		refused := app.Manifest.IsPackage() && !manifest.IsPackageRoleSlug(app.Slug)
		if refused {
			slog.Error("catalog: a package is left out: its slug ends in -tenant, which names another package's database role; "+
				"its publisher has to give it another", "app_id", app.ID, "slug", app.Slug)
		}
		return refused
	})
	// Before validation, not after: a registry that has not republished since a
	// platform app was renamed is signing a document that is correct about
	// everything except the name, and validation is where the old name would
	// otherwise be met as an app this build does not have.
	//
	// DEPRECATED: remove in vNEXT — see alias.go.
	apps, err = p.overBundled(apps)
	if err != nil {
		return nil, time.Time{}, err
	}
	if err := manifest.ValidateCatalog(apps, p.cfg.PlatformVersion); err != nil {
		return nil, time.Time{}, err
	}
	if err := p.check(apps); err != nil {
		return nil, time.Time{}, err
	}
	return apps, generatedAt, nil
}

// verifySigned checks a registry document's signature and reads when it was
// generated, and nothing more.
//
// generated_at has to be a time this can order, not merely a signed string: a
// document whose age cannot be compared is a document that cannot be refused
// for being old, which is the one property the field is signed to give.
func (p *Provider) verifySigned(body []byte) (signedCatalog, time.Time, error) {
	var doc signedCatalog
	if err := json.Unmarshal(body, &doc); err != nil {
		return doc, time.Time{}, fmt.Errorf("unmarshal registry catalog: %w", err)
	}
	if len(doc.Apps) == 0 {
		return doc, time.Time{}, errors.New("registry catalog carries no apps")
	}

	signature, err := base64.StdEncoding.DecodeString(doc.Signature)
	if err != nil {
		return doc, time.Time{}, fmt.Errorf("decode catalog signature: %w", err)
	}
	if !ed25519.Verify(p.cfg.PublicKey, signedMessage(doc), signature) {
		return doc, time.Time{}, fmt.Errorf("catalog signature does not verify (key_id %q)", doc.KeyID)
	}
	generatedAt, err := time.Parse(time.RFC3339Nano, doc.GeneratedAt)
	if err != nil {
		return doc, time.Time{}, fmt.Errorf("catalog generated_at %q is not an RFC 3339 time: %w", doc.GeneratedAt, err)
	}
	return doc, generatedAt, nil
}

// overBundled lays the bundled file over a registry document: every app this
// release ships is described by the file it shipped with, and the registry
// contributes only the apps this binary does not carry — external apps, and
// other deployments' modules, which the store shows as not runnable here.
//
// One registry serves every deployment, and two deployments compile the same
// module at different versions (contract-mn ahead of the products that embed
// it). Taken whole, the document matched at most one of them: everyone else's
// Verify refused it for a version mismatch and fell back to the file, losing
// every external app with it. A compiled module cannot be updated by a
// catalogue anyway — only by a new binary, which brings its own file.
//
// A registry entry that reuses a bundled slug, or declares a bundled app's
// permission, under another id is dropped rather than allowed to fail
// validation for the whole document.
func (p *Provider) overBundled(remote []manifest.CatalogApp) ([]manifest.CatalogApp, error) {
	if p.cfg.FilePath == "" {
		return remote, nil
	}
	bundled, err := LoadFile(p.cfg.FilePath, p.cfg.PlatformVersion)
	if err != nil {
		return nil, fmt.Errorf("bundled catalog: %w", err)
	}
	ids, slugs := make(map[string]bool, len(bundled)), make(map[string]bool, len(bundled))
	codes := map[string]string{}
	for _, app := range bundled {
		ids[app.ID], slugs[app.Slug] = true, true
		for _, perm := range app.Manifest.Permissions {
			codes[perm.Code] = app.ID
		}
	}
	merged := append([]manifest.CatalogApp(nil), bundled...)
	for _, app := range remote {
		if ids[app.ID] || slugs[app.Slug] {
			continue
		}
		taken := slices.IndexFunc(app.Manifest.Permissions, func(perm nexus.PermissionDefinition) bool { return codes[perm.Code] != "" })
		if taken >= 0 {
			code := app.Manifest.Permissions[taken].Code
			slog.Error("catalog: an app of the registry is left out: it declares a permission of an app this deployment carries",
				"app_id", app.ID, "permission", code, "owner", codes[code])
			continue
		}
		merged = append(merged, app)
	}
	return merged, nil
}
