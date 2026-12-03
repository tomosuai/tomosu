// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Every catalogue rule is tier community since the open-source release; a customized copy is the
// customer's own rule, so it must be tier unassigned or SaveRule refuses it (try-it-console step 6).
func TestCustomizedCommunityRuleIsUnassigned(t *testing.T) {
	dir := t.TempDir()
	live := &liveRules{}
	live.set(&ruleSource{version: "community/1", checks: []*rules.Check{{
		ID: "01.timeout", Name: "Timeout", Category: "01", Kind: rules.KindPreMerge,
		Tier: rules.TierCommunity, Status: rules.StatusActive, Version: 3,
	}}})
	store, err := graph.Open(filepath.Join(dir, "graph.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	code := codestore.Open(filepath.Join(dir, "idx"), nil)
	recs := book.New(book.Config{Code: code, Rules: live, Store: store, Runtime: func(string) ([]finding.Finding, error) { return nil, nil }})
	c := &console{dataDir: dir, live: live, recs: recs, store: store}

	id, err := c.CustomizeRule("01.timeout", "test")
	if err != nil || id != "01.timeout.custom" {
		t.Fatalf("customize: %q %v", id, err)
	}
	b, err := os.ReadFile(filepath.Join(c.customDir(), id, "check.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "tier: unassigned") || strings.Contains(string(b), "tier: community") {
		t.Fatalf("the copy must be tier unassigned:\n%s", b)
	}
}
