// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"regexp"
	"testing"
)

// The menu (.side, position:fixed) is drawn inside <main> on every page. A
// transform, filter or animation on main makes main the menu's containing
// block, so the menu jumps into the middle of the page while it runs.
func TestMainNeverMovesTheMenu(t *testing.T) {
	css := layoutCSS + modernCSS + polishCSS
	bad := regexp.MustCompile(`(^|[{};\s,])main(\.[\w-]+)?\s*\{[^}]*\b(animation|transform|filter|perspective|will-change|contain)\s*:`)
	if m := bad.FindString(css); m != "" {
		t.Fatalf("a rule on main would pull the fixed menu into the page: %q", m)
	}
}

func TestSevBarSkipsEmptyAndOrdersBySeverity(t *testing.T) {
	got := sevBar(map[string]int{"Low": 3, "Critical": 2, "High": 0})
	if len(got) != 2 || got[0] != (sevSeg{"critical", 2}) || got[1] != (sevSeg{"low", 3}) {
		t.Fatalf("sevBar = %+v", got)
	}
	if sevBar(map[string]int{}) != nil {
		t.Fatal("no open findings should draw no bar")
	}
}
