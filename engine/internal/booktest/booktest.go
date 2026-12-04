// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package booktest builds a recommendations book over the demo shop's code
// for tests: the real rules, the demo's index, and one runtime finding
// (retries piling up on the payment call made by checkout).
package booktest

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/premerge"
	"github.com/tomosuai/tomosu/engine/rules"
)

type fixed struct{ checks []*rules.Check }

func (f fixed) Current() ([]*rules.Check, string) { return f.checks, "test" }

// Setup builds a book over the demo shop's code with one runtime finding:
// retries piling up on the payment call made by checkout.
// Setup returns the book and its store. root is the repository root
// relative to the calling test's package directory ("../..").
func Setup(t *testing.T, root string, withSource bool) (*book.Book, *graph.Store, []*rules.Check) {
	t.Helper()
	return SetupWith(t, root, withSource, nil)
}

// SetupWith is Setup with a hook to change the book's config.
func SetupWith(t *testing.T, root string, withSource bool, change func(*book.Config)) (*book.Book, *graph.Store, []*rules.Check) {
	t.Helper()
	dir := t.TempDir()
	shop, _ := filepath.Abs(filepath.Join(root, "demo", "shop"))
	idx, err := premerge.IndexRepo(context.Background(), shop, premerge.IndexOptions{Repo: "demo/shop", Commit: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(idx)
	os.MkdirAll(filepath.Join(dir, "idx"), 0o755)
	os.WriteFile(filepath.Join(dir, "idx", "shop.json"), b, 0o644)
	code := codestore.Open(filepath.Join(dir, "idx"), nil)
	if err := code.Reload(); err != nil {
		t.Fatal(err)
	}
	st, err := graph.Open(filepath.Join(dir, "g.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	set, err := rules.LoadPaths(filepath.Join(root, "rules"))
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	rt := finding.Finding{ID: "r-retries", CheckID: "R11.retry-amplification", Origin: finding.OriginRuntime, Weight: 0.6,
		Location: finding.Location{Repo: "demo/shop", Commit: "c1", File: "app.py", StartLine: 65, Symbol: "checkout"},
		Evidence: []finding.Evidence{{SignalID: "R11.retry-amplification", Subject: "POST /checkout → POST → payments", Dependency: "http",
			Confidence: 0.9, LinkMethod: "http-route", Status: "active", Stats: map[string]any{"repeat_share": 0.25}}}}
	cfg := book.Config{Code: code, Rules: fixed{set.Sorted()}, Eval: ev, Store: st,
		Runtime: func(status string) ([]finding.Finding, error) {
			if status == "active" {
				return []finding.Finding{rt}, nil
			}
			return nil, nil
		}, Now: func() time.Time { return time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC) }}
	if withSource {
		cfg.Sources = map[string]string{"demo/shop": shop}
	}
	if change != nil {
		change(&cfg)
	}
	return book.New(cfg), st, set.Sorted()
}
