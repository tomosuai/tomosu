// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// clockSkew is how far exp, nbf and iat may be off.
	clockSkew = 60 * time.Second
	// maxTokenLifetime is the longest exp-iat accepted. GitHub's Actions
	// tokens live minutes; an hour leaves room for other issuers (GHES)
	// while refusing long-lived tokens.
	maxTokenLifetime = time.Hour
	// maxJWT bounds what is decoded at all.
	maxJWT = 16 << 10
	// keyRefetchEvery limits refetching the keys on an unknown key id, so
	// tokens with made-up key ids cannot make the service hammer the issuer.
	keyRefetchEvery = time.Minute
	// keyMaxAge refreshes the keys even when none is unknown, so a key the
	// issuer withdrew stops being trusted.
	keyMaxAge = time.Hour
)

// AuthError is a token that was refused (401). The message is safe to show.
type AuthError struct{ msg string }

func (e *AuthError) Error() string { return e.msg }

func authErr(format string, a ...any) error { return &AuthError{fmt.Sprintf(format, a...)} }

// ErrKeysUnavailable means the issuer's signing keys could not be fetched
// (503: try again, not a bad token).
var ErrKeysUnavailable = errors.New("the OIDC issuer's signing keys could not be fetched")

// Claims are the parts of a GitHub Actions OIDC token the service uses.
type Claims struct {
	Issuer            string
	RepositoryID      int64
	Repository        string
	RepositoryOwnerID int64
	EventName         string
	Ref               string
	Expires           time.Time
}

// Verifier checks OIDC tokens (JWTs signed with RS256) from one issuer for
// one audience, with the issuer's keys from its discovery document.
type Verifier struct {
	Issuer   string
	Audience string
	HTTP     *http.Client
	Now      func() time.Time

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time // last attempt, successful or not
	loadedAt  time.Time // last success
}

func (v *Verifier) now() time.Time {
	if v.Now != nil {
		return v.Now()
	}
	return time.Now()
}

// Verify checks token and returns its claims. A refused token is an
// *AuthError; ErrKeysUnavailable means the keys could not be fetched.
func (v *Verifier) Verify(ctx context.Context, token string) (*Claims, error) {
	if len(token) > maxJWT {
		return nil, authErr("token too large")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, authErr("not a JWT")
	}
	enc := base64.RawURLEncoding
	hb, err := enc.DecodeString(parts[0])
	if err != nil {
		return nil, authErr("unreadable token header")
	}
	var head struct {
		Alg  string   `json:"alg"`
		Kid  string   `json:"kid"`
		Crit []string `json:"crit"`
	}
	if err := json.Unmarshal(hb, &head); err != nil {
		return nil, authErr("unreadable token header")
	}
	// Only RS256: "none" and the HMAC algorithms (which would turn a public
	// key into a shared secret) are refused by name.
	if head.Alg != "RS256" {
		return nil, authErr("token algorithm %q is not accepted (RS256 only)", head.Alg)
	}
	if len(head.Crit) > 0 {
		return nil, authErr("token has critical header extensions")
	}
	if head.Kid == "" {
		return nil, authErr("token has no key id")
	}
	sig, err := enc.DecodeString(parts[2])
	if err != nil {
		return nil, authErr("unreadable token signature")
	}
	key, err := v.key(ctx, head.Kid)
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, h[:], sig); err != nil {
		return nil, authErr("token signature is invalid")
	}
	pb, err := enc.DecodeString(parts[1])
	if err != nil {
		return nil, authErr("unreadable token claims")
	}
	return v.claims(pb)
}

func (v *Verifier) claims(b []byte) (*Claims, error) {
	var raw map[string]json.RawMessage
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&raw); err != nil {
		return nil, authErr("unreadable token claims")
	}
	str := func(k string) string {
		var s string
		if m, ok := raw[k]; ok {
			_ = json.Unmarshal(m, &s)
		}
		return s
	}
	iss := str("iss")
	if iss != v.Issuer {
		return nil, authErr("token issuer %q is not the configured issuer", iss)
	}
	if !audienceHas(raw["aud"], v.Audience) {
		return nil, authErr("token audience does not include the configured audience")
	}
	now := v.now()
	exp, okExp := numericTime(raw["exp"])
	iat, okIat := numericTime(raw["iat"])
	if !okExp || !okIat {
		return nil, authErr("token lacks exp or iat")
	}
	if now.After(exp.Add(clockSkew)) {
		return nil, authErr("token expired")
	}
	if iat.After(now.Add(clockSkew)) {
		return nil, authErr("token issued in the future")
	}
	if nbf, ok := numericTime(raw["nbf"]); ok && nbf.After(now.Add(clockSkew)) {
		return nil, authErr("token not valid yet")
	} else if !ok && raw["nbf"] != nil {
		return nil, authErr("unreadable nbf")
	}
	if !exp.After(iat) || exp.Sub(iat) > maxTokenLifetime {
		return nil, authErr("token lifetime is not acceptable")
	}
	c := &Claims{Issuer: iss, Repository: str("repository"), EventName: str("event_name"), Ref: str("ref"), Expires: exp}
	c.RepositoryID, _ = idClaim(raw["repository_id"])
	c.RepositoryOwnerID, _ = idClaim(raw["repository_owner_id"])
	return c, nil
}

