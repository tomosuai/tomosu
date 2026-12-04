// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ruletest

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tomosuai/tomosu/engine/rules"
)

func TestHarnessRunsExampleCheck(t *testing.T) {
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	dirs, err := Discover("testdata")
	if err != nil || len(dirs) != 1 {
		t.Fatalf("discover: %v %v", dirs, err)
	}
	res, err := Run(context.Background(), ev, dirs...)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 5 {
		t.Fatalf("want 5 results, got %d: %v", len(res), res)
	}
	for _, r := range res {
		if !r.OK() {
			t.Error(r)
		}
	}
}

func TestHarnessRequiresBothExampleKinds(t *testing.T) {
	dir := t.TempDir()
	src, _ := os.ReadFile("testdata/01.external-call-timeouts/check.yaml")
	os.WriteFile(filepath.Join(dir, "check.yaml"), src, 0o644)
	os.MkdirAll(filepath.Join(dir, "tests", "positive"), 0o755)
	os.WriteFile(filepath.Join(dir, "tests", "positive", "a.json"),
		[]byte(`{"site":{"kind":"http_call","client":"requests","kwargs":[]}}`), 0o644)
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	res, err := Run(context.Background(), ev, dir)
	if err != nil {
		t.Fatal(err)
	}
	failed := 0
	for _, r := range res {
		if !r.OK() {
			failed++
		}
	}
	if failed != 1 {
		t.Fatalf("missing negative examples must fail the check: %v", res)
	}
}
