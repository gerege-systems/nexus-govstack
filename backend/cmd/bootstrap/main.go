/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Command bootstrap makes a person an administrator of the deployment, or
// takes it away. It is how the first administrator is made: the person signs
// up the ordinary way (e-ID, passkey), and whoever runs the server promotes
// them from its shell.
//
//	bootstrap -email you@example.mn
//	bootstrap -email them@example.mn -revoke
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/admin"
)

func main() {
	email := flag.String("email", "", "the e-mail address of an existing, active account")
	revoke := flag.Bool("revoke", false, "take administration away instead of granting it")
	flag.Parse()
	if *email == "" {
		fmt.Fprintln(os.Stderr, "usage: bootstrap -email <address> [-revoke]")
		os.Exit(2)
	}

	url := os.Getenv("DATABASE_URL")
	if url == "" {
		fail("DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	db, err := pgxpool.New(ctx, url)
	if err != nil {
		fail("could not connect to the database: %v", err)
	}
	defer db.Close()

	change, verb := admin.Promote, "is now an administrator"
	if *revoke {
		change, verb = admin.Demote, "is no longer an administrator"
	}
	id, err := change(ctx, db, *email)
	switch {
	case errors.Is(err, admin.ErrNoSuchUser):
		fail("%v; the person signs up first, then this command promotes them", err)
	case err != nil:
		fail("%v", err)
	}
	fmt.Printf("%s %s (%s)\n", *email, verb, id)
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "bootstrap: "+format+"\n", args...)
	os.Exit(1)
}
