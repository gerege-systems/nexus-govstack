// Command messaging is the Messaging building block: other systems hand it a
// message for a person, and it queues, sends, retries and reports.
// README.en.md says how to run it.
package main

import (
	"embed"
	"io/fs"
	"log/slog"
	"os"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
)

//go:embed migrations/*.sql
var migrations embed.FS

//go:embed web
var web embed.FS

//go:embed openapi.json
var openAPI []byte

const (
	permSend = "messages.send"
	permRead = "messages.read"

	eventDelivered = "message.delivered"
	eventBounced   = "message.bounced"
	eventNotSent   = "message.not_sent"
	eventReply     = "message.reply"
)

func options() blocksdk.Options {
	sql, _ := fs.Sub(migrations, "migrations")
	tab, _ := fs.Sub(web, "web")
	return blocksdk.Options{
		ID:          "mn.gerege.messaging",
		Permissions: []string{permSend, permRead},
		Events:      []string{eventDelivered, eventBounced, eventNotSent, eventReply},
		Migrations:  sql,
		OpenAPI:     openAPI,
		Web:         tab,
	}
}

func main() {
	c, err := configFromEnv(os.Getenv)
	if err != nil {
		slog.Error("messaging cannot start", "error", err)
		os.Exit(1)
	}
	blocksdk.Main(options(), func(b *blocksdk.Block) { setup(b, c) })
}

// setup adds the block's routes and its work to b.
func setup(b *blocksdk.Block, c config) *messaging {
	m := &messaging{Block: b, config: c}

	b.Router.Post("/v1/messages", b.For(permSend, m.create))
	b.Router.Get("/v1/messages/{id}", b.For(permRead, m.show))
	b.Router.Post("/v1/messages/{id}/cancel", b.For(permSend, m.cancel))
	b.Router.Post("/v1/messages/{id}/resend", b.For(permSend, m.resend))

	b.Router.Post("/send/email/single", m.govstack(permSend, m.sendEmail))
	b.Router.Post("/send/email/batch", m.govstack(permSend, m.sendEmail))
	b.Router.Get("/status/email", m.govstack(permRead, m.emailStatus))
	b.Router.Post("/callback/email", m.govstack(permSend, m.emailReply))

	b.Every("messaging-prepare", time.Second, m.prepareDue)
	if m.channels["email"] != nil {
		b.Every("messaging-email", time.Second, m.sender("email"))
	}
	if m.channels["sms"] != nil {
		b.Every("messaging-sms", time.Second, m.sender("sms"))
	}
	b.Every("messaging-sweep", time.Hour, m.sweep)
	return m
}
