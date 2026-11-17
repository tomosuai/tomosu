package main

import (
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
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
	got, version := groupFindings(items)
	if n := len(got["o/a"]); n != 4 {
		t.Errorf("findings of o/a: %d, want 4 (the duplicate counts once)", n)
	}
	if version != "v1" {
		t.Errorf("rules version %q", version)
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
