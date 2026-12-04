// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package fixes turns a check's fix template into a verified drop-in change.
// The language fixer proposes insertions; this
// package applies them and checks the four safety guarantees it can check
// without running the project:
//
//   - no logic changes: the change only adds text (nothing removed or
//     rewritten), by construction and re-checked here;
//   - compilable: the new file parses with no new errors and every import the
//     change needs is present;
//   - drop-in: the check no longer matches the changed code;
//   - no breaking changes: every function keeps its name, parameters and
//     decorators.
//
// Running the project's own build and tests happens in CI; until then a fix
// is labeled unverified.
package fixes

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixspec"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Safety guarantees reported on every drop-in fix.
var Safety = []string{
	"only adds code: nothing is removed or rewritten",
	"the file still parses, with any imports it needs",
	"function names, parameters and decorators are unchanged",
	"the check no longer matches the changed code",
}

// Unverified explains the label every fix carries until CI runs it.
const Unverified = "unverified: your build and tests have not run with this change yet"

// Marker is appended to every line a fix adds or changes, so applied fixes
// can be traced later. It is the Python form; MarkerFor gives the
// form for any language.
func Marker(checkID string) string { return "  # " + brand.ProductName + ": " + checkID }

// MarkerFor returns the marker in the comment syntax of language: "#" for
// Python, "//" for the C-family languages (JavaScript, TypeScript, Go, Rust).
func MarkerFor(language, checkID string) string {
	switch language {
	case "javascript", "typescript", "go", "rust":
		return " // " + brand.ProductName + ": " + checkID
	}
	return Marker(checkID)
}

// Applied is a verified change.
type Applied struct {
	Fix       *finding.Fix
	NewSource []byte
}

// Generate applies c's fix template to site in src (the content of f) and
// verifies the result. A fixspec.NotApplicable error means the template does
// not fit this code; the finding keeps its written guidance.
func Generate(ctx context.Context, ev *rules.Evaluator, c *rules.Check, f *indexer.File, src []byte, site *indexer.Site) (*Applied, error) {
	if c.Remediation.Fix == nil {
		return nil, fixspec.NotApplicable{Reason: "this check has no drop-in template"}
	}
	if f.SHA256 != "" && f.SHA256 != indexer.Sum(src) {
		return nil, fixspec.NotApplicable{Reason: "the source on disk differs from the indexed version"}
	}
	lang, err := indexer.New(f.Language)
	if err != nil {
		return nil, err
	}
	defer lang.Close()
	fixer, ok := lang.(indexer.Fixer)
	if !ok {
		return nil, fixspec.NotApplicable{Reason: f.Language + " has no fixer yet"}
	}
	edits, err := fixer.FixEdits(f, src, site, c.Remediation.Fix, MarkerFor(f.Language, c.ID))
	if err != nil {
		return nil, err
	}
	if len(edits) == 0 {
		return nil, fixspec.NotApplicable{Reason: "the template produced no change"}
	}
	newSrc, err := Apply(src, edits)
	if err != nil {
		return nil, err
	}
	if err := verify(ctx, ev, c, lang, f, src, newSrc, site); err != nil {
		return nil, err
	}
	fx := &finding.Fix{Kind: finding.FixTemplate, Guidance: c.Remediation.Summary, BehaviorNote: c.Remediation.BehaviorNote,
		Safety: append([]string{}, Safety...)}
	fx.Before, fx.After = snippets(src, edits)
	fx.Patch = Diff(f.Path, src, edits)
	fx.Edits = textEdits(src, edits)
	return &Applied{Fix: fx, NewSource: newSrc}, nil
}

// Apply inserts edits (sorted by offset) into src.
func Apply(src []byte, edits []fixspec.Edit) ([]byte, error) {
	var b strings.Builder
	prev := 0
	for _, e := range edits {
		if e.Offset < prev || e.Offset > len(src) {
			return nil, fmt.Errorf("fix edits out of order")
		}
		b.Write(src[prev:e.Offset])
		b.WriteString(e.Text)
		prev = e.Offset
	}
	b.Write(src[prev:])
	return []byte(b.String()), nil
}

var errUnsafe = errors.New("unsafe fix")

// inheritFacts copies file-level facts the indexer does not compute from the
// source alone (project and third-party facts) from the original file, so a
// fix is judged against the same versions and labels as the finding.
func inheritFacts(dst, from *indexer.File) {
	// The facts the call graph adds (what a try block does through the local
	// functions it calls, whether a function is reached from a route), as a
	// scan has them: without them a rule reading them cannot be re-run on a
	// fix, and the fix could never be confirmed.
	ix := &indexer.Index{Files: []indexer.File{*dst}}
	indexer.LinkCalls(ix)
	*dst = ix.Files[0]
	if dst.Facts == nil {
		dst.Facts = map[string]any{}
	}
	for k, v := range from.Facts {
		if _, ok := dst.Facts[k]; !ok {
			dst.Facts[k] = v
		}
	}
}

