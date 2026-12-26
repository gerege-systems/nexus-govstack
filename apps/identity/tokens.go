package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"maps"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
)

const (
	tokenLife = 10 * time.Minute
	keyLife   = 365 * 24 * time.Hour
	// A new key is made this long before the old one ends, which stays in the
	// list until then for what it has signed.
	keyOverlap = 30 * 24 * time.Hour
)

// signingKey signs what the block says to clients. GovStack's API wants RSA
// with a certificate, so these are not blocksdk's.
type signingKey struct {
	id      string
	key     *rsa.PrivateKey
	cert    []byte
	expires time.Time
}

type keyRing struct {
	mu   sync.Mutex
	keys []signingKey // the newest first
	read time.Time
}

func (i *identity) signingKeys(ctx context.Context) ([]signingKey, error) {
	i.keys.mu.Lock()
	defer i.keys.mu.Unlock()
	if time.Since(i.keys.read) < time.Minute {
		return i.keys.keys, nil
	}
	var keys []signingKey
	err := pgx.BeginFunc(ctx, i.DB(), func(tx pgx.Tx) error {
		// Copies of the block that start together make one key.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('identity signing keys'))`); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id, sealed, certificate, expires_at FROM signing_keys WHERE expires_at > now() ORDER BY created_at DESC`)
		if err != nil {
			return err
		}
		keys, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (signingKey, error) {
			var k signingKey
			var sealed []byte
			if err := row.Scan(&k.id, &sealed, &k.cert, &k.expires); err != nil {
				return k, err
			}
			der, err := i.Open(sealed, "key:"+k.id)
			if err != nil {
				return k, err
			}
			k.key, err = x509.ParsePKCS1PrivateKey(der)
			return k, err
		})
		if err != nil || len(keys) > 0 && time.Until(keys[0].expires) > keyOverlap {
			return err
		}
		made, err := i.newKey()
		if err != nil {
			return err
		}
		keys = append([]signingKey{made}, keys...)
		_, err = tx.Exec(ctx, `INSERT INTO signing_keys (id, sealed, certificate, expires_at) VALUES ($1, $2, $3, $4)`,
			made.id, i.Seal(x509.MarshalPKCS1PrivateKey(made.key), "key:"+made.id), made.cert, made.expires)
		return err
	})
	if err != nil {
		return nil, err
	}
	i.keys.keys, i.keys.read = keys, time.Now()
	return keys, nil
}

func (i *identity) newKey() (signingKey, error) {
	key, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		return signingKey{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return signingKey{}, err
	}
	now := time.Now().UTC().Truncate(time.Second)
	about := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: i.issuer}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(keyLife),
		KeyUsage: x509.KeyUsageDigitalSignature, BasicConstraintsValid: true}
	cert, err := x509.CreateCertificate(rand.Reader, about, about, key.Public(), key)
	if err != nil {
		return signingKey{}, err
	}
	print, err := (&jose.JSONWebKey{Key: key.Public()}).Thumbprint(crypto.SHA256)
	return signingKey{base64.RawURLEncoding.EncodeToString(print), key, cert, about.NotAfter}, err
}

// sign makes a JWT of the claims, signed with the newest key.
func sign(keys []signingKey, kind string, claims map[string]any) (string, error) {
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: keys[0].key, KeyID: keys[0].id}},
		(&jose.SignerOptions{}).WithType(jose.ContentType(kind)))
	if err != nil {
		return "", err
	}
	return jwt.Signed(signer).Claims(claims).Serialize()
}

func (i *identity) jwks(w http.ResponseWriter, r *http.Request) {
	keys, err := i.signingKeys(r.Context())
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	list := make([]map[string]any, len(keys))
	for n, k := range keys {
		print := sha256.Sum256(k.cert)
		list[n] = map[string]any{
			"kid": k.id, "kty": "RSA", "use": "sig", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(k.key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.key.E)).Bytes()),
			"x5t#S256": base64.RawURLEncoding.EncodeToString(print[:]), "x5c": []string{base64.StdEncoding.EncodeToString(k.cert)},
			"exp": k.expires.UTC().Format(time.RFC3339),
		}
	}
	blocksdk.Answer(w, http.StatusOK, map[string]any{"keys": list})
}

