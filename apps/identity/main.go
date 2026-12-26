// Command identity is the Identity building block: it says who somebody is, by
// asking the national electronic identity, and lets a person decide what of
// that another system gets. README.en.md says how to run it.
package main

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
)

//go:embed migrations/*.sql
var migrations embed.FS

//go:embed web
var web embed.FS

//go:embed page
var page embed.FS

//go:embed openapi.json
var openAPI []byte

const (
	permClients = "identity.clients"
	permVerify  = "identity.verify"
	permLink    = "identity.link"
	permManage  = "identity.manage"
	permAudit   = "identity.audit"
	// permIntrospect is for the platform's other blocks, E-Signature for one.
	permIntrospect = "identity.introspect"

	eventCreated  = "identity.created"
	eventUpdated  = "identity.updated"
	eventDisabled = "identity.disabled"
	eventEnabled  = "identity.enabled"
)

func options() blocksdk.Options {
	sql, _ := fs.Sub(migrations, "migrations")
	tab, _ := fs.Sub(web, "web")
	return blocksdk.Options{
		ID:          "mn.gerege.identity",
		Permissions: []string{permClients, permVerify, permLink, permManage, permAudit, permIntrospect},
		Events:      []string{eventCreated, eventUpdated, eventDisabled, eventEnabled},
		Migrations:  sql,
		OpenAPI:     openAPI,
		Web:         tab,
	}
}

func main() {
	s, err := settingsFromEnv()
	// The key command needs only the database.
	if err != nil && len(os.Args) == 1 {
		slog.Error("identity cannot start", "error", err)
		os.Exit(1)
	}
	blocksdk.Main(options(), func(b *blocksdk.Block) { setup(b, s) })
}

type settings struct {
	provider provider
	// issuer is the address people and clients reach the block at.
	issuer string
	// walletLink is what the QR code for a wallet says; the code goes at its
	// end. Empty means that the page offers no wallet.
	walletLink string
	// plainHTTP takes addresses of clients without TLS, for tests.
	plainHTTP bool
	// letters go to people through the Messaging block.
	letters letters
}

func settingsFromEnv() (settings, error) {
	s := settings{issuer: strings.TrimRight(os.Getenv("IDENTITY_ISSUER"), "/"), walletLink: os.Getenv("IDENTITY_WALLET_LINK"), plainHTTP: forTests()}
	u, err := url.Parse(s.issuer)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || (u.Scheme != "https" && (u.Scheme != "http" || !s.plainHTTP)) {
		return s, errors.New("IDENTITY_ISSUER is the block's own address, https://identity.example.mn for example, without a path")
	}
	if s.letters, err = lettersFromEnv(s.plainHTTP); err != nil {
		return s, err
	}
	s.provider, err = providerFromEnv()
	return s, err
}

type identity struct {
	*blocksdk.Block
	settings
	keys keyRing
}

