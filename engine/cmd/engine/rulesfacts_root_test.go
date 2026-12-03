// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// `rules facts` finds the repository's rules from any folder inside it.
func TestFactRootsFromSubfolder(t *testing.T) {
	repo := t.TempDir()
	for _, d := range []string{"rules/v1/pre-merge", "engine/indexer/factsamples", "engine/cmd"} {
		if err := os.MkdirAll(filepath.Join(repo, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(filepath.Join(repo, "engine", "cmd"))
	roots, samples := factRoots(nil)
	if len(roots) != 1 || roots[0] != filepath.Join(repo, "rules") || len(samples) != 1 {
		t.Errorf("roots %v samples %v", roots, samples)
	}
	t.Chdir(t.TempDir())
	if roots, _ := factRoots(nil); roots != nil {
		t.Errorf("outside a repository: %v", roots)
	}
}
