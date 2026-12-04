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

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/indexer"
)

// Setup health says exactly what keeps Tomosu Agent from turning production
// problems into fixes.
func TestRuntimeAgentReadiness(t *testing.T) {
	dir := t.TempDir()
	js, _ := json.Marshal(indexer.Index{SchemaVersion: indexer.SchemaVersion, Repo: "acme/shop", Commit: "c1"})
	if err := os.WriteFile(filepath.Join(dir, "shop.json"), js, 0o644); err != nil {
		t.Fatal(err)
	}
	code := codestore.Open(dir, nil)
	if err := code.Reload(); err != nil {
		t.Fatal(err)
	}
	off := false
	cfg := &config.Config{}
	cfg.LLM.Enabled = true
	cfg.LLM.Review = &off
	if ok, detail, fix := runtimeAgentReadiness(cfg, code, book.New(book.Config{})); ok || !strings.Contains(detail, "llm.review") || !strings.Contains(fix, "llm.review") {
		t.Errorf("switch off: %v %q %q", ok, detail, fix)
	}
	cfg.LLM.Review = nil
	if ok, detail, fix := runtimeAgentReadiness(cfg, code, book.New(book.Config{})); ok || !strings.Contains(detail, "no source folder for acme/shop") || !strings.Contains(fix, "run.sources") {
		t.Errorf("no source: %v %q %q", ok, detail, fix)
	}
	if ok, detail, _ := runtimeAgentReadiness(cfg, code, book.New(book.Config{Sources: map[string]string{"acme/shop": "/src"}})); !ok || detail != "on for 1 repository" {
		t.Errorf("ready: %v %q", ok, detail)
	}
	if ok, detail, _ := runtimeAgentReadiness(cfg, codestore.Open(t.TempDir(), nil), book.New(book.Config{})); ok || !strings.Contains(detail, "no code indexes") {
		t.Errorf("no index: %v %q", ok, detail)
	}
}
