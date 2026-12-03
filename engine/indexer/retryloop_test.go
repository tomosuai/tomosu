// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package indexer

import "testing"

// A call in the guarded block of a retry loop runs once per success, so
// it is marked loop_retry; a call in a loop over items is not.
func TestLoopRetryFact(t *testing.T) {
	f := &File{Sites: []Site{
		{Kind: SiteLoop, Line: 1, EndLine: 6, Facts: map[string]any{"infinite": false, "iter_call": "range", "try_exits": true}},
		{Kind: SiteCall, Line: 3, Facts: map[string]any{"in_try": true}},
		{Kind: SiteCall, Line: 5, Facts: map[string]any{"in_try": false}},
		{Kind: SiteLoop, Line: 10, EndLine: 14, Facts: map[string]any{"infinite": false, "iter_call": "", "try_exits": true}},
		{Kind: SiteCall, Line: 12, Facts: map[string]any{"in_try": true}},
		{Kind: SiteLoop, Line: 20, EndLine: 24, Facts: map[string]any{"infinite": true, "iter_call": "", "try_exits": false}},
		{Kind: SiteCall, Line: 22, Facts: map[string]any{"in_try": true}},
		{Kind: SiteLoop, Line: 30, EndLine: 34, Facts: map[string]any{"infinite": true}},
		{Kind: SiteLoop, Line: 40, EndLine: 44, Facts: map[string]any{"infinite": false, "counted": true, "try_exits": true}},
		{Kind: SiteCall, Line: 42, Facts: map[string]any{"in_try": true}},
		{Kind: SiteCall, Line: 32, Facts: map[string]any{"in_try": true}},
	}}
	AnnotateAgents(f)
	want := map[int]any{3: true, 5: false, 12: false, 22: false, 32: nil, 42: true}
	for _, s := range f.Sites {
		if s.Kind != SiteCall {
			continue
		}
		if got := s.Facts["loop_retry"]; got != want[s.Line] {
			t.Errorf("line %d: loop_retry = %v, want %v", s.Line, got, want[s.Line])
		}
	}
}
