/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
)

// The log leaves the deployment (a collector, a vendor); the row does not. So
// the line carries the tag a collector routes by and none of the person's data.
func TestTheAuditLineIsTaggedAndNamesNobody(t *testing.T) {
	var out bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(telemetry.NewContextHandler(slog.NewJSONHandler(&out, nil))))
	t.Cleanup(func() { slog.SetDefault(before) })

	details := map[string]any{
		"email": "bat@example.mn", "client_id": "app_notes",
		"nested": map[string]any{"phone": "99112233", "to": []string{"dorj@example.mn", "kept"}},
	}
	logEvent(context.Background(), "", "user-1", "auth.login", "session", details)

	line := out.String()
	for _, leaked := range []string{"bat@", "99112233", "dorj@"} {
		if strings.Contains(line, leaked) {
			t.Errorf("the log names a person (%s): %s", leaked, line)
		}
	}
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["log_type"] != "security" || got["action"] != "auth.login" {
		t.Errorf("not tagged as a security event: %s", line)
	}
	if !strings.Contains(line, "app_notes") || !strings.Contains(line, "kept") {
		t.Errorf("more was redacted than personal data: %s", line)
	}
	if stamp, _ := got["timestamp"].(string); !strings.HasSuffix(stamp, "Z") {
		t.Errorf("the timestamp is not UTC: %q", stamp)
	}
	if details["email"] != "bat@example.mn" {
		t.Error("the details the audit row is written from were changed")
	}
}
