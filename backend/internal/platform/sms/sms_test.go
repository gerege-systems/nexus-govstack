/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package sms

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestNormalize(t *testing.T) {
	for raw, want := range map[string]string{
		"99112233": "99112233", "9911 2233": "99112233", "+976-99112233": "99112233",
		"976 99 11 22 33": "99112233", "(+976) 8811-2233": "88112233",
		"59112233": "", "9911223": "", "99+112233": "", "abc": "", "": "",
	} {
		got, ok := Normalize(raw)
		if got != want || ok != (want != "") {
			t.Errorf("Normalize(%q) = %q, %v; want %q", raw, got, ok, want)
		}
	}
}

func TestSendRetriesOnlyTheGatewaysFailures(t *testing.T) {
	retryAfter = 0
	var calls atomic.Int32
	status := http.StatusBadGateway
	reply := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("X-API-Key") != "k" {
			t.Errorf("key %q", r.Header.Get("X-API-Key"))
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	defer srv.Close()
	t.Setenv("GEREGE_API_URL", srv.URL)
	t.Setenv("GEREGE_API_KEY", "k")

	if err := Send(context.Background(), "99112233", "x"); err == nil || calls.Load() != 2 {
		t.Fatalf("5xx: err %v after %d calls; want an error after 2", err, calls.Load())
	}
	calls.Store(0)
	status = http.StatusBadRequest
	if err := Send(context.Background(), "99112233", "x"); !errors.Is(err, ErrRejected) || calls.Load() != 1 {
		t.Fatalf("4xx: err %v after %d calls; want ErrRejected after 1", err, calls.Load())
	}
	status = http.StatusOK
	if err := Send(context.Background(), "99112233", "x"); err != nil {
		t.Fatal(err)
	}
	reply = `{"code":200,"result":{"items":[{"is_sent":0,"message_text":"failed"}]}}`
	if err := Send(context.Background(), "99112233", "x"); !errors.Is(err, ErrRejected) {
		t.Fatalf("is_sent 0: err %v; want ErrRejected", err)
	}
	reply = `{"code":200,"result":{"items":[{"is_sent":1,"message_text":"sent"}]}}`
	if err := Send(context.Background(), "99112233", "x"); err != nil {
		t.Fatal(err)
	}
}
