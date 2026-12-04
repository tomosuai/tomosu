// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/indexer"
)

// A runtime finding that cannot be tied to code says which index is missing:
// the service's, the running release's, or neither.
func TestUnlinkedReason(t *testing.T) {
	if got := unlinkedReason(nil, "shop", "v1"); !strings.Contains(got, "run.index_dir") {
		t.Errorf("no folder: %q", got)
	}
	dir := t.TempDir()
	js, _ := json.Marshal(indexer.Index{SchemaVersion: indexer.SchemaVersion, Repo: "acme/shop", Commit: "0123456789abcdef0123", Services: []string{"shop"}})
	if err := os.WriteFile(filepath.Join(dir, "shop.json"), js, 0o644); err != nil {
		t.Fatal(err)
	}
	code := codestore.Open(dir, nil)
	if err := code.Reload(); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ service, version, want string }{
		{"billing", "v1", "no code index for service billing"},
		{"shop", "v9", "release v9 of shop has no code index"},
		{"shop", "", "sends no service.version"},
		{"shop", "0123456789ab", "nothing in the production data"},
	}
	for _, c := range cases {
		if got := unlinkedReason(code, c.service, c.version); !strings.Contains(got, c.want) {
			t.Errorf("%s@%s: %q, want %q", c.service, c.version, got, c.want)
		}
	}
}
