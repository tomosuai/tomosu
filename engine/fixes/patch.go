// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixes

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrPatchStale says a patch no longer matches the file: the lines it
// changes or the lines around them are different now.
var ErrPatchStale = errors.New("the file has changed where this fix goes; scan again for a fresh fix")

// ApplyPatch applies a unified diff (as LineDiff writes, one file) to src.
// Each hunk's old lines must be found exactly; a hunk may have moved (lines
// added or removed above it since), and the match nearest its stated line
// is used. It never applies a hunk partly.
func ApplyPatch(src []byte, patch string) ([]byte, error) {
	lines := strings.Split(string(src), "\n")
	type hunk struct {
		at       int // 0-based line the hunk claims to start at
		old, new []string
	}
	var hunks []hunk
	var cur *hunk
	for _, l := range strings.Split(strings.TrimRight(patch, "\n"), "\n") {
		switch {
		case strings.HasPrefix(l, "--- ") || strings.HasPrefix(l, "+++ "):
		case strings.HasPrefix(l, "@@"):
			at, err := hunkStart(l)
			if err != nil {
				return nil, err
			}
			hunks = append(hunks, hunk{at: at})
			cur = &hunks[len(hunks)-1]
		case cur == nil:
		case strings.HasPrefix(l, "+"):
			cur.new = append(cur.new, l[1:])
		case strings.HasPrefix(l, "-"):
			cur.old = append(cur.old, l[1:])
		case strings.HasPrefix(l, " "):
			cur.old = append(cur.old, l[1:])
			cur.new = append(cur.new, l[1:])
		case l == "":
			cur.old = append(cur.old, "")
			cur.new = append(cur.new, "")
		case strings.HasPrefix(l, `\`):
			// "\ No newline at end of file"
		default:
			return nil, fmt.Errorf("not a unified diff line: %q", l)
		}
	}
	if len(hunks) == 0 {
		return nil, errors.New("the fix has no change to apply")
	}
	shift := 0
	for _, h := range hunks {
		pos := find(lines, h.old, h.at+shift)
		if pos < 0 {
			return nil, ErrPatchStale
		}
		out := append([]string{}, lines[:pos]...)
		out = append(out, h.new...)
		out = append(out, lines[pos+len(h.old):]...)
		shift += pos - (h.at + shift) + len(h.new) - len(h.old)
		lines = out
	}
	return []byte(strings.Join(lines, "\n")), nil
}

// hunkStart reads the old start line from "@@ -12,7 +12,9 @@".
func hunkStart(l string) (int, error) {
	f := strings.Fields(l)
	if len(f) < 3 || !strings.HasPrefix(f[1], "-") {
		return 0, fmt.Errorf("bad hunk header %q", l)
	}
	n, err := strconv.Atoi(strings.SplitN(f[1][1:], ",", 2)[0])
	if err != nil {
		return 0, fmt.Errorf("bad hunk header %q", l)
	}
	return max(0, n-1), nil
}

// find returns where block occurs in lines, nearest to want, or -1.
func find(lines, block []string, want int) int {
	best, bestDist := -1, 0
	for i := 0; i+len(block) <= len(lines); i++ {
		match := true
		for j := range block {
			if lines[i+j] != block[j] {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		d := i - want
		if d < 0 {
			d = -d
		}
		if best < 0 || d < bestDist {
			best, bestDist = i, d
		}
	}
	return best
}