func verify(ctx context.Context, ev *rules.Evaluator, c *rules.Check, lang indexer.Language, f *indexer.File, src, newSrc []byte, site *indexer.Site) error {
	if !isSubsequence(src, newSrc) {
		return fmt.Errorf("%w: the change removes or rewrites code", errUnsafe)
	}
	before, err := lang.Index(f.Path, src)
	if err != nil {
		return err
	}
	after, err := lang.Index(f.Path, newSrc)
	if err != nil {
		return fmt.Errorf("%w: the changed file cannot be indexed: %v", errUnsafe, err)
	}
	inheritFacts(&before, f)
	inheritFacts(&after, f)
	if after.ParseErrors > before.ParseErrors {
		return fmt.Errorf("%w: the changed file does not parse", errUnsafe)
	}
	if a, b := signatures(&before), signatures(&after); a != b {
		return fmt.Errorf("%w: a function signature changed", errUnsafe)
	}
	spec := c.Remediation.Fix
	imports, _ := after.Facts["imports"].([]any)
	have := map[string]bool{}
	for _, im := range imports {
		have[fmt.Sprint(im)] = true
	}
	inAsync, _ := site.Facts["in_async"].(bool)
	want := spec.Imports
	if inAsync && len(spec.AsyncImports) > 0 {
		want = spec.AsyncImports
	}
	for _, im := range want {
		mod := strings.Fields(im)[1]
		if !have[mod] {
			return fmt.Errorf("%w: import %q is missing after the change", errUnsafe, im)
		}
	}
	if n, m := matches(ctx, ev, c, &before, site.Symbol), matches(ctx, ev, c, &after, site.Symbol); m >= n {
		return fixspec.NotApplicable{Reason: "the template does not resolve this finding"}
	}
	return nil
}

func isSubsequence(a, b []byte) bool {
	i := 0
	for j := 0; j < len(b) && i < len(a); j++ {
		if a[i] == b[j] {
			i++
		}
	}
	return i == len(a)
}

func signatures(f *indexer.File) string {
	var sigs []string
	for _, s := range f.Sites {
		if s.Kind != indexer.SiteFunction {
			continue
		}
		var decs []string
		if ds, ok := s.Facts["decorators"].([]any); ok {
			for _, d := range ds {
				if m, ok := d.(map[string]any); ok {
					decs = append(decs, fmt.Sprint(m["name"], m["kwargs"]))
				}
			}
		}
		sigs = append(sigs, fmt.Sprint(s.Facts["qualname"], s.Facts["params"], s.Facts["async"], decs))
	}
	sort.Strings(sigs)
	return strings.Join(sigs, "\n")
}

// matches counts sites in symbol that c matches.
func matches(ctx context.Context, ev *rules.Evaluator, c *rules.Check, f *indexer.File, symbol string) int {
	n := 0
	for i := range f.Sites {
		s := &f.Sites[i]
		if s.Symbol != symbol || (c.Detect != nil && c.Detect.Target != "" && c.Detect.Target != s.Kind) {
			continue
		}
		if m, err := ev.Eval(ctx, c, rules.Facts{Site: s.Facts, Code: f.Facts}); err == nil && m.Matched {
			n++
		}
	}
	return n
}

// --- presentation ---

// lineOf returns the 0-based line an offset belongs to; an insertion at a
// newline belongs to the line it ends.
func lineOf(src []byte, off int) int { return strings.Count(string(src[:off]), "\n") }

