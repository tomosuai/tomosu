// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package prorules receives Pro rules from Tomosu cloud and keeps them so
// that nobody can read them, the customer included.
//
// What reaches the engine is an envelope:
//
//   - a readable manifest: version, dates, how many rules, and for each rule
//     only what the console may show (id, name, category, what it protects
//     against), never how it detects;
//   - the rules themselves, encrypted with a random data key (AES-256-GCM,
//     the manifest as additional data);
//   - the data key, wrapped to this install's own X25519 public key
//     (ephemeral X25519, HKDF-SHA256, AES-256-GCM), so the envelope opens
//     on this install only;
//   - an ed25519 signature over all of it, checked before anything is opened.
//
// The envelope is kept on disk as it arrived (ciphertext); the rules are
// opened in memory only, and a per-account watermark inside the encrypted
// content makes a leaked envelope traceable. An envelope past its expiry no
// longer opens, so Pro stops (and the community rules carry on) if updates
// stop. The "signed-v1" format carries the rules signed but readable; it is
// accepted only when the engine is told to (development and testing with the
// owner's own account), never by default.
package prorules

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Formats.
const (
	FormatEncrypted = "encrypted-v1"
	FormatReadable  = "signed-v1"
)

const hkdfInfo = "pro-rules envelope v1"

// RuleInfo is what may be shown about a Pro rule: never its detection logic.
type RuleInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Category string `json:"category,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Risk     string `json:"risk,omitempty"`
	Prevents string `json:"prevents,omitempty"`
}

// Manifest is the readable part of an envelope.
type Manifest struct {
	Version   string    `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Checks    int       `json:"checks"`
	// Account is the cloud's opaque id for the account it was made for.
	Account string `json:"account,omitempty"`
	// InstallKey is the install public key (base64) the data key is wrapped
	// to; empty for the readable format.
	InstallKey string     `json:"install_key,omitempty"`
	Rules      []RuleInfo `json:"rules"`
}