func (i *identity) discovery(w http.ResponseWriter, _ *http.Request) {
	blocksdk.Answer(w, http.StatusOK, map[string]any{
		"issuer":                                           i.issuer,
		"authorization_endpoint":                           i.issuer + "/authorize",
		"token_endpoint":                                   i.issuer + "/oauth/token",
		"userinfo_endpoint":                                i.issuer + "/oidc/userinfo",
		"end_session_endpoint":                             i.issuer + "/oidc/logout",
		"backchannel_logout_supported":                     true,
		"backchannel_logout_session_supported":             true,
		"prompt_values_supported":                          []string{"none", "login", "consent"},
		"jwks_uri":                                         i.issuer + "/.well-known/jwks.json",
		"registration_endpoint":                            i.issuer + "/client-mgmt/oidc-client",
		"scopes_supported":                                 []string{"openid", "profile", scopeSign, scopeRegisters},
		"response_types_supported":                         []string{"code"},
		"response_modes_supported":                         []string{"query"},
		"grant_types_supported":                            []string{"authorization_code"},
		"subject_types_supported":                          []string{"pairwise"},
		"acr_values_supported":                             append([]string{i.provider.acr()}, levels...),
		"id_token_signing_alg_values_supported":            []string{"RS256"},
		"userinfo_signing_alg_values_supported":            []string{"RS256"},
		"userinfo_encryption_alg_values_supported":         []string{"RSA-OAEP-256", "ECDH-ES+A256KW"},
		"userinfo_encryption_enc_values_supported":         []string{"A256GCM"},
		"token_endpoint_auth_methods_supported":            append([]string{"private_key_jwt"}, secretMethods...),
		"token_endpoint_auth_signing_alg_values_supported": algorithmNames(),
		"display_values_supported":                         []string{"page"},
		"claim_types_supported":                            []string{"normal"},
		"claims_supported":                                 append([]string{"sub"}, i.claims()...),
		"claims_locales_supported":                         []string{"mn", "en"},
		"ui_locales_supported":                             []string{"mn", "en"},
		"claims_parameter_supported":                       true,
		"code_challenge_methods_supported":                 []string{"S256"},
		"authorization_response_iss_parameter_supported":   true,
	})
}

var assertionAlgorithms = []jose.SignatureAlgorithm{jose.RS256, jose.PS256, jose.ES256}

func algorithmNames() []string {
	var out []string
	for _, a := range assertionAlgorithms {
		out = append(out, string(a))
	}
	return out
}

const assertionType = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"

func refuse(w http.ResponseWriter, code, why string) {
	w.Header().Set("Pragma", "no-cache")
	blocksdk.Answer(w, http.StatusBadRequest, map[string]string{"error": code, "error_description": why})
}

