// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixes

// AI-drafted fixes: the customer's own model proposes a new
// version of the enclosing function. A draft never skips verification: it
// must parse, keep every function signature and resolve the finding. A draft
// that also rewrites existing lines is shown as a proposal that states so.
// Drafts are always labeled AI-drafted and unverified, and are never applied
// without an explicit Accept.

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/tomosuai/tomosu/engine/fixspec"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Region is the part of a file a draft replaces: whole lines, 1-based.
type Region struct {
	StartLine, EndLine int
	Text               string
}

// FunctionRegion returns the lines of the function enclosing site, including
// decorators or attributes written on the lines just above it.
func FunctionRegion(f *indexer.File, src []byte, site *indexer.Site) (Region, bool) {
	var best *indexer.Site
	for i := range f.Sites {
		s := &f.Sites[i]
		if s.Kind != indexer.SiteFunction || s.Line > site.Line || s.EndLine < site.Line {
			continue
		}
		if best == nil || s.EndLine-s.Line < best.EndLine-best.Line {
			best = s
		}
	}
	if best == nil {
		return Region{}, false
	}
	lines := strings.Split(string(src), "\n")
	start, end := best.Line, best.EndLine
	if end > len(lines) {
		return Region{}, false
	}
	for start > 1 {
		prev := strings.TrimSpace(lines[start-2])
		if strings.HasPrefix(prev, "@") || strings.HasPrefix(prev, "#[") {
			start--
			continue
		}
		break
	}
	return Region{StartLine: start, EndLine: end, Text: strings.Join(lines[start-1:end], "\n")}, true
}

var importLine = regexp.MustCompile(`^\s*(import\b|from\s+\S+\s+import\b|use\s|extern crate\s|(const|let|var)\s+.*=\s*require\()`)

