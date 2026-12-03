// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package snapshot holds the signed rules bundle embedded in the binary, so
// the engine works offline with no account.
//
// `make snapshot` copies a signed bundle, its signature and the public key
// that verifies it into data/ before the final build. A binary built without
// that step (plain `go build`, `go test`) has no snapshot and says so.
package snapshot

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/tomosuai/tomosu/engine/bundle"
)

//go:embed data
var data embed.FS

// ErrNone means this binary was built without a rules snapshot.
var ErrNone = errors.New("this build has no embedded rules snapshot")

// Present reports whether a snapshot is embedded.
func Present() bool {
	_, err := data.ReadFile("data/bundle.json")
	return err == nil
}

// Load verifies and decodes the embedded snapshot.
func Load(licenseID string, now time.Time) (*bundle.Bundle, error) {
	b, err := data.ReadFile("data/bundle.json")
	if err != nil {
		return nil, ErrNone
	}
	sigData, err := data.ReadFile("data/bundle.json.sig")
	if err != nil {
		return nil, fmt.Errorf("embedded snapshot has no signature: %w", err)
	}
	pub, err := data.ReadFile("data/trust.pub.json")
	if err != nil {
		return nil, fmt.Errorf("embedded snapshot has no trusted key: %w", err)
	}
	var sig bundle.Signature
	if err := json.Unmarshal(sigData, &sig); err != nil {
		return nil, err
	}
	kr, err := bundle.KeyringFromJSON(pub)
	if err != nil {
		return nil, err
	}
	return bundle.VerifyAndDecode(kr, b, &sig, licenseID, now)
}
