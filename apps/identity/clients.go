package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/go-jose/go-jose/v4"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// GovStack's API answers a request it understood with 200, and says in errors
// what was wrong with it.
type envelope struct {
	ResponseTime string     `json:"responseTime"`
	Response     any        `json:"response"`
	Errors       []errorDoc `json:"errors"`
}

type errorDoc struct {
	ErrorCode    string `json:"errorCode"`
	ErrorMessage string `json:"errorMessage"`
}

// mistake is what is wrong with a request, by GovStack's code for it.
type mistake string

func (m mistake) Error() string { return string(m) }

var mistakes = map[mistake]string{
	"invalid_request":          "the body has to be JSON with a requestTime (ISO 8601) and a request",
	"duplicate_client_id":      "there is a client with this id",
	"invalid_client_id":        "no such client of yours, or an id that is empty or longer than 50 characters",
	"invalid_client_name":      "a name has 1 to 256 characters",
	"invalid_rp_id":            "a relying party's id has 1 to 50 characters",
	"invalid_public_key":       "the key has to be a public JWK: RSA of 2048 bits or more, or EC P-256",
	"invalid_input":            "status is active or inactive",
	"invalid_claim":            "userClaims has a claim that is not known, or none",
	"invalid_acr":              "authContextRefs has a class that is not known, or none",
	"invalid_uri":              "logoUri has to be an https address, and backchannelLogoutUri one on the site of a redirectUri",
	"invalid_redirect_uri":     "redirectUris has to have https addresses, each once and without a fragment",
	"invalid_grant_type":       "the one grant type is authorization_code",
	"invalid_client_auth":      "clientAuthMethods is private_key_jwt with a publicKey, or client_secret_basic and client_secret_post with a random clientSecret of 43 to 200 characters",
	"invalid_transaction_id":   "no such transaction, or it is over",
	"invalid_transaction":      "the transaction cannot do this now",
	"invalid_link_code":        "no such code, or it has run out",
	"invalid_identifier":       "individualId is missing",
	"invalid_no_of_challenges": "one challenge is needed",
	"auth_failed":              "the person did not prove who they are",
	"invalid_accepted_claim":   "acceptedClaims has a claim that the client did not ask for",
	"invalid_permitted_scope":  "permittedAuthorizeScopes has a scope that the client did not ask for",
	"response_timeout":         "the person has not finished yet; ask again",
	"unknown_error":            "something went wrong",
}

func respond(w http.ResponseWriter, r *http.Request, response any, err error) {
	doc := envelope{ResponseTime: time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), Response: response, Errors: []errorDoc{}}
	var m mistake
	switch {
	case errors.As(err, &m):
		// GovStack's schema of this one wants its fields also when it failed.
		if _, ok := response.(authCode); !ok {
			doc.Response = struct{}{}
		}
		doc.Errors = append(doc.Errors, errorDoc{string(m), mistakes[m]})
	case err != nil:
		blocksdk.Broken(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusOK, doc)
}

