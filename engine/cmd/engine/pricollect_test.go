// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/rules"
)

func TestTheSameFindingFromTheIndexAndABranchScanCountsOnce(t *testing.T) {
	at := finding.Location{Repo: "o/a", File: "app.py", StartLine: 10}
	items := []book.Item{
		{Finding: finding.Finding{ID: "f-1", CheckID: "01.timeout", Location: at, RulesVersion: "v1"}},
		{Finding: finding.Finding{ID: "fb-1", CheckID: "01.timeout", Location: at}}, // same problem, from a branch scan
		{Finding: finding.Finding{ID: "f-2", CheckID: "01.timeout", Location: finding.Location{Repo: "o/a", File: "app.py", StartLine: 40}}},
		{Finding: finding.Finding{ID: "f-3", CheckID: "ai.21", Title: "one", Location: at}},
		{Finding: finding.Finding{ID: "f-4", CheckID: "ai.21", Title: "two", Location: at}},                    // a different model finding at the same place
		{Finding: finding.Finding{ID: "f-5", CheckID: "01.timeout", Location: finding.Location{File: "x.py"}}}, // no repository
	}
	got, _, version := groupFindings(items, nil)
	if n := len(got["o/a"]); n != 4 {
		t.Errorf("findings of o/a: %d, want 4 (the duplicate counts once)", n)
	}
	if version != "v1" {
		t.Errorf("rules version %q", version)
	}
}

// An accepted fix counts as fixed at once, before its pull request merges,
// so the PRI shows what accepting it does; one closed without merging counts
// again. Accepting either copy of the same problem fixes both.
func TestAcceptedFixesCountAsFixedUntilTheirPullRequestIsClosed(t *testing.T) {
	acc := &graph.Reaction{Reaction: graph.ReactionAccepted}
	rej := &graph.Reaction{Reaction: graph.ReactionRejected}
	loc := func(line int) finding.Location { return finding.Location{Repo: "o/a", File: "app.py", StartLine: line} }
	items := []book.Item{
		{Finding: finding.Finding{ID: "f-open", CheckID: "01.timeout", Location: loc(1)}},
		{Finding: finding.Finding{ID: "f-no-pr", CheckID: "01.timeout", Location: loc(2)}, Reaction: acc},  // accepted, no PR yet
		{Finding: finding.Finding{ID: "f-pr-open", CheckID: "02.logs", Location: loc(3)}, Reaction: acc},   // PR open
		{Finding: finding.Finding{ID: "f-merged", CheckID: "02.logs", Location: loc(4)}, Reaction: acc},    // PR merged
		{Finding: finding.Finding{ID: "f-closed", CheckID: "21.swallow", Location: loc(5)}, Reaction: acc}, // PR closed unmerged
		{Finding: finding.Finding{ID: "f-index", CheckID: "22.retry", Location: loc(6)}},                   // same problem twice:
		{Finding: finding.Finding{ID: "fb-branch", CheckID: "22.retry", Location: loc(6)}, Reaction: acc},  // accepted on the branch copy
		{Finding: finding.Finding{ID: "f-rejected", CheckID: "23.leak", Location: loc(7)}, Reaction: rej},  // not accepted
	}
	states := map[string]string{"f-pr-open": fixpr.StateOpen, "f-merged": fixpr.StateMerged, "f-closed": fixpr.StateClosed}
	got, accepted, _ := groupFindings(items, states)
	var left []string
	for _, f := range got["o/a"] {
		left = append(left, f.ID)
	}
	want := []string{"f-open", "f-closed", "f-rejected"}
	if len(left) != len(want) {
		t.Fatalf("still counted: %v, want %v", left, want)
	}
	for i := range want {
		if left[i] != want[i] {
			t.Fatalf("still counted: %v, want %v", left, want)
		}
	}
	// No PR yet, PR open, and the problem accepted on its branch copy: 3 not
	// merged. The merged one is fixed, not pending.
	if accepted["o/a"] != 3 {
		t.Errorf("accepted not merged: %d, want 3", accepted["o/a"])
	}
}

// An answer that ran out of time must not be used or remembered: it would drop the
// rules that were simply not reached, for as long as the commit stays the same.
func TestAnApplicabilityThatRanOutOfTimeIsNotKept(t *testing.T) {
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	chk := &rules.Check{ID: "01.a", Category: "01", Kind: rules.KindPreMerge, Name: "a", Version: 1, Tier: rules.TierUnassigned, Status: rules.StatusActive,
		Detect: &rules.Detect{Analyzer: "cel", Target: indexer.SiteCall, Condition: "true", Applies: "true"}}
	idx := &indexer.Index{Files: []indexer.File{{Path: "a.py", Language: "python", Facts: map[string]any{}, Sites: []indexer.Site{{Kind: indexer.SiteCall, Facts: map[string]any{}}}}}}

	c := &priCollector{ev: ev, limit: time.Nanosecond}
	if got := c.appliesTo("o/a", idx, "c1", "v1", []*rules.Check{chk}); got != nil {
		t.Errorf("an unfinished answer must read as unknown, got %v", got)
	}
	if len(c.cache) != 0 {
		t.Errorf("an unfinished answer was remembered: %v", c.cache)
	}

	c.limit = time.Minute
	if got := c.appliesTo("o/a", idx, "c1", "v1", []*rules.Check{chk}); !got["01.a"] {
		t.Errorf("with time to finish the rule applies: %v", got)
	}
	if len(c.cache) != 1 {
		t.Errorf("a finished answer is kept per commit: %v", c.cache)
	}
}
