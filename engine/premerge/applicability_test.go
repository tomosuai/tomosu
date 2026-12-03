// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package premerge

import (
	"context"
	"testing"

	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/rules"
)

func TestApplicabilityCountsWhatTheCodeHasNotWhatItGotWrong(t *testing.T) {
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	mk := func(id, target, applies string, langs ...string) *rules.Check {
		return &rules.Check{ID: id, Category: "01", Kind: rules.KindPreMerge, Name: id, Version: 1, Tier: rules.TierUnassigned, Status: rules.StatusActive,
			Scope:  rules.Scope{Languages: langs},
			Detect: &rules.Detect{Analyzer: "cel", Target: target, Condition: `true`, Applies: applies}}
	}
	idx := &indexer.Index{Files: []indexer.File{{Path: "a.py", Language: "python", Facts: map[string]any{},
		Sites: []indexer.Site{
			{Kind: indexer.SiteCall, Facts: map[string]any{"callee": "requests.get"}},
			{Kind: indexer.SiteLoop, Facts: map[string]any{}},
		}}}}
	checks := []*rules.Check{
		mk("a.http", indexer.SiteCall, `site.callee.startsWith("requests.")`, "python"), // the construct is there
		mk("b.db", indexer.SiteCall, `site.callee.startsWith("psycopg2.")`, "python"),   // no database call at all
		mk("c.loop", indexer.SiteLoop, ``, "python"),                                    // no applies: a loop exists
		mk("d.except", indexer.SiteExcept, ``, "python"),                                // no applies: no handler exists
		mk("e.go", indexer.SiteCall, ``, "go"),                                          // other language
	}
	got := Applicability(context.Background(), ev, checks, idx, Options{})
	want := map[string]bool{"a.http": true, "b.db": false, "c.loop": false, "d.except": false, "e.go": false}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s: applies=%v, want %v", id, got[id], w)
		}
	}
	if Applicability(context.Background(), ev, checks, nil, Options{}) != nil {
		t.Error("with no index nothing is known")
	}
}