// read takes GovStack's {requestTime, request}. A field it does not know is
// left alone: GovStack's own clients send some.
func read(r *http.Request, dst any) error {
	var body struct {
		RequestTime string          `json:"requestTime"`
		Request     json.RawMessage `json:"request"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return mistake("invalid_request")
	}
	if _, err := time.Parse(time.RFC3339, body.RequestTime); err != nil {
		return mistake("invalid_request")
	}
	if err := json.Unmarshal(body.Request, dst); err != nil {
		return mistake("invalid_request")
	}
	return nil
}

var knownACRs = []string{"idbb:acr:static-code", "idbb:acr:generated-code", "idbb:acr:linked-wallet",
	"idbb:acr:biometrics", "idbb:acr:biometrics-generated-code", "idbb:acr:linked-wallet-static-code"}

type clientBody struct {
	ClientID          string          `json:"clientId"`
	ClientName        string          `json:"clientName"`
	RelyingPartyID    string          `json:"relyingPartyId"`
	Status            string          `json:"status"`
	LogoURI           string          `json:"logoUri"`
	RedirectURIs      []string        `json:"redirectUris"`
	PublicKey         json.RawMessage `json:"publicKey"`
	UserClaims        []string        `json:"userClaims"`
	AuthContextRefs   []string        `json:"authContextRefs"`
	GrantTypes        []string        `json:"grantTypes"`
	ClientAuthMethods []string        `json:"clientAuthMethods"`
	// ClientSecret is instead of a key, for software that has only a secret.
	ClientSecret string `json:"clientSecret"`
	// BackchannelLogoutURI is told when a person signs out.
	BackchannelLogoutURI string `json:"backchannelLogoutUri"`
}

func length(s string, most int) bool { return s != "" && utf8.RuneCountInString(s) <= most }

var secretMethods = []string{"client_secret_basic", "client_secret_post"}

// bySecret reports whether the client is one that has a secret and no key.
func (c clientBody) bySecret() bool {
	return len(c.ClientAuthMethods) > 0 && subset(c.ClientAuthMethods, secretMethods)
}

// goodSecret is one that was made at random: 32 bytes are 43 characters.
func goodSecret(s string) bool {
	return len(s) >= 43 && len(s) <= 200 && !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' })
}

func only(list []string, one string) bool { return len(list) == 1 && list[0] == one }

// profile checks what both creating and updating send.
func (i *identity) profile(c clientBody) error {
	switch {
	case !length(strings.TrimSpace(c.ClientName), 256):
		return mistake("invalid_client_name")
	case !length(c.LogoURI, 1024) || !i.address(c.LogoURI):
		return mistake("invalid_uri")
	case len(c.AuthContextRefs) == 0 || !subset(c.AuthContextRefs, slices.Concat(knownACRs, levels)):
		return mistake("invalid_acr")
	case len(c.UserClaims) == 0 || !subset(c.UserClaims, knownClaims):
		return mistake("invalid_claim")
	case !only(c.GrantTypes, "authorization_code"):
		return mistake("invalid_grant_type")
	case !only(c.ClientAuthMethods, "private_key_jwt") && !c.bySecret():
		return mistake("invalid_client_auth")
	case len(c.RedirectURIs) == 0 || len(c.RedirectURIs) > 20 || slices.ContainsFunc(c.RedirectURIs, func(u string) bool { return !i.address(u) }),
		len(slices.Compact(slices.Sorted(slices.Values(c.RedirectURIs)))) != len(c.RedirectURIs):
		return mistake("invalid_redirect_uri")
	case c.BackchannelLogoutURI != "" && (!i.address(c.BackchannelLogoutURI) || !onSiteOf(c.BackchannelLogoutURI, c.RedirectURIs)):
		return mistake("invalid_uri")
	}
	return nil
}

// onSiteOf reports whether an address is on the same site as one of the others.
func onSiteOf(address string, others []string) bool {
	want, err := url.Parse(address)
	return err == nil && slices.ContainsFunc(others, func(o string) bool {
		own, err := url.Parse(o)
		return err == nil && own.Scheme == want.Scheme && own.Host == want.Host
	})
}

func (i *identity) address(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Host != "" && u.User == nil && !strings.Contains(raw, "#") &&
		(u.Scheme == "https" || u.Scheme == "http" && i.plainHTTP)
}

// publicKey reads a client's key, a JWK or the text of one.
func publicKey(raw json.RawMessage) (*jose.JSONWebKey, error) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		raw = json.RawMessage(text)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, mistake("invalid_public_key")
	}
	// GovStack's own examples leave the exponent out. It is 65537 in practice,
	// and with a wrong one the client's signatures just do not verify.
	if fields["kty"] == "RSA" && fields["e"] == nil {
		fields["e"] = "AQAB"
	}
	whole, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	var key jose.JSONWebKey
	if err := key.UnmarshalJSON(whole); err != nil || !key.Valid() || !key.IsPublic() {
		return nil, mistake("invalid_public_key")
	}
	switch k := key.Key.(type) {
	case *rsa.PublicKey:
		if k.N.BitLen() < 2048 || k.N.BitLen() > 8192 || k.E < 3 || k.E%2 == 0 {
			return nil, mistake("invalid_public_key")
		}
	case *ecdsa.PublicKey:
		if k.Curve.Params().Name != "P-256" {
			return nil, mistake("invalid_public_key")
		}
	default:
		return nil, mistake("invalid_public_key")
	}
	key.Certificates, key.CertificatesURL, key.CertificateThumbprintSHA1, key.CertificateThumbprintSHA256 = nil, nil, nil, nil
	return &key, nil
}

func (i *identity) createClient(w http.ResponseWriter, r *http.Request, owner blocksdk.Client) {
	var c clientBody
	err := read(r, &c)
	if err == nil {
		err = i.insertClient(r.Context(), owner, c)
	}
	respond(w, r, map[string]string{"clientId": c.ClientID}, err)
}

func (i *identity) insertClient(ctx context.Context, owner blocksdk.Client, c clientBody) error {
	if !length(c.ClientID, 50) || strings.TrimSpace(c.ClientID) != c.ClientID {
		return mistake("invalid_client_id")
	}
	if !length(c.RelyingPartyID, 50) {
		return mistake("invalid_rp_id")
	}
	if err := i.profile(c); err != nil {
		return err
	}
	if ownNumbers(c.UserClaims) && !owner.Can(permIntrospect) {
		return mistake("invalid_claim")
	}
	if there, err := i.sameClient(ctx, owner, c); err != nil || there {
		return err
	}
	kept, secretHash, err := c.proof()
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, i.DB(), func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO clients (id, owner_id, name, relying_party, logo_uri, redirect_uris, acrs, claims, public_key, secret_hash, backchannel_logout_uri)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`, c.ClientID, owner.ID, strings.TrimSpace(c.ClientName), c.RelyingPartyID, c.LogoURI,
			c.RedirectURIs, c.AuthContextRefs, c.UserClaims, kept, secretHash, c.BackchannelLogoutURI)
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			return mistake("duplicate_client_id")
		}
		if err != nil {
			return err
		}
		return blocksdk.Audit(ctx, tx, blocksdk.Entry{Actor: owner.Actor(), Action: "client.create", Target: "oidc-client:" + c.ClientID,
			Detail: map[string]any{"claims": c.UserClaims, "redirectUris": c.RedirectURIs}})
	})
}