// token exchanges an authorization code. The client proves itself with a JWT
// that it signed, or with its secret if it was registered with one.
func (i *identity) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		refuse(w, "invalid_payload", "the body has to be a form")
		return
	}
	f := r.PostForm
	given := f.Get("client_secret")
	if id, password, ok := r.BasicAuth(); ok {
		// Both are form-encoded inside (RFC 6749, 2.3.1).
		id, errID := url.QueryUnescape(id)
		password, errPassword := url.QueryUnescape(password)
		if errID != nil || errPassword != nil || given != "" || f.Get("client_id") != "" && f.Get("client_id") != id {
			refuseClient(w)
			return
		}
		f.Set("client_id", id)
		given = password
	}
	switch {
	case len(f) == 0:
		refuse(w, "invalid_payload", "the body has to be a form")
		return
	case f.Get("grant_type") != "authorization_code":
		refuse(w, "invalid_input", "grant_type has to be authorization_code")
		return
	case f.Get("client_id") == "" || f.Get("code") == "":
		refuse(w, "invalid_input", "client_id and code are needed")
		return
	case f.Get("redirect_uri") == "":
		refuse(w, "invalid_redirect_uri", "redirect_uri is needed, the same as at /authorize")
		return
	case given == "" && f.Get("client_assertion_type") != assertionType:
		refuse(w, "invalid_assertion_type", "client_assertion_type has to be "+assertionType)
		return
	}
	c, err := i.clientByID(r.Context(), f.Get("client_id"))
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	if given != "" {
		if c == nil || c.secret == nil || subtle.ConstantTimeCompare(hashed(given), c.secret) != 1 {
			refuseClient(w)
			return
		}
	} else if c == nil || c.secret != nil || !i.asserted(c, f.Get("client_assertion")) {
		refuse(w, "invalid_assertion", "client_assertion has to be a JWT signed with the client's key, for this address and for at most ten minutes")
		return
	}

	// Before the transaction, which would wait for a second connection with them.
	keys, err := i.signingKeys(r.Context())
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	code := hashed(f.Get("code"))
	var g struct {
		id, person, redirect, nonce, challenge, acr string
		scopes, amr                                 []string
		session                                     *string
		at                                          time.Time
	}
	var answer map[string]any
	err = pgx.BeginFunc(r.Context(), i.DB(), func(tx pgx.Tx) error {
		var used bool
		err := tx.QueryRow(r.Context(), `SELECT id::text, person_id::text, redirect_uri, nonce, code_challenge, scopes, authenticated_at, acr, amr, session_id::text, used_at IS NOT NULL
			FROM grants WHERE code_hash = $1 AND client_id = $2 AND expires_at > now()
			AND EXISTS (SELECT FROM people WHERE id = person_id AND disabled_at IS NULL) FOR UPDATE`, code, c.id).
			Scan(&g.id, &g.person, &g.redirect, &g.nonce, &g.challenge, &g.scopes, &g.at, &g.acr, &g.amr, &g.session, &used)
		if err != nil {
			return err
		}
		if used {
			// Somebody has the code twice. Whose token it is is not known, so it ends.
			_, err := tx.Exec(r.Context(), `DELETE FROM grants WHERE id = $1`, g.id)
			return err
		}
		if f.Get("redirect_uri") != g.redirect {
			return mistake("invalid_redirect_uri")
		}
		// A verifier for a code that was asked for without a challenge: the code is
		// not from the sign-in that the client began (RFC 9700, 2.1.1).
		if verifier := f.Get("code_verifier"); g.challenge != "" || verifier != "" {
			sum := sha256.Sum256([]byte(verifier))
			if subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(g.challenge)) != 1 {
				return mistake("invalid_transaction")
			}
		}
		now := time.Now()
		sub := i.subject(g.person, c.owner, c.party)
		access, err := sign(keys, "at+jwt", map[string]any{"iss": i.issuer, "sub": sub, "aud": i.issuer + "/oidc/userinfo", "client_id": c.id,
			"iat": now.Unix(), "exp": now.Add(tokenLife).Unix(), "jti": secret(), "scope": strings.Join(g.scopes, " ")})
		if err != nil {
			return err
		}
		half := sha256.Sum256([]byte(access))
		claims := map[string]any{"iss": i.issuer, "sub": sub, "aud": c.id, "iat": now.Unix(), "exp": now.Add(tokenLife).Unix(),
			"auth_time": g.at.Unix(), "acr": cmp.Or(g.acr, i.provider.acr()), "at_hash": base64.RawURLEncoding.EncodeToString(half[:16])}
		if g.nonce != "" {
			claims["nonce"] = g.nonce
		}
		if len(g.amr) > 0 {
			claims["amr"] = g.amr
		}
		if g.session != nil {
			claims["sid"] = i.sid(*g.session, c.id)
		}
		id, err := sign(keys, "JWT", claims)
		if err != nil {
			return err
		}
		answer = map[string]any{"id_token": id, "access_token": access, "token_type": "Bearer", "expires_in": int(tokenLife / time.Second)}
		_, err = tx.Exec(r.Context(), `UPDATE grants SET used_at = now(), token_hash = $2, expires_at = $3 WHERE id = $1`, g.id, hashed(access), now.Add(tokenLife))
		return err
	})
	var m mistake
	switch {
	case errors.As(err, &m) && m == "invalid_redirect_uri":
		refuse(w, string(m), "redirect_uri is not the one given to /authorize")
	case errors.As(err, &m), errors.Is(err, pgx.ErrNoRows), err == nil && answer == nil:
		refuse(w, "invalid_transaction", "no such code for this client, or it was used or has run out")
	case err != nil:
		blocksdk.Broken(w, r, err)
	default:
		w.Header().Set("Pragma", "no-cache")
		blocksdk.Answer(w, http.StatusOK, answer)
	}
}