func lineStarts(src []byte) []int {
	starts := []int{0}
	for i, b := range src {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

// lineTexts returns, for each original line, its text after the edits (it
// may now span several lines).
func lineTexts(src []byte, edits []fixspec.Edit) (old []string, nw []string) {
	starts := lineStarts(src)
	old = strings.Split(string(src), "\n")
	nw = make([]string, len(old))
	byLine := map[int][]fixspec.Edit{}
	for _, e := range edits {
		l := lineOf(src, e.Offset)
		byLine[l] = append(byLine[l], e)
	}
	for l := range old {
		es := byLine[l]
		if len(es) == 0 {
			nw[l] = old[l]
			continue
		}
		var b strings.Builder
		pos := 0
		for _, e := range es {
			rel := e.Offset - starts[l]
			b.WriteString(old[l][pos:rel])
			b.WriteString(e.Text)
			pos = rel
		}
		b.WriteString(old[l][pos:])
		nw[l] = b.String()
	}
	return old, nw
}

func snippets(src []byte, edits []fixspec.Edit) (string, string) {
	old, nw := lineTexts(src, edits)
	first, last := len(old), -1
	for l := range old {
		if old[l] != nw[l] {
			first, last = min(first, l), max(last, l)
		}
	}
	if last < 0 {
		return "", ""
	}
	// Show the import block separately from the code change when they are
	// far apart: the snippet is the code change, the patch has everything.
	code := []int{}
	for l := first; l <= last; l++ {
		if old[l] != nw[l] && !strings.Contains(nw[l], "import ") {
			code = append(code, l)
		}
	}
	if len(code) > 0 {
		first, last = code[0], code[len(code)-1]
	}
	return strings.Join(old[first:last+1], "\n"), strings.Join(nw[first:last+1], "\n")
}

func textEdits(src []byte, edits []fixspec.Edit) []finding.TextEdit {
	starts := lineStarts(src)
	out := make([]finding.TextEdit, len(edits))
	for i, e := range edits {
		l := lineOf(src, e.Offset)
		out[i] = finding.TextEdit{Line: l + 1, Col: e.Offset - starts[l] + 1, Text: e.Text}
	}
	return out
}

// Diff renders the change as a unified diff with three lines of context.
func Diff(path string, src []byte, edits []fixspec.Edit) string {
	old, nw := lineTexts(src, edits)
	type row struct {
		op   byte // ' ', '-', '+'
		text string
	}
	// Rows per original line, so hunks can be cut by original line.
	rows := make([][]row, len(old))
	for l := range old {
		if old[l] == nw[l] {
			rows[l] = []row{{' ', old[l]}}
			continue
		}
		parts := strings.Split(nw[l], "\n")
		switch {
		case parts[0] == old[l]: // lines added after
			rows[l] = append(rows[l], row{' ', old[l]})
			for _, p := range parts[1:] {
				rows[l] = append(rows[l], row{'+', p})
			}
		case parts[len(parts)-1] == old[l]: // lines added before
			for _, p := range parts[:len(parts)-1] {
				rows[l] = append(rows[l], row{'+', p})
			}
			rows[l] = append(rows[l], row{' ', old[l]})
		default:
			rows[l] = append(rows[l], row{'-', old[l]})
			for _, p := range parts {
				rows[l] = append(rows[l], row{'+', p})
			}
		}
	}
	changed := func(l int) bool { return old[l] != nw[l] }
	const ctx = 3
	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", path, path)
	newLine := make([]int, len(old)+1) // 1-based new line number where old line l starts
	n := 1
	for l := range old {
		newLine[l] = n
		for _, r := range rows[l] {
			if r.op != '-' {
				n++
			}
		}
	}
	newLine[len(old)] = n
	for l := 0; l < len(old); {
		if !changed(l) {
			l++
			continue
		}
		start := max(0, l-ctx)
		end := l
		for end+1 < len(old) {
			next := -1
			for k := end + 1; k < len(old) && k <= end+2*ctx+1; k++ {
				if changed(k) {
					next = k
					break
				}
			}
			if next < 0 {
				break
			}
			end = next
		}
		stop := min(len(old)-1, end+ctx)
		// A trailing empty line from a final newline is not a real line.
		if stop == len(old)-1 && old[stop] == "" && !changed(stop) {
			stop--
		}
		var body strings.Builder
		oc, nc := 0, 0
		for k := start; k <= stop; k++ {
			for _, r := range rows[k] {
				body.WriteByte(r.op)
				body.WriteString(r.text)
				body.WriteByte('\n')
				if r.op != '+' {
					oc++
				}
				if r.op != '-' {
					nc++
				}
			}
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", start+1, oc, newLine[start], nc)
		b.WriteString(body.String())
		l = stop + 1
	}
	return b.String()
}

// ErrStale says a fix's edits no longer fit the file they were made for.
var ErrStale = errors.New("the file changed since the fix was computed")

// ApplyText inserts a finding's text edits (1-based line and byte column)
// into src.
func ApplyText(src []byte, edits []finding.TextEdit) ([]byte, error) {
	starts := lineStarts(src)
	es := make([]fixspec.Edit, 0, len(edits))
	for _, e := range edits {
		if e.Line < 1 || e.Line > len(starts) {
			return nil, ErrStale
		}
		off := starts[e.Line-1] + e.Col - 1
		if off > len(src) || e.Col < 1 {
			return nil, ErrStale
		}
		es = append(es, fixspec.Edit{Offset: off, Text: e.Text})
	}
	sort.SliceStable(es, func(i, j int) bool { return es[i].Offset < es[j].Offset })
	return Apply(src, es)
}