// sameClient reports whether the client is there just as it is asked for: a
// system that got no answer may ask again. Any other client of that id is a
// mistake.
func (i *identity) sameClient(ctx context.Context, owner blocksdk.Client, c clientBody) (bool, error) {
	var ownerID string
	var kept *string
	var secretHash []byte
	there := clientBody{ClientID: c.ClientID}
	err := i.DB().QueryRow(ctx, `SELECT owner_id::text, name, relying_party, logo_uri, redirect_uris, acrs, claims, public_key::text, secret_hash, backchannel_logout_uri FROM clients WHERE id = $1`, c.ClientID).
		Scan(&ownerID, &there.ClientName, &there.RelyingPartyID, &there.LogoURI, &there.RedirectURIs, &there.AuthContextRefs, &there.UserClaims, &kept, &secretHash, &there.BackchannelLogoutURI)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	same := ownerID == owner.ID && c.proves(kept, secretHash) && there.ClientName == strings.TrimSpace(c.ClientName) &&
		there.RelyingPartyID == c.RelyingPartyID && there.LogoURI == c.LogoURI && slices.Equal(there.RedirectURIs, c.RedirectURIs) &&
		slices.Equal(there.AuthContextRefs, c.AuthContextRefs) && slices.Equal(there.UserClaims, c.UserClaims) &&
		there.BackchannelLogoutURI == c.BackchannelLogoutURI
	if !same {
		return false, mistake("duplicate_client_id")
	}
	return true, nil
}

