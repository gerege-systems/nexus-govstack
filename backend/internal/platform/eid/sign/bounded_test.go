/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package sign

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestBoundedPDFWorkGivesUpOnASlowDocument(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	start := time.Now()
	_, err := boundedPDFWork(context.Background(), 50*time.Millisecond, func() ([]byte, error) {
		<-release
		return nil, nil
	})
	if !errors.Is(err, ErrPDFTooSlow) {
		t.Fatalf("got %v, want ErrPDFTooSlow", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the caller waited %v for work that should have been abandoned", elapsed)
	}
}

func TestBoundedPDFWorkSurvivesAPanickingParser(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	_, err := boundedPDFWork(context.Background(), time.Second, func() ([]byte, error) {
		panic("malformed xref")
	})
	if err == nil {
		t.Fatal("a panic in the parser was reported as success")
	}
	// Named, so a caller can tell a panic from a state that is gone, and with
	// the words it always had.
	if !errors.Is(err, ErrPDFPanicked) || err.Error() != "eidsign: the document could not be processed: malformed xref" {
		t.Fatalf("got %v, want ErrPDFPanicked carrying the panic's value", err)
	}
	// The stack is the only record of where: no HTTP recoverer sees this
	// goroutine, and the error carries the value alone.
	if n := strings.Count(logged.String(), "level=ERROR"); n != 1 || !strings.Contains(logged.String(), "bounded_test.go") {
		t.Fatalf("want the panic logged once with its stack, got %d lines:\n%s", n, &logged)
	}
}

func TestBoundedPDFWorkReturnsTheResult(t *testing.T) {
	out, err := boundedPDFWork(context.Background(), time.Second, func() ([]byte, error) {
		return []byte("%PDF-signed"), nil
	})
	if err != nil || !bytes.Equal(out, []byte("%PDF-signed")) {
		t.Fatalf("got (%q, %v)", out, err)
	}
}
