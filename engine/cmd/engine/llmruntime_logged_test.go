// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixes"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/models"
)

// adminDashboard in miniature: a loop, an error log and an unconditional
// throw, then code that cannot run.
func dashboardItem() reviewItem {
	text := "function adminDashboard(params) {\n" + // 114
		"  let x = 0;\n" + // 115
		"  for (let i = 1; i <= 10000000; i++) { x += Math.sqrt(i); }\n" + // 116
		"  logger.error({ x }, 'BLOCKING_LOOP: CPU-intensive computation');\n" + // 117
		"  throw new Error('Dashboard aggregation failed');\n" + // 118
		"  console.log(result);\n" + // 119 (cannot run)
		"}\n"
	return reviewItem{fn: models.ReviewFunction{ID: 4}, t: target{file: &indexer.File{Path: "src/orders/orderFacade.js"}}, region: fixes.Region{StartLine: 114, Text: text}}
}

var logClue = finding.Clue{Kind: finding.ClueLog, File: "src/orders/orderFacade.js", Line: 117, Weight: 0.36,
	Detail: `logged error "BLOCKING_LOOP: CPU-intensive computation" (10 times)`}

var cats = []models.Category{{ID: "01"}, {ID: "21"}}

// The line production logs the error from is reported when the model named
// only code elsewhere in the function.
func TestTheLoggedLineIsNeverLeftOut(t *testing.T) {
	named := []models.BatchSuggestion{{Function: 4, Suggestion: models.Suggestion{Line: 7, EndLine: 7, Title: "far away"}}}
	got := loggedLineCauses([]reviewItem{dashboardItem()}, []finding.Clue{logClue}, named, cats)
	if len(got) != 1 {
		t.Fatalf("got %d suggestions, want 1: %+v", len(got), got)
	}
	g := got[0]
	if g.Function != 4 || g.Line != 4 || g.EndLine != 4 || g.Category != "21" || !strings.Contains(g.Quote, "BLOCKING_LOOP") {
		t.Errorf("suggestion %+v", g)
	}
	if !strings.Contains(g.Risk, "not by the model") || !strings.Contains(g.Risk, "BLOCKING_LOOP") {
		t.Errorf("the risk should say where it came from: %q", g.Risk)
	}
	// It is grounded against the function's own lines like the model's claims.
	if _, ok := ground(dashboardItem(), g.Suggestion); !ok {
		t.Errorf("the suggestion does not ground in the function")
	}
}

// A cause the model named near the logged line is enough; nothing is added.
func TestNothingIsAddedWhenTheModelNamedTheLine(t *testing.T) {
	for _, line := range []int{4, 3, 6} { // on it, and within 2 lines of it
		named := []models.BatchSuggestion{{Function: 4, Suggestion: models.Suggestion{Line: line, EndLine: line}}}
		if got := loggedLineCauses([]reviewItem{dashboardItem()}, []finding.Clue{logClue}, named, cats); len(got) != 0 {
			t.Errorf("a cause at line %d was named near the logged line, got %+v", line, got)
		}
	}
	// Another function's cause does not count.
	other := []models.BatchSuggestion{{Function: 9, Suggestion: models.Suggestion{Line: 4, EndLine: 4}}}
	if got := loggedLineCauses([]reviewItem{dashboardItem()}, []finding.Clue{logClue}, other, cats); len(got) != 1 {
		t.Errorf("a cause in another function must not hide this one, got %d", len(got))
	}
}

// Only logged errors and raised exceptions inside a function that was read.
func TestOnlyErrorEvidenceInsideTheFunctionCounts(t *testing.T) {
	call := logClue
	call.Kind = finding.ClueCall
	elsewhere := logClue
	elsewhere.File = "lib/other.js"
	outside := logClue
	outside.Line = 900
	if got := loggedLineCauses([]reviewItem{dashboardItem()}, []finding.Clue{call, elsewhere, outside}, nil, cats); len(got) != 0 {
		t.Errorf("expected nothing, got %+v", got)
	}
	if got := loggedLineCauses([]reviewItem{dashboardItem()}, []finding.Clue{logClue}, nil, nil); got != nil {
		t.Errorf("no categories, no suggestion")
	}
}