// proof is what is kept to know the client by: its key, or its secret's hash.
func (c clientBody) proof() (key *string, secretHash []byte, err error) {
	if c.bySecret() {
		if !goodSecret(c.ClientSecret) || len(c.PublicKey) > 0 && string(c.PublicKey) != "null" {
			return nil, nil, mistake("invalid_client_auth")
		}
		return nil, hashed(c.ClientSecret), nil
	}
	if c.ClientSecret != "" {
		return nil, nil, mistake("invalid_client_auth")
	}
	k, err := publicKey(c.PublicKey)
	if err != nil {
		return nil, nil, err
	}
	raw, err := k.MarshalJSON()
	text := string(raw)
	return &text, nil, err
}

// proves reports whether that is the same as what is kept.
func (c clientBody) proves(kept *string, secretHash []byte) bool {
	key, hash, err := c.proof()
	if err != nil || (key == nil) != (kept == nil) || !bytes.Equal(hash, secretHash) {
		return false
	}
	if key == nil {
		return true
	}
	a, errA := publicKey(json.RawMessage(*kept))
	b, errB := publicKey(json.RawMessage(*key))
	return errA == nil && errB == nil && reflect.DeepEqual(a.Key, b.Key)
}

// updateClient changes a client's profile. Its key and its relying party stay:
// a client whose private key is lost is made anew.
func (i *identity) updateClient(w http.ResponseWriter, r *http.Request, owner blocksdk.Client) {
	id := chi.URLParam(r, "client_id")
	var c clientBody
	err := read(r, &c)
	if err == nil {
		err = i.profile(c)
	}
	if err == nil && ownNumbers(c.UserClaims) && !owner.Can(permIntrospect) {
		err = mistake("invalid_claim")
	}
	if err == nil && c.Status != "active" && c.Status != "inactive" {
		err = mistake("invalid_input")
	}
	if err == nil {
		err = pgx.BeginFunc(r.Context(), i.DB(), func(tx pgx.Tx) error {
			tag, err := tx.Exec(r.Context(), `UPDATE clients SET name = $3, logo_uri = $4, redirect_uris = $5, acrs = $6, claims = $7, active = $8, backchannel_logout_uri = $9 WHERE id = $1 AND owner_id = $2`,
				id, owner.ID, strings.TrimSpace(c.ClientName), c.LogoURI, c.RedirectURIs, c.AuthContextRefs, c.UserClaims, c.Status == "active", c.BackchannelLogoutURI)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return mistake("invalid_client_id")
			}
			return blocksdk.Audit(r.Context(), tx, blocksdk.Entry{Actor: owner.Actor(), Action: "client.update", Target: "oidc-client:" + id,
				Detail: map[string]any{"claims": c.UserClaims, "redirectUris": c.RedirectURIs, "status": c.Status}})
		})
	}
	respond(w, r, map[string]string{"clientId": id}, err)
}

// client is a registered one, as the sign-in needs it.
type client struct {
	id, owner, name, party, logo string
	redirects, acrs, claims      []string
	key                          jose.JSONWebKey // or
	secret                       []byte          // its hash
}

// clientByID gives nil for one that is not there or not active.
func (i *identity) clientByID(ctx context.Context, id string) (*client, error) {
	var c client
	var key []byte
	err := i.DB().QueryRow(ctx, `SELECT id, owner_id::text, name, relying_party, logo_uri, redirect_uris, acrs, claims, public_key, secret_hash FROM clients WHERE id = $1 AND active`, id).
		Scan(&c.id, &c.owner, &c.name, &c.party, &c.logo, &c.redirects, &c.acrs, &c.claims, &key, &c.secret)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if key == nil {
		return &c, nil
	}
	return &c, c.key.UnmarshalJSON(bytes.TrimSpace(key))
}
