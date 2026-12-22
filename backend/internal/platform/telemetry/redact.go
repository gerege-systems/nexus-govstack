/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package telemetry

import "strings"

// LogTypeSecurity is the log_type of a security event: a sign-in, a change of
// role, a consent. A line without log_type is the functional log.
const LogTypeSecurity = "security"

const redacted = "[redacted]"

// personalKeys are the detail names whose value is a person's own data. "name"
// and "value" are here because what they hold depends on the act.
var personalKeys = map[string]bool{
	"email": true, "phone": true, "name": true, "first_name": true, "last_name": true,
	"family_name": true, "username": true, "civil_id": true, "reg_number": true,
	"national_id": true, "birth_date": true, "address": true, "ip_address": true, "value": true,
}

// Redact copies an audit event's details for the log, without personal data
// (GovStack govstack-cfr-security#req-16). A value goes by its key, or by
// looking like an e-mail address. Which keys were there stays visible. The
// argument is not changed: the audit row is written from it.
func Redact(details map[string]any) map[string]any {
	out := make(map[string]any, len(details))
	for key, value := range details {
		if personalKeys[strings.ToLower(key)] {
			out[key] = redacted
			continue
		}
		out[key] = redactValue(value)
	}
	return out
}

func redactValue(value any) any {
	switch v := value.(type) {
	case string:
		if strings.Contains(v, "@") {
			return redacted
		}
	case map[string]any:
		return Redact(v)
	case []string:
		out := make([]string, len(v))
		for i, item := range v {
			out[i], _ = redactValue(item).(string)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = redactValue(item)
		}
		return out
	}
	return value
}