func setup(b *blocksdk.Block, s settings) *identity {
	i := &identity{Block: b, settings: s}
	r := b.Router
	r.Get("/.well-known/openid-configuration", i.discovery)
	r.Get("/.well-known/jwks.json", i.jwks)
	r.Get("/", i.front)
	r.Get("/authorize", i.authorize)
	r.Get("/authorize/{file}", i.pageFile)
	r.Get("/authorize/continue", i.continuePage)
	r.Get(returnPath, i.returnPage)
	r.Post("/authorize/start", i.startOnPage)
	r.Post("/authorize/qr", i.qrOnPage)
	r.Post("/authorize/return", i.returnOnPage)
	r.Post("/authorize/status", i.statusOnPage)
	r.Post("/authorize/consent", i.consentOnPage)
	r.Post("/authorize/passkey", i.passkeyOnPage)
	r.Post("/authorize/code", i.codeOnPage)
	r.Get("/me", i.mePage)
	r.Get("/me/sign-in", i.meSignIn)
	r.Post("/me/end", i.forMe(i.meEnd))
	r.Post("/me/withdraw", i.forMe(i.meWithdraw))
	r.Post("/me/close", i.forMe(i.meClose))
	r.Post("/me/open", i.forMe(i.meOpen))
	r.Post("/me/passkey", i.mePasskey)
	r.Post("/me/passkey/remove", i.forMe(i.meRemovePasskey))
	r.Post("/me/authenticator", i.forMe(i.meAuthenticator))
	r.Post("/me/authenticator/remove", i.forMe(i.meRemoveAuthenticator))
	r.Post("/oauth/token", i.token)
	r.Get("/oidc/userinfo", i.userinfo)
	r.Get("/oidc/logout", i.logout)
	r.Post("/oidc/logout", i.logout)
	r.Post("/oauth/introspect", b.For(permIntrospect, i.introspect))

	r.Post("/client-mgmt/oidc-client", b.For(permClients, i.createClient))
	r.Put("/client-mgmt/oidc-client/{client_id}", b.For(permClients, i.updateClient))

	r.Post("/linked-authorization/link-code", i.xsrf(i.linkCode))
	r.Post("/linked-authorization/link-status", i.xsrf(i.linkStatus))
	r.Post("/linked-authorization/link-auth-code", i.xsrf(i.linkAuthCode))
	r.Post("/linked-authorization/link-transaction", i.linkTransaction)
	r.Post("/linked-authorization/authenticate", i.linkedAuthenticate)
	r.Post("/linked-authorization/consent", i.linkedConsent)

	r.Post("/verifications", b.For(permVerify, i.startVerification))
	r.Get("/verifications/{id}", b.For(permVerify, i.readVerification))
	r.Get("/verifications/{id}/virtual-ids", i.present(i.listVirtualIDs))
	r.Post("/verifications/{id}/virtual-ids", i.present(i.makeVirtualID))
	r.Delete("/verifications/{id}/virtual-ids/{item}", i.present(i.revokeVirtualID))
	r.Get("/verifications/{id}/aliases", i.present(i.listAliases))
	r.Post("/verifications/{id}/aliases", i.present(i.attachAlias))
	r.Delete("/verifications/{id}/aliases/{item}", i.present(i.revokeAlias))
	r.Get("/verifications/{id}/external-identities", i.present(i.listExternal))
	r.Post("/verifications/{id}/external-identities", i.present(i.linkExternal))
	r.Delete("/verifications/{id}/external-identities/{item}", i.present(i.unlinkExternal))
	r.Get("/verifications/{id}/history", i.present(i.ownHistory))

	r.Get("/identity-events/{id}", b.For(blocksdk.PermWebhooks, i.readEvent))
	r.Post("/administration/status", b.For(permManage, i.setStatus))
	r.Post("/administration/history", b.For(permAudit, i.readHistory))

	b.Every("identity-clean", time.Minute, i.clean)
	b.Every("identity-logout", time.Second, i.sendLogouts)
	if s.letters.url != "" {
		b.Every("identity-notices", 5*time.Second, i.sendNotices)
	}
	return i
}

// clean takes away what has run out: nothing of a person stays longer than what
// it was given for. A transaction outlives its time by the ten minutes in which
// its attempts count as asks, but without the person's attributes.
func (i *identity) clean(ctx context.Context) error {
	for _, q := range []string{
		`DELETE FROM grants WHERE expires_at < now()`,
		// Its grants go with it, and the last of them may still be exchanged.
		`DELETE FROM sessions WHERE expires_at < now() - interval '15 minutes'`,
		`UPDATE attempts a SET attributes = NULL, provider_state = NULL FROM transactions t WHERE t.hash = a.transaction_hash
			AND (t.expires_at < now() OR t.completed_at IS NOT NULL) AND (a.attributes IS NOT NULL OR a.provider_state IS NOT NULL)`,
		`DELETE FROM transactions WHERE expires_at < now() - interval '10 minutes'`,
		`DELETE FROM attempts WHERE expires_at < now() - interval '1 day'`,
		`DELETE FROM signing_keys WHERE expires_at < now()`,
		`DELETE FROM authenticators WHERE confirmed_at IS NULL AND created_at < now() - interval '1 hour'`,
		`DELETE FROM browsers WHERE seen_at < now() - interval '400 days'`,
	} {
		if _, err := i.DB().Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// pageFile serves what the sign-in page is made of.
func (i *identity) pageFile(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/authorize/")
	if info, err := fs.Stat(page, "page/"+name); err != nil || info.IsDir() || strings.HasSuffix(name, ".html") {
		blocksdk.Fail(w, http.StatusNotFound, "NOT_FOUND", "no such file")
		return
	}
	if strings.HasSuffix(name, ".woff2") {
		w.Header().Set("Content-Type", "font/woff2")
		w.Header().Set("Cache-Control", "public, max-age=604800")
	}
	http.ServeFileFS(w, r, page, "page/"+name)
}
