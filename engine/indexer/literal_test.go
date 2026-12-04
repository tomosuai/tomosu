// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package indexer

import "testing"

func TestParseNumber(t *testing.T) {
	cases := map[string]any{
		"30": int64(30), "1_000": int64(1000), "30u64": int64(30), "0x10": int64(16),
		"-2": int64(-2), "2.5": 2.5, "1e3": 1000.0, "10n": int64(10), "0.5f32": 0.5,
	}
	for in, want := range cases {
		got, ok := ParseNumber(in)
		if !ok || got != want {
			t.Errorf("ParseNumber(%q) = %v, %v; want %v", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "x", "time.Second", "5 * time.Second"} {
		if _, ok := ParseNumber(bad); ok {
			t.Errorf("ParseNumber(%q) accepted", bad)
		}
	}
}

func TestStarHeight(t *testing.T) {
	cases := map[string]int{
		"abc": 0, "a+": 1, "^(a+)+$": 2, `(\w+)*x`: 2, "(a|b)*c": 1, `\(a+\)+`: 1,
		"[(+]*": 1, "((a*)*)*": 3, "a{2,}": 1, "a{2,5}": 0, "(a?)+": 1,
	}
	for p, want := range cases {
		if got := StarHeight(p); got != want {
			t.Errorf("StarHeight(%q) = %d, want %d", p, got, want)
		}
	}
}

func TestAmbiguousRepeat(t *testing.T) {
	cases := map[string]bool{
		"^(a+)+$": true, `^(\w+\s?)+$`: true, `^([a-z0-9]+-?)+$`: true, `^([a-zA-Z0-9]+)*@x\.com$`: true,
		`(\s*\w+)*`: true, `((a*)*)*`: true, `(?:x|(a+))*`: true,
		`^[a-z0-9]+(?:-[a-z0-9]+)*$`: false, `^[A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*$`: false,
		`^[A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*|\['[^']*?']|\["[^"]*?"]|\[\d+]|\[[A-Za-z_$][\w$]*])*$`: false,
		`(\w+)\s`: false, `(a|b)*c`: false, `^([a-z]+\.)+[a-z]+$`: false, `\(a+\)+`: false, `[(+]*`: false,
	}
	for p, want := range cases {
		if got := AmbiguousRepeat(p); got != want {
			t.Errorf("AmbiguousRepeat(%q) = %v, want %v", p, got, want)
		}
	}
}
