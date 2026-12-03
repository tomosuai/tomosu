// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package codestore

import "testing"

// An index is facts about code, and the console says which: how many lines
// it covers and what kind of sites the checks can match. Without this a
// reader only saw "1 file" and had to take the engine's word for the rest.
func TestDescribeSaysWhatIsInAnIndex(t *testing.T) {
	ix := indexFixture()
	langs, lines, sites, byKind, contents := describe(ix)

	if len(langs) != 2 || langs[0] != "javascript" || langs[1] != "python" {
		t.Errorf("languages = %v, want both, sorted", langs)
	}
	if lines != 150 {
		t.Errorf("lines = %d, want 150 across both files", lines)
	}
	if sites != 5 {
		t.Errorf("sites = %d, want 5", sites)
	}
	if byKind["call"] != 3 || byKind["function"] != 1 || byKind["sql"] != 1 {
		t.Errorf("by kind = %v", byKind)
	}
	// Biggest file first, so the bulk of an index is the first thing read.
	if len(contents) != 2 || contents[0].Path != "app.py" {
		t.Fatalf("contents = %+v, want app.py first", contents)
	}
	if contents[0].Sites != 4 || contents[0].ByKind["call"] != 2 {
		t.Errorf("app.py = %+v", contents[0])
	}
	if contents[0].ParseErrors != 2 {
		t.Error("a file the parser could not fully read must say so: part of it is unchecked")
	}
}

// A missing index describes as empty rather than panicking.
func TestDescribeHandlesNoIndex(t *testing.T) {
	langs, lines, sites, byKind, contents := describe(nil)
	if langs != nil || lines != 0 || sites != 0 || len(byKind) != 0 || contents != nil {
		t.Errorf("describe(nil) = %v %d %d %v %v", langs, lines, sites, byKind, contents)
	}
}
