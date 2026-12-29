// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"testing"

	"github.com/tomosuai/tomosu/engine/rules"
)

// Review R2: your own rule replaces a shipped rule with the same id only
// when it says overrides: true; otherwise the shipped rule stays.
func TestCustomRulesOverrideOnlyWhenTheySaySo(t *testing.T) {
	shipped := &rules.Check{ID: "01.x", Name: "shipped", Status: rules.StatusActive, Detect: &rules.Detect{}}
	var l liveRules
	l.set(&ruleSource{checks: []*rules.Check{shipped}, version: "v1"})

	l.setCustom([]*rules.Check{{ID: "01.x", Name: "mine", Status: rules.StatusActive, Detect: &rules.Detect{}}})
	if cs, _ := l.Current(); len(cs) != 1 || cs[0].Name != "shipped" {
		t.Fatalf("without overrides the shipped rule must stay: %+v", cs)
	}
	l.setCustom([]*rules.Check{{ID: "01.x", Name: "mine", Status: rules.StatusActive, Detect: &rules.Detect{}, Overrides: true}})
	if cs, v := l.Current(); len(cs) != 1 || cs[0].Name != "mine" || v != "v1+custom1" {
		t.Fatalf("with overrides: true yours replaces it: %+v %s", cs, v)
	}
}
