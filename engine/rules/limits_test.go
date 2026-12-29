// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package rules

import (
	"strings"
	"testing"
)

// Review R4: hostile checks are refused at compile time: oversized params,
// deeply nested or overlong conditions.
func TestCompileRefusesCostlyChecks(t *testing.T) {
	ev, err := NewEvaluator(DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	big := make([]any, 20000)
	for i := range big {
		big[i] = "padding-value"
	}
	deep := strings.Repeat("(", 200) + "true" + strings.Repeat(")", 200)
	for name, d := range map[string]*Detect{
		"huge params":    {Analyzer: "cel", Target: "call", Condition: "true", Params: map[string]any{"list": big}},
		"deep nesting":   {Analyzer: "cel", Target: "call", Condition: deep},
		"long condition": {Analyzer: "cel", Target: "call", Condition: strings.Repeat("true && ", 1000) + "true"},
	} {
		if err := ev.Compile(&Check{ID: "x", Detect: d}); err == nil {
			t.Errorf("%s: compiled, want refused", name)
		}
	}
	if err := ev.Compile(&Check{ID: "ok", Detect: &Detect{Analyzer: "cel", Target: "call", Condition: "site.calls > params.n", Params: map[string]any{"n": 3}}}); err != nil {
		t.Errorf("an ordinary check: %v", err)
	}
}