// ImportLines returns the file's import statements (Go import blocks whole).
func ImportLines(src []byte) string {
	var out []string
	inBlock := false
	for _, l := range strings.Split(string(src), "\n") {
		t := strings.TrimSpace(l)
		switch {
		case inBlock:
			out = append(out, l)
			if t == ")" {
				inBlock = false
			}
		case t == "import (":
			out = append(out, l)
			inBlock = true
		case importLine.MatchString(l):
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// Splice replaces region in src with draft, re-indenting a draft the model
// returned without the original indentation.
func Splice(src []byte, r Region, draft string) []byte {
	lines := strings.Split(string(src), "\n")
	orig := lines[r.StartLine-1]
	origIndent := orig[:len(orig)-len(strings.TrimLeft(orig, " \t"))]
	dl := strings.Split(strings.TrimRight(draft, "\n"), "\n")
	first := ""
	for _, l := range dl {
		if strings.TrimSpace(l) != "" {
			first = l
			break
		}
	}
	if origIndent != "" && !strings.HasPrefix(first, origIndent) {
		for i, l := range dl {
			if strings.TrimSpace(l) != "" {
				dl[i] = origIndent + l
			}
		}
	}
	out := append([]string{}, lines[:r.StartLine-1]...)
	out = append(out, dl...)
	out = append(out, lines[r.EndLine:]...)
	return []byte(strings.Join(out, "\n"))
}

// DraftCheck is what verification found about a draft.
type DraftCheck struct {
	// AddsOnly is true when the draft only adds code; otherwise it is a
	// proposal that rewrites existing lines and must say so.
	AddsOnly bool
	// Safety lists what was checked.
	Safety []string
}

// CheckDraft verifies a draft the same way template fixes are verified,
// except that rewriting existing lines is allowed (and reported). c may be
// nil for a finding a model raised: then the resolution check is skipped.
func CheckDraft(ctx context.Context, ev *rules.Evaluator, c *rules.Check, f *indexer.File, src, newSrc []byte, site *indexer.Site) (*DraftCheck, error) {
	lang, err := indexer.New(f.Language)
	if err != nil {
		return nil, err
	}
	defer lang.Close()
	before, err := lang.Index(f.Path, src)
	if err != nil {
		return nil, err
	}
	after, err := lang.Index(f.Path, newSrc)
	if err != nil {
		return nil, fmt.Errorf("%w: the drafted file cannot be indexed: %v", errUnsafe, err)
	}
	inheritFacts(&before, f)
	inheritFacts(&after, f)
	if after.ParseErrors > before.ParseErrors {
		return nil, fmt.Errorf("%w: the drafted file does not parse", errUnsafe)
	}
	if a, b := signatures(&before), signatures(&after); a != b {
		return nil, fmt.Errorf("%w: the draft changes a function signature", errUnsafe)
	}
	// A model's change can be steered by what it read (the code, a rule's
	// text) or simply be wrong: refuse one that adds a dangerous construct
	// (review R3, C8). It still needs a person's review and merge.
	if ds := fixspec.NewDangers(string(src), string(newSrc)); len(ds) > 0 {
		return nil, fmt.Errorf("%w: the draft %s", errUnsafe, strings.Join(ds, " and "))
	}
	resolved := "the check no longer matches the changed code"
	if c == nil {
		// An AI-suggested finding has no rule to re-run; the draft must still
		// parse and keep every signature, and is labeled accordingly.
		resolved = "no rule raised this finding, so resolution was judged by the agent only"
	} else if n, m := matches(ctx, ev, c, &before, site.Symbol), matches(ctx, ev, c, &after, site.Symbol); m >= n {
		return nil, fmt.Errorf("%w: the draft does not resolve the finding", errUnsafe)
	}
	dc := &DraftCheck{AddsOnly: isSubsequence(src, newSrc), Safety: []string{
		"the file still parses",
		"function names, parameters and decorators are unchanged",
		resolved,
	}}
	if dc.AddsOnly {
		dc.Safety = append([]string{"only adds code: nothing is removed or rewritten"}, dc.Safety...)
	}
	return dc, nil
}

// LineDiff renders a unified diff between two versions of a file with three
// lines of context. It handles replaced lines, unlike Diff.
func LineDiff(path string, a, b []byte) string {
	x, y := strings.Split(string(a), "\n"), strings.Split(string(b), "\n")
	// Trim the common head and tail, then diff the middle by LCS.
	pre := 0
	for pre < len(x) && pre < len(y) && x[pre] == y[pre] {
		pre++
	}
	suf := 0
	for suf < len(x)-pre && suf < len(y)-pre && x[len(x)-1-suf] == y[len(y)-1-suf] {
		suf++
	}
	mx, my := x[pre:len(x)-suf], y[pre:len(y)-suf]
	type op struct {
		k    byte
		text string
	}
	var ops []op
	if len(mx)*len(my) > 4_000_000 {
		for _, l := range mx {
			ops = append(ops, op{'-', l})
		}
		for _, l := range my {
			ops = append(ops, op{'+', l})
		}
	} else {
		lcs := make([][]int, len(mx)+1)
		for i := range lcs {
			lcs[i] = make([]int, len(my)+1)
		}
		for i := len(mx) - 1; i >= 0; i-- {
			for j := len(my) - 1; j >= 0; j-- {
				if mx[i] == my[j] {
					lcs[i][j] = lcs[i+1][j+1] + 1
				} else {
					lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(mx) || j < len(my) {
			switch {
			case i < len(mx) && j < len(my) && mx[i] == my[j]:
				ops = append(ops, op{' ', mx[i]})
				i, j = i+1, j+1
			case j < len(my) && (i == len(mx) || lcs[i][j+1] >= lcs[i+1][j]):
				ops = append(ops, op{'+', my[j]})
				j++
			default:
				ops = append(ops, op{'-', mx[i]})
				i++
			}
		}
	}
	if len(ops) == 0 {
		return ""
	}
	const ctx = 3
	head := max(0, pre-ctx)
	tailEnd := min(len(x), len(x)-suf+ctx)
	var body strings.Builder
	oc, nc := 0, 0
	for _, l := range x[head:pre] {
		body.WriteString(" " + l + "\n")
		oc, nc = oc+1, nc+1
	}
	for _, o := range ops {
		body.WriteString(string(o.k) + o.text + "\n")
		if o.k != '+' {
			oc++
		}
		if o.k != '-' {
			nc++
		}
	}
	for _, l := range x[len(x)-suf : tailEnd] {
		body.WriteString(" " + l + "\n")
		oc, nc = oc+1, nc+1
	}
	return fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ -%d,%d +%d,%d @@\n%s", path, path, head+1, oc, head+1, nc, body.String())
}
