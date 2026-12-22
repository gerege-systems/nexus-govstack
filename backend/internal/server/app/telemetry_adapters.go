/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package app

import (
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// asSignatureCounter lets a module count a signature without reaching the
// registry.
//
// The registry stays here on purpose. A module that could declare its own
// metric could declare one with a workspace label, and no metric on this platform
// carries one — a cardinality decision that has to hold for every app, not just
// the ones that read the guidance.
func asSignatureCounter() nexus.SignatureCounter { return signatureCounter{} }

type signatureCounter struct{}

func (signatureCounter) Signed(rail string, ok bool) { telemetry.RecordDocumentSigned(rail, ok) }
