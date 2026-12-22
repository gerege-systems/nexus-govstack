/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Lists and rotates the OpenID Connect provider's id_token signing key.
 */

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/oauthserver"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	rotate := flag.Bool("rotate", false,
		"make a new key the active one; the previous key stays in the JWKS until its tokens expire")
	seal := flag.Bool("seal", false,
		"seal every key still stored as plain PEM (the API also does this when it starts)")
	flag.Usage = usage
	flag.Parse()

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		fail("DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	db, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		fail("could not connect to the database: %v", err)
	}
	defer db.Close()
	store := oauthserver.NewStore(db)

	switch {
	case *rotate:
		rotation, err := store.RotateSigningKey(ctx)
		if err != nil {
			fail("%v", err)
		}
		printJSON(rotation)
	case *seal:
		sealed, err := store.SealLegacySigningKeys(ctx)
		if err != nil {
			fail("%v", err)
		}
		fmt.Printf("sealed %d key(s)\n", sealed)
	default:
		keys, err := store.SigningKeys(ctx)
		if err != nil {
			fail("%v", err)
		}
		printJSON(keys)
	}
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fail("%v", err)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `oidc-signing-key — list or rotate the id_token signing key.

Usage:
  DATABASE_URL=... INTEGRATION_ENCRYPTION_KEY=... oidc-signing-key            # list (no private material)
  DATABASE_URL=... INTEGRATION_ENCRYPTION_KEY=... oidc-signing-key -rotate
  DATABASE_URL=... INTEGRATION_ENCRYPTION_KEY=... oidc-signing-key -seal

Run with the API's own DATABASE_URL and INTEGRATION_ENCRYPTION_KEY: a key
sealed with a different encryption key cannot be opened by the API. Every
replica starts signing with the new key within five minutes; the retired key
stays published in /.well-known/jwks.json for 1h15m. See docs/OPERATIONS.md.

`)
	flag.PrintDefaults()
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "oidc-signing-key: "+format+"\n", args...)
	os.Exit(1)
}