// WrappedKey is the data key, wrapped to an install's public key.
type WrappedKey struct {
	Ephemeral  string `json:"ephemeral"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

// Envelope is what the cloud sends and what is kept on disk.
type Envelope struct {
	Format     string            `json:"format"`
	Manifest   Manifest          `json:"manifest"`
	Nonce      string            `json:"nonce,omitempty"`
	Ciphertext string            `json:"ciphertext,omitempty"`
	Wrapped    *WrappedKey       `json:"wrapped_key,omitempty"`
	Bundle     string            `json:"bundle,omitempty"` // readable format only
	Signature  *bundle.Signature `json:"signature,omitempty"`
}

// signed is everything the signature covers.
func (e *Envelope) signed() ([]byte, error) {
	cp := *e
	cp.Signature = nil
	return json.Marshal(cp)
}

// content is what the encrypted part holds: the Pro rules either as a built
// bundle ("bundle") or, as Tomosu cloud sends them, as the rule YAML files
// themselves ("files": name -> contents), which the engine loads in memory.
type content struct {
	Watermark string            `json:"watermark"`
	Bundle    json.RawMessage   `json:"bundle,omitempty"`
	Files     map[string]string `json:"files,omitempty"`
}

// PromptPrefix marks the Pro prompts in the files of an envelope: "prompts/<name>.txt" (validate, draft, draftbatch,
// review). They are opened with the rules, in memory only, and given to the model calls; never written or shown.
const PromptPrefix = "prompts/"

const maxPromptBytes = 64 << 10

// splitPrompts takes the Pro prompts out of the files; what remains are the rule files. A prompt that is too large or
// not text is refused like any damaged content.
func splitPrompts(files map[string]string) (rules map[string]string, prompts map[string]string, err error) {
	rules = make(map[string]string, len(files))
	for name, body := range files {
		if !strings.HasPrefix(name, PromptPrefix) {
			rules[name] = body
			continue
		}
		n := strings.TrimPrefix(name, PromptPrefix)
		if !strings.HasSuffix(n, ".txt") || strings.Contains(n, "/") || len(body) > maxPromptBytes || !utf8.ValidString(body) {
			return nil, nil, ErrTampered
		}
		if prompts == nil {
			prompts = map[string]string{}
		}
		prompts[strings.TrimSuffix(n, ".txt")] = body
	}
	return rules, prompts, nil
}

// Limits on the YAML files in an envelope, so a damaged or hostile one cannot exhaust memory.
const (
	maxFiles     = 2000
	maxFileBytes = 1 << 20
	maxTotal     = 16 << 20
)

// bundleFromFiles loads the rule YAML in memory and presents it as a Pro bundle.
func bundleFromFiles(files map[string]string, version string, created time.Time) (*bundle.Bundle, error) {
	if len(files) == 0 || len(files) > maxFiles {
		return nil, ErrTampered
	}
	src := make(map[string][]byte, len(files))
	total := 0
	for name, body := range files {
		total += len(body)
		if len(body) > maxFileBytes || total > maxTotal {
			return nil, ErrTampered
		}
		src[name] = []byte(body)
	}
	set, err := rules.LoadSources(src)
	if err != nil {
		return nil, ErrTampered
	}
	b := &bundle.Bundle{Manifest: bundle.Manifest{SchemaVersion: bundle.SchemaVersion, Channel: bundle.ChannelPro, Version: version, CreatedAt: created}}
	for _, c := range set.Sorted() {
		b.Checks = append(b.Checks, *c)
	}
	b.Manifest.Checks = len(b.Checks)
	return b, nil
}

// Errors.
var (
	ErrExpired    = errors.New("the Pro rules have expired; they are renewed while you are signed in to Tomosu cloud")
	ErrOtherKey   = errors.New("the Pro rules were made for another install")
	ErrReadable   = errors.New("readable Pro rules are refused (allowed only for development)")
	ErrNotPro     = errors.New("the envelope does not hold a Pro bundle")
	ErrBadFormat  = errors.New("the Pro rules are in a format this engine does not know")
	ErrTampered   = errors.New("the Pro rules could not be opened: they were changed or damaged")
	errNoKeyFile  = errors.New("no install key")
	base64Encoder = base64.StdEncoding
)

// InstallKey is this install's X25519 key pair.
type InstallKey struct {
	priv *ecdh.PrivateKey
}

type keyFile struct {
	Private string `json:"private_key"`
	Public  string `json:"public_key"`
}

// LoadOrCreateKey reads the install key from dir, making it (readable by the
// owner only) the first time.
func LoadOrCreateKey(dir string) (*InstallKey, error) {
	p := filepath.Join(dir, "install-key.json")
	if b, err := os.ReadFile(p); err == nil {
		var kf keyFile
		if err := json.Unmarshal(b, &kf); err != nil {
			return nil, fmt.Errorf("install key: %w", err)
		}
		raw, err := base64Encoder.DecodeString(kf.Private)
		if err != nil {
			return nil, fmt.Errorf("install key: %w", err)
		}
		k, err := ecdh.X25519().NewPrivateKey(raw)
		if err != nil {
			return nil, fmt.Errorf("install key: %w", err)
		}
		return &InstallKey{priv: k}, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	k, err := NewKey()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	b, _ := json.Marshal(keyFile{Private: base64Encoder.EncodeToString(k.priv.Bytes()), Public: k.Public()})
	if err := writeAtomic(p, b, 0o600); err != nil {
		return nil, err
	}
	return k, nil
}

// NewKey makes a key pair in memory.
func NewKey() (*InstallKey, error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &InstallKey{priv: k}, nil
}

// Public is the public key, base64, as sent to the cloud.
func (k *InstallKey) Public() string { return base64Encoder.EncodeToString(k.priv.PublicKey().Bytes()) }

func kek(shared, eph, install []byte) ([]byte, error) {
	salt := append(append([]byte{}, eph...), install...)
	return hkdf.Key(sha256.New, shared, salt, hkdfInfo, 32)
}

func gcm(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func manifestFor(b *bundle.Bundle, version, account string, created, expires time.Time) Manifest {
	m := Manifest{Version: version, CreatedAt: created.UTC(), ExpiresAt: expires.UTC(), Checks: len(b.Checks), Account: account}
	for _, c := range b.Checks {
		m.Rules = append(m.Rules, RuleInfo{ID: c.ID, Name: c.Name, Category: c.Category, Kind: string(c.Kind), Risk: c.Risk, Prevents: c.Prevents})
	}
	return m
}

// Seal makes an encrypted envelope for one install. It is what Tomosu cloud
// does; it lives here as the reference and for tests.
func Seal(s bundle.Signer, b *bundle.Bundle, installPub, version, account, watermark string, created, expires time.Time) (*Envelope, error) {
	if b.Manifest.Channel != bundle.ChannelPro {
		return nil, ErrNotPro
	}
	pubRaw, err := base64Encoder.DecodeString(installPub)
	if err != nil {
		return nil, err
	}
	pub, err := ecdh.X25519().NewPublicKey(pubRaw)
	if err != nil {
		return nil, err
	}
	raw, err := b.Encode()
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(content{Watermark: watermark, Bundle: raw})
	return sealBody(s, manifestFor(b, version, account, created, expires), installPub, pub, pubRaw, body)
}

// SealFiles makes an encrypted envelope whose content is the rule YAML files themselves, plus any Pro prompts as
// "prompts/<name>.txt": what Tomosu cloud sends. The manifest lists rules (never their logic).
func SealFiles(s bundle.Signer, files map[string]string, ruleInfo []RuleInfo, installPub, version, account, watermark string, created, expires time.Time) (*Envelope, error) {
	pubRaw, err := base64Encoder.DecodeString(installPub)
	if err != nil {
		return nil, err
	}
	pub, err := ecdh.X25519().NewPublicKey(pubRaw)
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(content{Watermark: watermark, Files: files})
	m := Manifest{Version: version, CreatedAt: created.UTC(), ExpiresAt: expires.UTC(), Checks: len(ruleInfo), Account: account, Rules: ruleInfo}
	return sealBody(s, m, installPub, pub, pubRaw, body)
}

func sealBody(s bundle.Signer, m Manifest, installPub string, pub *ecdh.PublicKey, pubRaw, body []byte) (*Envelope, error) {
	e := &Envelope{Format: FormatEncrypted, Manifest: m}
	e.Manifest.InstallKey = installPub
	aad, _ := json.Marshal(e.Manifest)

	dk := make([]byte, 32)
	if _, err := rand.Read(dk); err != nil {
		return nil, err
	}
	a, _ := gcm(dk)
	nonce := make([]byte, a.NonceSize())
	_, _ = rand.Read(nonce)
	e.Nonce = base64Encoder.EncodeToString(nonce)
	e.Ciphertext = base64Encoder.EncodeToString(a.Seal(nil, nonce, body, aad))

	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	shared, err := eph.ECDH(pub)
	if err != nil {
		return nil, err
	}
	k, err := kek(shared, eph.PublicKey().Bytes(), pubRaw)
	if err != nil {
		return nil, err
	}
	wa, _ := gcm(k)
	wn := make([]byte, wa.NonceSize())
	_, _ = rand.Read(wn)
	e.Wrapped = &WrappedKey{Ephemeral: base64Encoder.EncodeToString(eph.PublicKey().Bytes()), Nonce: base64Encoder.EncodeToString(wn),
		Ciphertext: base64Encoder.EncodeToString(wa.Seal(nil, wn, dk, aad))}
	return e, sign(s, e)
}

// SealReadable makes a signed but readable envelope (development only).
func SealReadable(s bundle.Signer, b *bundle.Bundle, version, account string, created, expires time.Time) (*Envelope, error) {
	if b.Manifest.Channel != bundle.ChannelPro {
		return nil, ErrNotPro
	}
	raw, err := b.Encode()
	if err != nil {
		return nil, err
	}
	e := &Envelope{Format: FormatReadable, Manifest: manifestFor(b, version, account, created, expires), Bundle: base64Encoder.EncodeToString(raw)}
	return e, sign(s, e)
}

func sign(s bundle.Signer, e *Envelope) error {
	data, err := e.signed()
	if err != nil {
		return err
	}
	sig, err := bundle.Sign(s, data)
	if err != nil {
		return err
	}
	e.Signature = sig
	return nil
}

// Open checks an envelope and returns its rules, in memory. The signature
// is checked first, then the expiry, then that it is meant for this install;
// only then is anything decrypted.
func Open(kr bundle.Keyring, e *Envelope, key *InstallKey, now time.Time, allowReadable bool) (*bundle.Bundle, error) {
	b, _, err := OpenWithPrompts(kr, e, key, now, allowReadable)
	return b, err
}

// OpenWithPrompts is Open that also returns the Pro prompts the envelope carries (by name; nil when there are none).
// Like the rules, they exist only in memory.
func OpenWithPrompts(kr bundle.Keyring, e *Envelope, key *InstallKey, now time.Time, allowReadable bool) (*bundle.Bundle, map[string]string, error) {
	if e == nil {
		return nil, nil, ErrBadFormat
	}
	data, err := e.signed()
	if err != nil {
		return nil, nil, err
	}
	if err := bundle.Verify(kr, data, e.Signature); err != nil {
		return nil, nil, err
	}
	if !now.Before(e.Manifest.ExpiresAt) {
		return nil, nil, ErrExpired
	}
	var raw []byte
	switch e.Format {
	case FormatEncrypted:
		if key == nil {
			return nil, nil, errNoKeyFile
		}
		if e.Manifest.InstallKey != key.Public() || e.Wrapped == nil {
			return nil, nil, ErrOtherKey
		}
		aad, _ := json.Marshal(e.Manifest)
		ephRaw, err1 := base64Encoder.DecodeString(e.Wrapped.Ephemeral)
		wn, err2 := base64Encoder.DecodeString(e.Wrapped.Nonce)
		wct, err3 := base64Encoder.DecodeString(e.Wrapped.Ciphertext)
		nonce, err4 := base64Encoder.DecodeString(e.Nonce)
		ct, err5 := base64Encoder.DecodeString(e.Ciphertext)
		if err := errors.Join(err1, err2, err3, err4, err5); err != nil {
			return nil, nil, ErrTampered
		}
		eph, err := ecdh.X25519().NewPublicKey(ephRaw)
		if err != nil {
			return nil, nil, ErrTampered
		}
		shared, err := key.priv.ECDH(eph)
		if err != nil {
			return nil, nil, ErrTampered
		}
		k, err := kek(shared, ephRaw, key.priv.PublicKey().Bytes())
		if err != nil {
			return nil, nil, ErrTampered
		}
		wa, _ := gcm(k)
		dk, err := wa.Open(nil, wn, wct, aad)
		if err != nil {
			return nil, nil, ErrTampered
		}
		a, _ := gcm(dk)
		body, err := a.Open(nil, nonce, ct, aad)
		if err != nil {
			return nil, nil, ErrTampered
		}
		var c content
		if err := json.Unmarshal(body, &c); err != nil {
			return nil, nil, ErrTampered
		}
		if len(c.Files) > 0 {
			files, prompts, err := splitPrompts(c.Files)
			if err != nil {
				return nil, nil, err
			}
			b, err := bundleFromFiles(files, e.Manifest.Version, e.Manifest.CreatedAt)
			if err != nil {
				return nil, nil, err
			}
			return b, prompts, nil
		}
		raw = c.Bundle
	case FormatReadable:
		if !allowReadable {
			return nil, nil, ErrReadable
		}
		if raw, err = base64Encoder.DecodeString(e.Bundle); err != nil {
			return nil, nil, ErrTampered
		}
	default:
		return nil, nil, ErrBadFormat
	}
	b, err := bundle.Decode(raw)
	if err != nil {
		return nil, nil, ErrTampered
	}
	if b.Manifest.Channel != bundle.ChannelPro {
		return nil, nil, ErrNotPro
	}
	return b, nil, nil
}

// ProChecks are the rules a Pro bundle adds: its Pro tier checks, each
// marked Pro so no surface ever shows how it detects.
func ProChecks(b *bundle.Bundle) []*rules.Check {
	disabled := map[string]bool{}
	for _, id := range b.Manifest.Disabled {
		disabled[id] = true
	}
	var out []*rules.Check
	for i := range b.Checks {
		c := &b.Checks[i]
		if disabled[c.ID] || c.Tier != rules.TierPro {
			continue
		}
		out = append(out, c)
	}
	return out
}

func writeAtomic(p string, b []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(p), ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Chmod(name, mode); err != nil {
		os.Remove(name)
		return err
	}
	return os.Rename(name, p)
}
