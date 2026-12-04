// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package evals

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tomosuai/tomosu/engine/rules"
)

// TestRepositoryRules runs the evals over the repository's rules: no rule
// fires on another rule's clean example, every drop-in fix applies, parses
// and removes its finding, and runtime examples give only real facts.
func TestRepositoryRules(t *testing.T) {
	ev, err := rules.NewEvaluator(rules.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := Run(context.Background(), ev, filepath.Join("..", "..", "rules"))
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("EVALS_VERBOSE") != "" {
		t.Logf("%d rules, %d clean examples, %d fixes", rep.Rules, rep.CleanExamples, len(rep.Fixes))
	}
	for _, c := range rep.Cross {
		t.Errorf("cross-rule false positive: %s fires on %s:%d: %s", c.Rule, c.Example, c.Line, c.Code)
	}
	for _, f := range rep.FixFailures() {
		t.Errorf("fix: %s on %s:%d: %s", f.Rule, f.Example, f.Line, f.Problem)
	}
	for _, p := range rep.RuntimeExamples {
		t.Errorf("runtime example: %s %s gives %s, which the graph never gives", p.Rule, p.Example, p.Fact)
	}
}
