// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"time"
)

// Signed uploads. Each install signs what it
// sends with its own Ed25519 key, so Tomosu cloud can pin an install id to
// one key on first sight and then reject uploads that claim another
// install's id, were altered on the way, or are old copies sent again. The
// header names and the context string carry no product name.
const (
	HeaderInstallKey = "X-Install-Key"       // base64 of the 32-byte public key
	HeaderTimestamp  = "X-Install-Timestamp" // Unix seconds when signed
	HeaderSignature  = "X-Install-Signature" // base64 of the 64-byte signature
	// SignalsContext names what a signature is for, so a signature made for
	// one kind of upload can never be replayed as another.
	SignalsContext = "signals-v1"
)

// SignedMessage is exactly what a signature covers: the context, the
// timestamp, the install id and the SHA-256 of the request body (hex), one
// per line with no trailing newline.
func SignedMessage(context string, ts int64, installID string, body []byte) []byte {
	sum := sha256.Sum256(body)
	return []byte(context + "\n" + strconv.FormatInt(ts, 10) + "\n" + installID + "\n" + hex.EncodeToString(sum[:]))
}

// Signer returns a function that signs a request body for context, giving
// the three headers to send, or nil when the identity has no key.
func (id Identity) Signer(context string, now func() time.Time) func(body []byte) map[string]string {
	if len(id.SignKey) != ed25519.SeedSize || id.InstallID == "" {
		return nil
	}
	priv := ed25519.NewKeyFromSeed(id.SignKey)
	pub := base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
	return func(body []byte) map[string]string {
		ts := now().Unix()
		// Sign the install id the body carries: learning signals may send the
		// computer's system key there instead of this install's own id.
		installID := id.InstallID
		var in struct {
			InstallID string `json:"install_id"`
		}
		if json.Unmarshal(body, &in) == nil && in.InstallID != "" {
			installID = in.InstallID
		}
		sig := ed25519.Sign(priv, SignedMessage(context, ts, installID, body))
		return map[string]string{
			HeaderInstallKey: pub,
			HeaderTimestamp:  strconv.FormatInt(ts, 10),
			HeaderSignature:  base64.StdEncoding.EncodeToString(sig),
		}
	}
}

// PublicKey is this install's signing public key (base64), or "" without one.
func (id Identity) PublicKey() string {
	if len(id.SignKey) != ed25519.SeedSize {
		return ""
	}
	return base64.StdEncoding.EncodeToString(ed25519.NewKeyFromSeed(id.SignKey).Public().(ed25519.PublicKey))
}