// audienceHas reports whether aud (a string or an array of strings)
// contains want.
func audienceHas(aud json.RawMessage, want string) bool {
	if len(aud) == 0 || want == "" {
		return false
	}
	var one string
	if json.Unmarshal(aud, &one) == nil {
		return one == want
	}
	var many []string
	if json.Unmarshal(aud, &many) == nil {
		for _, a := range many {
			if a == want {
				return true
			}
		}
	}
	return false
}

// numericTime reads a JWT NumericDate (seconds since the epoch).
func numericTime(m json.RawMessage) (time.Time, bool) {
	if len(m) == 0 {
		return time.Time{}, false
	}
	var n json.Number
	if json.Unmarshal(m, &n) != nil {
		return time.Time{}, false
	}
	f, err := n.Float64()
	if err != nil || f <= 0 {
		return time.Time{}, false
	}
	return time.Unix(int64(f), 0), true
}

// idClaim reads an id that GitHub sends as a string ("42"), or as a number.
func idClaim(m json.RawMessage) (int64, bool) {
	if len(m) == 0 {
		return 0, false
	}
	var s string
	if json.Unmarshal(m, &s) != nil {
		var n json.Number
		if json.Unmarshal(m, &n) != nil {
			return 0, false
		}
		s = n.String()
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// key returns the signing key with this id, fetching the issuer's keys
// when none are loaded, when they are old, or (at most once a minute) when
// the id is unknown.
func (v *Verifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	k, known := v.keys[kid]
	stale := v.loadedAt.IsZero() || now.Sub(v.loadedAt) > keyMaxAge
	if known && !stale {
		return k, nil
	}
	if now.Sub(v.fetchedAt) >= keyRefetchEvery || v.fetchedAt.IsZero() {
		v.fetchedAt = now
		keys, err := v.fetch(ctx)
		if err == nil {
			v.keys, v.loadedAt = keys, now
		} else if v.keys == nil {
			return nil, fmt.Errorf("%w: %v", ErrKeysUnavailable, err)
		}
		// On a failed refresh the keys already loaded stay in use.
	}
	if k, ok := v.keys[kid]; ok {
		return k, nil
	}
	if v.keys == nil {
		return nil, ErrKeysUnavailable
	}
	return nil, authErr("token signed with an unknown key")
}

func (v *Verifier) get(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	res, err := v.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", u, res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out)
}

// fetch reads the issuer's discovery document and then its key set.
func (v *Verifier) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var disc struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	if err := v.get(ctx, strings.TrimRight(v.Issuer, "/")+"/.well-known/openid-configuration", &disc); err != nil {
		return nil, err
	}
	if disc.Issuer != v.Issuer {
		return nil, fmt.Errorf("the discovery document names issuer %q", disc.Issuer)
	}
	ju, err := url.Parse(disc.JWKSURI)
	if err != nil || ju.Host == "" {
		return nil, errors.New("the discovery document has no usable jwks_uri")
	}
	// https always, except for an issuer that is itself plain http (a
	// stand-in issuer in tests).
	if ju.Scheme != "https" && !(ju.Scheme == "http" && strings.HasPrefix(v.Issuer, "http://")) {
		return nil, errors.New("jwks_uri is not https")
	}
	var set struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			Use string `json:"use"`
			Alg string `json:"alg"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := v.get(ctx, ju.String(), &set); err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" || k.Kid == "" || (k.Use != "" && k.Use != "sig") || (k.Alg != "" && k.Alg != "RS256") {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 || len(n) < 256 {
			continue // unreadable, or shorter than 2048 bits
		}
		eInt := 0
		for _, b := range e {
			eInt = eInt<<8 | int(b)
		}
		if eInt < 3 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: eInt}
	}
	if len(keys) == 0 {
		return nil, errors.New("the issuer published no usable RS256 keys")
	}
	return keys, nil
}