// refuseClient is for one that did not prove itself with its secret.
func refuseClient(w http.ResponseWriter) {
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("WWW-Authenticate", `Basic realm="token"`)
	blocksdk.Answer(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client", "error_description": "no such client, or not its secret"})
}

// asserted reports whether the client signed the JWT, for this block and now.
func (i *identity) asserted(c *client, raw string) bool {
	token, err := jwt.ParseSigned(raw, assertionAlgorithms)
	if err != nil {
		return false
	}
	var claims jwt.Claims
	if err := token.Claims(c.key.Key, &claims); err != nil || claims.Expiry == nil || claims.IssuedAt == nil {
		return false
	}
	if time.Until(claims.Expiry.Time()) > 10*time.Minute+jwt.DefaultLeeway {
		return false
	}
	return claims.Validate(jwt.Expected{Issuer: c.id, Subject: c.id, AnyAudience: jwt.Audience{i.issuer, i.issuer + "/oauth/token"}}) == nil
}

// userinfo gives what the person agreed to, signed by the block and encrypted
// for the client: what the way here sees is unreadable. A client without a key
// gets it as plain JSON.
func (i *identity) userinfo(w http.ResponseWriter, r *http.Request) {
	scheme, access, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	var id, person string
	var code, sealed []byte
	err := pgx.ErrNoRows
	if strings.EqualFold(scheme, "bearer") {
		err = i.DB().QueryRow(r.Context(), `SELECT g.client_id, g.person_id::text, g.code_hash, g.attributes FROM grants g JOIN people p ON p.id = g.person_id
			WHERE g.token_hash = $1 AND g.expires_at > now() AND p.disabled_at IS NULL`, hashed(access)).Scan(&id, &person, &code, &sealed)
	}
	var c *client
	if err == nil {
		c, err = i.clientByID(r.Context(), id)
	}
	if errors.Is(err, pgx.ErrNoRows) || err == nil && c == nil {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token", error_description="the access token is not known, or has run out"`)
		blocksdk.Answer(w, http.StatusUnauthorized, map[string]string{"error": "invalid_token"})
		return
	}
	var token string
	if err == nil {
		var attributes map[string]string
		if err = i.openJSON(sealed, "grant:"+hex.EncodeToString(code), &attributes); err == nil {
			if c.secret != nil {
				plain := map[string]string{"sub": i.subject(person, c.owner, c.party)}
				maps.Copy(plain, attributes)
				w.Header().Set("Cache-Control", "no-store")
				blocksdk.Answer(w, http.StatusOK, plain)
				return
			}
			token, err = i.nested(r.Context(), c, person, attributes)
		}
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/jwt; charset=utf-8")
	_, _ = bytes.NewBufferString(token).WriteTo(w)
}

// introspect tells another of the platform's blocks whose access token it was
// given (RFC 7662). It says the person's own number only when they agreed to the
// scope that is for that, and the person's history says who learned it.
func (i *identity) introspect(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	if err := r.ParseForm(); err != nil || r.PostForm.Get("token") == "" {
		refuse(w, "invalid_request", "the body has to be a form with a token")
		return
	}
	var client, person, owner, party string
	var scopes []string
	var expires time.Time
	var sealed []byte
	err := i.DB().QueryRow(r.Context(), `SELECT g.client_id, g.person_id::text, g.scopes, g.expires_at, p.national_sealed, k.owner_id::text, k.relying_party
		FROM grants g JOIN people p ON p.id = g.person_id JOIN clients k ON k.id = g.client_id
		WHERE g.token_hash = $1 AND g.expires_at > now() AND p.disabled_at IS NULL AND k.active`, hashed(r.PostForm.Get("token"))).
		Scan(&client, &person, &scopes, &expires, &sealed, &owner, &party)
	if errors.Is(err, pgx.ErrNoRows) {
		blocksdk.Answer(w, http.StatusOK, map[string]any{"active": false})
		return
	}
	answer := map[string]any{"active": true, "client_id": client, "sub": i.subject(person, owner, party), "scope": strings.Join(scopes, " "),
		"exp": expires.Unix(), "iss": i.issuer, "token_type": "Bearer"}
	if err == nil && (slices.Contains(scopes, scopeSign) || slices.Contains(scopes, scopeRegisters)) {
		var national []byte
		if national, err = i.Open(sealed, "person:"+person); err == nil {
			answer["individual_id"] = string(national)
			err = pgx.BeginFunc(r.Context(), i.DB(), func(tx pgx.Tx) error {
				return i.note(r.Context(), tx, person, c.Actor(), "number.given", map[string]any{"client": client})
			})
		}
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusOK, answer)
}

func (i *identity) nested(ctx context.Context, c *client, person string, attributes map[string]string) (string, error) {
	claims := map[string]any{"iss": i.issuer, "aud": c.id, "sub": i.subject(person, c.owner, c.party), "iat": time.Now().Unix()}
	for name, value := range attributes {
		claims[name] = value
	}
	keys, err := i.signingKeys(ctx)
	if err != nil {
		return "", err
	}
	signed, err := sign(keys, "JWT", claims)
	if err != nil {
		return "", err
	}
	algorithm := jose.RSA_OAEP_256
	if _, isRSA := c.key.Key.(*rsa.PublicKey); !isRSA {
		algorithm = jose.ECDH_ES_A256KW
	}
	e, err := jose.NewEncrypter(jose.A256GCM, jose.Recipient{Algorithm: algorithm, Key: c.key.Key, KeyID: c.key.KeyID}, (&jose.EncrypterOptions{}).WithContentType("JWT"))
	if err != nil {
		return "", err
	}
	object, err := e.Encrypt([]byte(signed))
	if err != nil {
		return "", err
	}
	return object.CompactSerialize()
}
