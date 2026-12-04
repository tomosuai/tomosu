// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package rules

import "testing"

func TestCoverage(t *testing.T) {
	cel := &Detect{Analyzer: "cel", Target: "call", Condition: "true"}
	list := []*Check{
		{ID: "18.a", Category: "18", Kind: KindPreMerge, Status: StatusActive, Detect: cel, Scope: Scope{Languages: []string{"python"}}},
		{ID: "18.a.go", Category: "18", Kind: KindPreMerge, Status: StatusShadow, Detect: cel, Scope: Scope{Languages: []string{"go"}}},
		{ID: "18.b", Category: "18", Kind: KindPreMerge, Status: StatusCandidate},
		{ID: "18.c", Category: "18", Kind: KindPreMerge, Status: StatusDeferred},
		{ID: "18.d", Category: "18", Kind: KindPreMerge, Status: StatusCandidate},
		{ID: "18.d.js", Category: "18", Kind: KindPreMerge, Status: StatusShadow, Detect: cel, Scope: Scope{Languages: []string{"javascript", "typescript"}}},
		{ID: "R02.x", Category: "R02", Kind: KindRuntime, Status: StatusActive, Detect: cel},
	}
	s := NewSet()
	for _, c := range list {
		s.Checks[c.ID] = c
	}
	cov := Coverage(s)
	if len(cov) != 1 {
		t.Fatalf("coverage = %+v", cov)
	}
	c := cov[0]
	if c.InScope != 3 || c.Implemented != 2 || c.Active != 1 || c.Shadow != 1 {
		t.Errorf("counts = %+v", c)
	}
	if c.ByLanguage["python"] != 1 || c.ByLanguage["go"] != 1 || c.ByLanguage["javascript"] != 1 || c.ByLanguage["rust"] != 0 {
		t.Errorf("languages = %v", c.ByLanguage)
	}
	if len(c.Missing) != 1 || c.Missing[0] != "18.b" {
		t.Errorf("missing = %v", c.Missing)
	}
}
