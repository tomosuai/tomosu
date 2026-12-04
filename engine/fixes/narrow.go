// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixes

import (
	"strings"

	"github.com/tomosuai/tomosu/engine/indexer"
)

// NarrowRegion finds a smaller part of region r that still holds lines lo..hi
// (1-based, inclusive), for a function too large to send to a model whole.
// fits says whether a candidate is small enough. The largest part that fits
// wins, so the model keeps as much surrounding code as possible:
//
//  1. a function or call written entirely inside r that encloses lo..hi
//     (an inner callback, an `it(...)` block in a test, a nested helper),
//     when its lines are self-contained;
//  2. otherwise a window of whole lines around lo..hi, widened until its
//     brackets balance (and, for Python, until it starts at the window's
//     lowest indentation), shrinking the padding until it fits.
//
// The result replaces exactly its own lines, so Splice and verification work
// on it unchanged. ok is false when nothing self-contained fits.
func NarrowRegion(f *indexer.File, src []byte, r Region, lo, hi int, fits func(Region) bool) (Region, bool) {
	if hi < lo {
		hi = lo
	}
	if lo < r.StartLine || hi > r.EndLine {
		return Region{}, false
	}
	lines := strings.Split(string(src), "\n")
	if r.EndLine > len(lines) {
		return Region{}, false
	}
	depth := bracketDepths(lines, f != nil && f.Language == "python")
	part := func(a, b int) Region {
		return Region{StartLine: a, EndLine: b, Text: strings.Join(lines[a-1:b], "\n")}
	}

	// 1. Enclosing functions and calls, largest first.
	var best *Region
	if f != nil {
		for i := range f.Sites {
			s := &f.Sites[i]
			if s.Kind != indexer.SiteFunction && s.Kind != indexer.SiteCall {
				continue
			}
			a, b := s.Line, s.EndLine
			if a > lo || b < hi || a < r.StartLine || b > r.EndLine || (a == r.StartLine && b == r.EndLine) {
				continue
			}
			if !balanced(depth, lines, a, b, f.Language == "python") {
				continue
			}
			if best != nil && b-a <= best.EndLine-best.StartLine {
				continue
			}
			if c := part(a, b); fits(c) {
				best = &c
			}
		}
	}
	if best != nil {
		return *best, true
	}

	// 2. A balanced window around the lines, as wide as fits.
	py := f != nil && f.Language == "python"
	for _, pad := range []int{60, 40, 25, 15, 8, 3, 0} {
		a, b := max(r.StartLine, lo-pad), min(r.EndLine, hi+pad)
		a, b, ok := widen(depth, lines, a, b, r, py)
		if !ok || (a == r.StartLine && b == r.EndLine) {
			continue
		}
		if c := part(a, b); fits(c) {
			return c, true
		}
	}
	return Region{}, false
}

// bracketDepths returns, for each line, the bracket depth at its start and
// the lowest depth reached on it, so depth[i] = {start, min, end}. Strings
// and line comments are skipped; it is a heuristic, and verification still
// parses whatever is drafted.
func bracketDepths(lines []string, python bool) [][3]int {
	out := make([][3]int, len(lines))
	d := 0
	var quote byte // open string delimiter carried across lines (template literals, triple quotes approximated)
	for i, l := range lines {
		start, low := d, d
		for j := 0; j < len(l); j++ {
			c := l[j]
			if quote != 0 {
				if c == '\\' {
					j++
				} else if c == quote {
					quote = 0
				}
				continue
			}
			switch c {
			case '"', '\'', '`':
				quote = c
			case '#':
				if python {
					j = len(l)
				}
			case '/':
				if !python && j+1 < len(l) && l[j+1] == '/' {
					j = len(l)
				}
			case '(', '[', '{':
				d++
			case ')', ']', '}':
				d--
				low = min(low, d)
			}
		}
		// Only back-ticks and Python's triple quotes span lines; anything
		// else left open is an apostrophe in text, not a string.
		if quote != '`' {
			quote = 0
		}
		out[i] = [3]int{start, low, d}
	}
	return out
}

// balanced says lines a..b (1-based) close every bracket they open and never
// close one opened before them; for Python, a must sit at the lowest
// indentation of the block.
func balanced(depth [][3]int, lines []string, a, b int, python bool) bool {
	base := depth[a-1][0]
	if depth[b-1][2] != base {
		return false
	}
	for i := a - 1; i < b; i++ {
		if depth[i][1] < base {
			return false
		}
	}
	if python {
		in := indentOf(lines[a-1])
		for i := a; i < b; i++ {
			if strings.TrimSpace(lines[i]) != "" && indentOf(lines[i]) < in {
				return false
			}
		}
	}
	return true
}

// widen grows a..b inside r until it is balanced.
func widen(depth [][3]int, lines []string, a, b int, r Region, python bool) (int, int, bool) {
	for a >= r.StartLine && b <= r.EndLine {
		if strings.TrimSpace(lines[a-1]) != "" && balanced(depth, lines, a, b, python) {
			return a, b, true
		}
		base := depth[a-1][0]
		switch {
		case lowestIn(depth, a, b) < base || strings.TrimSpace(lines[a-1]) == "":
			a-- // it closes something opened above it, or starts on a blank line
		case depth[b-1][2] > base:
			b++ // it leaves something open
		default:
			a-- // Python: start at the block's lowest indentation
		}
	}
	return 0, 0, false
}

func lowestIn(depth [][3]int, a, b int) int {
	low := depth[a-1][1]
	for i := a - 1; i < b; i++ {
		low = min(low, depth[i][1])
	}
	return low
}

func indentOf(l string) int { return len(l) - len(strings.TrimLeft(l, " \t")) }
