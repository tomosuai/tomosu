// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package prorules

import (
	"encoding/json"
	"io/fs"
	"testing"

	"github.com/tomosuai/tomosu/engine/bundle"
)

// Every file under trust/ must be a valid public key (never a private one), or an
// engine built from the repository could not open the Pro rules.
func TestCloudKeyringHoldsEveryBuiltInKey(t *testing.T) {
	entries, err := fs.ReadDir(trustFS, "trust")
	if err != nil || len(entries) == 0 {
		t.Fatalf("no built-in keys: %v", err)
	}
	kr := CloudKeyring()
	if len(kr) != len(entries) {
		t.Fatalf("%d key files but %d keys loaded", len(entries), len(kr))
	}
	for _, e := range entries {
		b, _ := trustFS.ReadFile("trust/" + e.Name())
		var k bundle.KeyFile
		if err := json.Unmarshal(b, &k); err != nil {
			t.Fatal(err)
		}
		if k.PrivateKey != "" {
			t.Errorf("%s holds a private key: only public keys may be built in", e.Name())
		}
		if _, ok := kr[k.KeyID]; !ok {
			t.Errorf("%s (%s) did not load", e.Name(), k.KeyID)
		}
	}
}
