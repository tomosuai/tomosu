// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package indexer

import "testing"

// Words that strconv reads as numbers are names in code. They must not become
// numbers, and no number may be infinite or NaN: the index is JSON, which
// cannot hold them (one such value made `index --pack` fail for a whole repo).
func TestParseNumberIsOnlyForNumbers(t *testing.T) {
	for _, s := range []string{"inf", "Inf", "INF", "infinity", "Infinity", "-Infinity", "+Inf", "NaN", "nan", "", "-", "abc", "1e999", "-1e999"} {
		if v, ok := ParseNumber(s); ok {
			t.Errorf("ParseNumber(%q) = %v, want not a number", s, v)
		}
	}
	for s, want := range map[string]any{"42": int64(42), "-7": int64(-7), "1_000": int64(1000), "0x1f": int64(31), "10u64": int64(10),
		"2.5": 2.5, "-2.5": -2.5, ".5": 0.5, "1e3": 1000.0, "2.5f32": 2.5} {
		if v, ok := ParseNumber(s); !ok || v != want {
			t.Errorf("ParseNumber(%q) = %v %v, want %v", s, v, ok, want)
		}
	}
}
