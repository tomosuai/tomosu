// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ruletest

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/rules"
)

func TestReferences(t *testing.T) {
	refs, err := References(`has(site.kwargs) && "timeout" in site.kwargs || site.calls.exists(c, c.callee == "x") && code.is_test && runtime.count > 1 && site.route.path != ""`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, r := range refs {
		got[r.Var+"."+r.Name] = r.Guarded
	}
	want := map[string]bool{"site.kwargs": true, "site.calls": false, "code.is_test": false, "runtime.count": false, "site.route": false}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, g := range want {
		if got[k] != g {
			t.Errorf("%s guarded %v, want %v (%v)", k, got[k], g, got)
		}
	}
}

// TestRulesContract runs the contract over every rule in the repository:
// no rule may read a fact its languages never give its target.
func TestRulesContract(t *testing.T) {
	root := filepath.Join("..", "..", "rules")
	reg, err := BuildRegistry(root, filepath.Join("..", "indexer", "factsamples"))
	if err != nil {
		t.Fatal(err)
	}
	paths, err := filepath.Glob(filepath.Join(root, "v1", "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	dirs, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		paths = append(paths, filepath.Join(d, "check.yaml"))
	}
	set, err := rules.LoadPaths(paths...)
	if err != nil {
		t.Fatal(err)
	}
	problems := Contract(set, reg)
	var lines []string
	for _, p := range problems {
		lines = append(lines, p.String())
	}
	if len(lines) > 0 {
		t.Errorf("%d rule(s) read facts that are never there:\n%s", len(lines), strings.Join(lines, "\n"))
	}
}
