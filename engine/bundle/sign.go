// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package bundle

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"
)

// Signature is the detached signature stored next to a bundle as <bundle>.sig.
type Signature struct {
	KeyID     string `json:"key_id"`
	Algorithm string `json:"algorithm"`
	Digest    string `json:"digest"`
	Signature string `json:"signature"`
}

// Signer signs bundle digests. The local ed25519 signer is for development;
// production uses an owner-held KMS key via Sigstore/cosign behind this same
// interface.
type Signer interface {
	KeyID() string
	Algorithm() string
	Sign(digest []byte) ([]byte, error)
}

// Keyring holds trusted public keys by key id. Several keys can be trusted at
// once so keys can be rotated without breaking installed engines.
type Keyring map[string]ed25519.PublicKey

// Sign produces a detached signature for encoded bundle bytes.
func Sign(s Signer, data []byte) (*Signature, error) {
	sum := sha256.Sum256(data)
	sig, err := s.Sign(sum[:])
	if err != nil {
		return nil, err
	}
	return &Signature{KeyID: s.KeyID(), Algorithm: s.Algorithm(), Digest: hex.EncodeToString(sum[:]),
		Signature: base64.StdEncoding.EncodeToString(sig)}, nil
}

// Errors a bundle check can return: no signature, a signature that does not
// verify, a signing key outside the keyring, content that differs from its
// signed digest, and a license that does not allow the bundle.
var (
	ErrUnsigned       = errors.New("bundle is not signed")
	ErrBadSignature   = errors.New("bundle signature is invalid")
	ErrUntrustedKey   = errors.New("bundle is signed by an untrusted key")
	ErrDigestMismatch = errors.New("bundle content does not match its signed digest")
	ErrLicense        = errors.New("bundle license check failed")
)

// Verify checks data against sig using the keyring.
func Verify(kr Keyring, data []byte, sig *Signature) error {
	if sig == nil {
		return ErrUnsigned
	}
	if sig.Algorithm != "ed25519" {
		return fmt.Errorf("%w: unsupported algorithm %q", ErrBadSignature, sig.Algorithm)
	}
	pub, ok := kr[sig.KeyID]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUntrustedKey, sig.KeyID)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != sig.Digest {
		return ErrDigestMismatch
	}
	raw, err := base64.StdEncoding.DecodeString(sig.Signature)
	if err != nil || !ed25519.Verify(pub, sum[:], raw) {
		return ErrBadSignature
	}
	return nil
}

// VerifyAndDecode verifies a bundle and checks its license binding.
// licenseID is the installation's license ("" for none).
func VerifyAndDecode(kr Keyring, data []byte, sig *Signature, licenseID string, now time.Time) (*Bundle, error) {
	if err := Verify(kr, data, sig); err != nil {
		return nil, err
	}
	b, err := Decode(data)
	if err != nil {
		return nil, err
	}
	if b.Manifest.Channel == ChannelPro {
		l := b.Manifest.License
		switch {
		case l == nil:
			return nil, fmt.Errorf("%w: pro bundle has no license binding", ErrLicense)
		case l.LicenseID != licenseID:
			return nil, fmt.Errorf("%w: bundle is bound to a different license", ErrLicense)
		case !now.Before(l.ExpiresAt):
			return nil, fmt.Errorf("%w: license expired %s", ErrLicense, l.ExpiresAt.Format(time.RFC3339))
		}
	}
	return b, nil
}

// --- local ed25519 keys (development) ---

// KeyFile is the on-disk form of a development key.
type KeyFile struct {
	KeyID      string `json:"key_id"`
	PublicKey  string `json:"public_key"`
	PrivateKey string `json:"private_key,omitempty"`
}

// Ed25519Signer signs with an in-memory ed25519 key.
type Ed25519Signer struct {
	id   string
	priv ed25519.PrivateKey
}

func (s *Ed25519Signer) KeyID() string     { return s.id }
func (s *Ed25519Signer) Algorithm() string { return "ed25519" }
func (s *Ed25519Signer) Sign(d []byte) ([]byte, error) {
	return ed25519.Sign(s.priv, d), nil
}

// KeyIDFor derives a stable key id from a public key.
func KeyIDFor(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "ed25519-" + hex.EncodeToString(sum[:6])
}

// GenerateKey creates a new development key pair.
func GenerateKey() (*KeyFile, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &KeyFile{KeyID: KeyIDFor(pub), PublicKey: base64.StdEncoding.EncodeToString(pub),
		PrivateKey: base64.StdEncoding.EncodeToString(priv)}, nil
}

// LoadSigner reads a private key file.
func LoadSigner(path string) (*Ed25519Signer, error) {
	var k KeyFile
	if err := readJSON(path, &k); err != nil {
		return nil, err
	}
	priv, err := base64.StdEncoding.DecodeString(k.PrivateKey)
	if err != nil || len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%s: not an ed25519 private key", path)
	}
	return &Ed25519Signer{id: k.KeyID, priv: ed25519.PrivateKey(priv)}, nil
}

// LoadKeyring reads one or more public key files.
func LoadKeyring(paths ...string) (Keyring, error) {
	kr := Keyring{}
	for _, p := range paths {
		var k KeyFile
		if err := readJSON(p, &k); err != nil {
			return nil, err
		}
		if err := kr.add(k); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
	}
	return kr, nil
}

// KeyringFromJSON builds a keyring from one public key file's contents.
func KeyringFromJSON(data []byte) (Keyring, error) {
	var k KeyFile
	if err := json.Unmarshal(data, &k); err != nil {
		return nil, err
	}
	kr := Keyring{}
	return kr, kr.add(k)
}

func (kr Keyring) add(k KeyFile) error {
	pub, err := base64.StdEncoding.DecodeString(k.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("not an ed25519 public key")
	}
	if KeyIDFor(pub) != k.KeyID {
		return fmt.Errorf("key id does not match public key")
	}
	kr[k.KeyID] = ed25519.PublicKey(pub)
	return nil
}

// WriteJSON writes v as indented JSON with the given permissions.
func WriteJSON(path string, v any, perm os.FileMode) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), perm)
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// ReadSignature reads <bundle>.sig.
func ReadSignature(path string) (*Signature, error) {
	var s Signature
	if err := readJSON(path, &s); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrUnsigned
		}
		return nil, err
	}
	return &s, nil
}

// Candidate is a signed bundle offered for installation.
type Candidate struct {
	Data []byte
	Sig  *Signature
}

// SelectBest installs Pro when it verifies for this license, otherwise falls
// back to community, so a lapsed license degrades to the free tier instead of
// breaking. The returned error explains why Pro was skipped.
func SelectBest(kr Keyring, pro, community *Candidate, licenseID string, now time.Time) (*Bundle, error) {
	var proErr error
	if pro != nil && licenseID != "" {
		b, err := VerifyAndDecode(kr, pro.Data, pro.Sig, licenseID, now)
		if err == nil {
			return b, nil
		}
		proErr = err
	}
	if community == nil {
		if proErr != nil {
			return nil, proErr
		}
		return nil, errors.New("no bundle available")
	}
	b, err := VerifyAndDecode(kr, community.Data, community.Sig, "", now)
	if err != nil {
		return nil, err
	}
	return b, proErr
}
