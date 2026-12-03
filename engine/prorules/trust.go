// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package prorules

import (
	"embed"
	"io/fs"

	"github.com/tomosuai/tomosu/engine/bundle"
)

// The public keys Tomosu cloud signs Pro rules with, built into every engine.
// Public keys are not secrets: they only let the engine check that an envelope
// really comes from Tomosu cloud. Because they are compiled in, someone who builds
// the engine, signs in and presses Update now needs no key file, no setting and no
// extra step. Add a file here to rotate keys (several can be trusted at once); the
// private halves never come near this repository.
//
//go:embed trust/*.pub.json
var trustFS embed.FS

// CloudKeyring returns the built-in keys. It cannot fail at run time: a bad file
// would fail the tests that load it.
func CloudKeyring() bundle.Keyring {
	kr := bundle.Keyring{}
	entries, _ := fs.ReadDir(trustFS, "trust")
	for _, e := range entries {
		b, err := trustFS.ReadFile("trust/" + e.Name())
		if err != nil {
			continue
		}
		one, err := bundle.KeyringFromJSON(b)
		if err != nil {
			continue
		}
		for id, k := range one {
			kr[id] = k
		}
	}
	return kr
}
