package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk/blocktest"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// The manifest is what a platform's catalogue takes in.
func TestTheManifestIsValid(t *testing.T) {
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m catalog.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if err := catalog.ValidateManifest(m, "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if m.ID != options().ID {
		t.Errorf("the manifest is of %s and the block is %s", m.ID, options().ID)
	}
}

func TestTheDocumentDescribesTheRoutes(t *testing.T) {
	if err := blocktest.New(t, options(), routes).CheckOpenAPI(); err != nil {
		t.Error(err)
	}
}

func TestARecordIsItsClientsOwnAuditedAndAnnounced(t *testing.T) {
	b := blocktest.New(t, options(), routes)
	client, key := b.Key(permRead, permWrite, "webhooks")
	_, other := b.Key(permRead)
	b.Do(201, "POST", "/webhooks", key, `{"url":"https://example.mn/hook","events":["record.created"]}`)

	b.Do(401, "POST", "/v1/records", "", `{"title":"First"}`)
	b.Do(403, "POST", "/v1/records", other, `{"title":"First"}`)
	b.Do(400, "POST", "/v1/records", key, `{"title":"  "}`)
	var made Record
	if err := json.Unmarshal(b.Do(201, "POST", "/v1/records", key, `{"title":" First "}`).Body.Bytes(), &made); err != nil {
		t.Fatal(err)
	}
	if made.Title != "First" {
		t.Errorf("stored %q", made.Title)
	}
	b.Do(200, "GET", "/v1/records/"+made.ID, key, "")
	b.Do(404, "GET", "/v1/records/"+made.ID, other, "")
	if list := b.Do(200, "GET", "/v1/records", other, "").Body.String(); strings.Contains(list, made.ID) {
		t.Error("another client sees the record")
	}

	var audited, announced int
	if err := b.DB().QueryRow(context.Background(), `SELECT
		(SELECT count(*) FROM block_audit WHERE action = 'record.create' AND target = 'record:' || $1 AND actor = 'client:' || $2),
		(SELECT count(*) FROM block_deliveries)`, made.ID, client.ID).Scan(&audited, &announced); err != nil {
		t.Fatal(err)
	}
	if audited != 1 || announced != 1 {
		t.Errorf("%d audit entries and %d events", audited, announced)
	}
}
