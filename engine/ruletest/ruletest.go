// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package ruletest runs a check against its positive and negative examples.
//
// Layout for a check under development:
//
//	<dir>/check.yaml              one or more checks in the full format
//	<dir>/tests/positive/*         source the check MUST flag
//	<dir>/tests/negative/*         source the check must NOT flag
//	<dir>/tests/{positive,negative}/*.json   raw facts, for runtime signals
//	<dir>/tests/fixes/*.<ext>      source the fix template applies to (any source
//	                               extension); the result must equal
//	                               <name>.<ext>.fixed (no .fixed file: the
//	                               template must refuse to change the code)
//
// An example is indexed by the language registered for its extension, so a
// check that applies to several languages carries one example per language.
//
// Source examples mark every line the check must flag with a trailing
// "expect-finding" comment, in that language's comment syntax ("# " for
// Python, "// " for JavaScript). A positive example passes only if the check
// flags exactly the marked lines; a negative example passes only if it flags
// nothing. A first-line comment "check: <id>" picks the check when
// check.yaml holds several. JSON examples are rules.Facts objects, optionally
// with "check": "<id>".
package ruletest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/fixes"
	"github.com/tomosuai/tomosu/engine/fixspec"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/premerge"
	"github.com/tomosuai/tomosu/engine/rules"
)

// ExpectMarker marks a line a source example must have flagged. It is matched
// without its comment prefix, so "# expect-finding" and "// expect-finding"
// both count.
const ExpectMarker = "expect-finding"

// checkDirective reads a leading "check: <id>" comment, whatever the comment
// syntax, and returns the id it names.
func checkDirective(firstLine string) (string, bool) {
	l := strings.TrimSpace(firstLine)
	for _, prefix := range []string{"#", "//", "/*", "--"} {
		l = strings.TrimSpace(strings.TrimPrefix(l, prefix))
	}
	l = strings.TrimSuffix(strings.TrimSpace(l), "*/")
	id, ok := strings.CutPrefix(strings.TrimSpace(l), "check:")
	if !ok {
		return "", false
	}
	return strings.TrimSpace(id), true
}

// runSource indexes one source example and compares flagged lines with the
// lines marked ExpectMarker.
func runSource(ctx context.Context, ev *rules.Evaluator, set *rules.Set, def *rules.Check, dir, file, rel string, want bool) Result {
	r := Result{Dir: dir, File: filepath.Join("tests", rel), Want: want}
	src, err := os.ReadFile(file)
	if err != nil {
		r.Err = err
		return r
	}
	lines := strings.Split(string(src), "\n")
	c := def
	if len(lines) > 0 {
		if id, ok := checkDirective(lines[0]); ok {
			if c = set.Checks[id]; c == nil {
				r.Err = fmt.Errorf("unknown check %q", id)
				return r
			}
		}
	}
	r.CheckID = c.ID
	expected := map[int]bool{}
	for i, l := range lines {
		if strings.Contains(l, ExpectMarker) {
			expected[i+1] = true
		}
	}
	lang, ok := indexer.ForExtension(filepath.Ext(file))
	if !ok {
		r.Err = fmt.Errorf("no indexer for %q", filepath.Ext(file))
		return r
	}
	ix, err := indexer.New(lang)
	if err != nil {
		r.Err = err
		return r
	}
	defer ix.Close()
	// Indexed under the path the example declares, so "positive/app/api/x/
	// route.ts" is seen as "app/api/x/route.ts": the framework conventions a
	// check reads live in the path.
	indexPath := filepath.ToSlash(rel)
	if i := strings.Index(indexPath, "/"); i >= 0 {
		indexPath = indexPath[i+1:]
	}
	f, err := ix.Index(indexPath, src)
	if err != nil {
		r.Err = err
		return r
	}
	// Examples are judged as if the check were active.
	probe := *c
	probe.Status = rules.StatusActive
	one := &indexer.Index{Files: []indexer.File{f}}
	indexer.LinkCalls(one)
	res, err := premerge.Evaluate(ctx, ev, []*rules.Check{&probe}, one, premerge.Options{IncludeTests: true})
	if err != nil {
		r.Err = err
		return r
	}
	got := map[int]bool{}
	for _, fd := range res.Findings {
		got[fd.Location.StartLine] = true
	}
	for id, n := range res.Stats.CheckErrors {
		r.Err = fmt.Errorf("check %s failed to evaluate %d times", id, n)
		return r
	}
	r.Got = len(got) > 0
	// A rule that fires has, by definition, something it checks: if its
	// detect.applies says otherwise, the rule would drop out of a score
	// exactly when it failed.
	if r.Got && strings.TrimSpace(probe.Detect.Applies) != "" {
		if ap := premerge.Applicability(ctx, ev, []*rules.Check{&probe}, one, premerge.Options{IncludeTests: true}); !ap[c.ID] {
			r.Err = fmt.Errorf("%s fired on this example, but its detect.applies says the code has nothing it checks", c.ID)
			return r
		}
	}
	if want && len(expected) == 0 {
		r.Err = fmt.Errorf("positive example marks no line with %q", ExpectMarker)
		return r
	}
	if !want && len(expected) > 0 {
		r.Err = fmt.Errorf("negative example must not mark lines with %q", ExpectMarker)
		return r
	}
	var missing, extra []int
	for l := range expected {
		if !got[l] {
			missing = append(missing, l)
		}
	}
	for l := range got {
		if !expected[l] {
			extra = append(extra, l)
		}
	}
	sort.Ints(missing)
	sort.Ints(extra)
	if len(missing) > 0 || len(extra) > 0 {
		r.Err = fmt.Errorf("flagged lines differ: missed %v, unexpected %v", missing, extra)
	}
	return r
}

// runFix checks a fix example: tests/fixes/x.py (or any source extension)
// must be flagged by the check, and its drop-in fix must produce exactly
// tests/fixes/x.py.fixed. Without a .fixed file the template must refuse to
// change the code.
func runFix(ctx context.Context, ev *rules.Evaluator, set *rules.Set, def *rules.Check, dir, file string) Result {
	r := Result{Dir: dir, File: filepath.Join("tests", "fixes", filepath.Base(file)), Want: true}
	src, err := os.ReadFile(file)
	if err != nil {
		r.Err = err
		return r
	}
	c := def
	if id, ok := checkDirective(strings.SplitN(string(src), "\n", 2)[0]); ok {
		if c = set.Checks[id]; c == nil {
			r.Err = fmt.Errorf("unknown check %q", id)
			return r
		}
	}
	r.CheckID = c.ID
	lang, ok := indexer.ForExtension(filepath.Ext(file))
	if !ok {
		r.Err = fmt.Errorf("no indexer for %q", filepath.Ext(file))
		return r
	}
	ix, err := indexer.New(lang)
	if err != nil {
		r.Err = err
		return r
	}
	f, err := ix.Index(filepath.Base(file), src)
	ix.Close()
	if err != nil {
		r.Err = err
		return r
	}
	// Linked like a source example, so cross-function facts (try_effects,
	// target_effects, in_route_path) are there for the check to read.
	one := &indexer.Index{Files: []indexer.File{f}}
	indexer.LinkCalls(one)
	f = one.Files[0]
	var site *indexer.Site
	for i := range f.Sites {
		s := &f.Sites[i]
		if c.Detect == nil || (c.Detect.Target != "" && c.Detect.Target != s.Kind) {
			continue
		}
		if m, err := ev.Eval(ctx, c, rules.Facts{Site: s.Facts, Code: f.Facts}); err == nil && m.Matched {
			site = s
			break
		}
	}
	if site == nil {
		r.Err = errors.New("the check does not flag this fix example")
		return r
	}
	want, wantErr := os.ReadFile(file + ".fixed")
	a, err := fixes.Generate(ctx, ev, c, &f, src, site)
	switch {
	case wantErr != nil && err == nil:
		r.Err = fmt.Errorf("expected no drop-in fix (there is no %s.fixed), but got:\n%s", filepath.Base(file), a.Fix.Patch)
	case wantErr != nil:
		var na fixspec.NotApplicable
		if !errors.As(err, &na) {
			r.Err = fmt.Errorf("expected the template to refuse, got error: %v", err)
		}
	case err != nil:
		r.Err = fmt.Errorf("no fix produced: %v", err)
	case string(a.NewSource) != string(want):
		r.Err = fmt.Errorf("fixed source differs from %s.fixed; got:\n%s", filepath.Base(file), a.NewSource)
	}
	r.Got = r.Err == nil
	return r
}

// Case is one example.
type Case struct {
	rules.Facts
	Check string `json:"check,omitempty"`
}

// Result is the outcome of one example.
type Result struct {
	Dir, File, CheckID string
	Want, Got          bool
	Err                error
}

// OK reports whether the example passed.
func (r Result) OK() bool { return r.Err == nil && r.Want == r.Got }

func (r Result) String() string {
	status := "PASS"
	if !r.OK() {
		status = "FAIL"
	}
	msg := fmt.Sprintf("%s %s %s", status, r.CheckID, filepath.Join(r.Dir, r.File))
	switch {
	case r.Err != nil:
		msg += ": " + r.Err.Error()
	case !r.OK() && r.Want:
		msg += ": expected a match, got none"
	case !r.OK():
		msg += ": expected no match, but the check fired"
	}
	return msg
}

// Discover returns every directory under roots that contains a tests/ folder.
func Discover(roots ...string) ([]string, error) {
	var dirs []string
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == "tests" {
				dirs = append(dirs, filepath.Dir(p))
				return filepath.SkipDir
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(dirs)
	return dirs, nil
}

// Run tests every check directory. Requirements enforced for each implemented check:
// it compiles within limits and has at least one positive and one negative example.
func Run(ctx context.Context, ev *rules.Evaluator, dirs ...string) ([]Result, error) {
	var out []Result
	for _, dir := range dirs {
		set, err := rules.LoadPaths(filepath.Join(dir, "check.yaml"))
		if err != nil {
			return nil, err
		}
		checks := set.Sorted()
		if len(checks) == 0 {
			return nil, fmt.Errorf("%s: check.yaml has no checks", dir)
		}
		counts := map[string][2]int{}
		for _, want := range []bool{true, false} {
			sub := "negative"
			if want {
				sub = "positive"
			}
			srcs, err := sourceExamples(filepath.Join(dir, "tests", sub))
			if err != nil {
				return nil, err
			}
			for _, f := range srcs {
				rel, relErr := filepath.Rel(filepath.Join(dir, "tests"), f)
				if relErr != nil {
					rel = filepath.Base(f)
				}
				r := runSource(ctx, ev, set, checks[0], dir, f, rel, want)
				out = append(out, r)
				if r.CheckID != "" {
					n := counts[r.CheckID]
					if want {
						n[0]++
					} else {
						n[1]++
					}
					counts[r.CheckID] = n
				}
			}
			files, _ := filepath.Glob(filepath.Join(dir, "tests", sub, "*.json"))
			sort.Strings(files)
			for _, f := range files {
				r := Result{Dir: dir, File: filepath.Join("tests", sub, filepath.Base(f)), Want: want}
				var tc Case
				b, err := os.ReadFile(f)
				if err == nil {
					dec := json.NewDecoder(strings.NewReader(string(b)))
					dec.DisallowUnknownFields()
					err = dec.Decode(&tc)
				}
				c := checks[0]
				if tc.Check != "" {
					c = set.Checks[tc.Check]
					if c == nil {
						err = fmt.Errorf("unknown check %q", tc.Check)
					}
				}
				if err != nil {
					r.Err = err
					out = append(out, r)
					continue
				}
				r.CheckID = c.ID
				m, err := ev.Eval(ctx, c, tc.Facts)
				r.Got, r.Err = m.Matched, err
				out = append(out, r)
				n := counts[c.ID]
				if want {
					n[0]++
				} else {
					n[1]++
				}
				counts[c.ID] = n
			}
		}
		fixSrcs, err := fixExamples(filepath.Join(dir, "tests", "fixes"))
		if err != nil {
			return nil, err
		}
		fixCount := map[string]int{}
		for _, f := range fixSrcs {
			r := runFix(ctx, ev, set, checks[0], dir, f)
			out = append(out, r)
			fixCount[r.CheckID]++
		}
		for _, c := range checks {
			if !c.Implemented() {
				continue
			}
			if c.Remediation.Fix != nil && fixCount[c.ID] == 0 {
				out = append(out, Result{Dir: dir, File: "tests/fixes/", CheckID: c.ID, Want: true,
					Err: errors.New("a check with a fix template needs at least one example in tests/fixes")})
			}
			if err := ev.Compile(c); err != nil {
				out = append(out, Result{Dir: dir, File: "check.yaml", CheckID: c.ID, Want: true, Err: err})
				continue
			}
			n := counts[c.ID]
			if n[0] == 0 || n[1] == 0 {
				out = append(out, Result{Dir: dir, File: "tests/", CheckID: c.ID, Want: true,
					Err: errors.New("every check needs at least one positive and one negative example")})
			}
		}
	}
	return out, nil
}

// SourceExtensions are the example file extensions Run looks for, in addition
// to the JSON fact files. Each must have a registered language indexer.
var SourceExtensions = []string{".py", ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".mts", ".cts", ".go", ".rs", ".sql"}

// fixExamples returns the fix examples directly in root: every file with a
// source extension (the .fixed files that hold expected results are not).
func fixExamples(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		for _, ext := range SourceExtensions {
			if strings.EqualFold(filepath.Ext(e.Name()), ext) {
				out = append(out, filepath.Join(root, e.Name()))
				break
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// sourceExamples returns every source example under root, including ones in
// subdirectories: an example may place itself at the path its framework
// requires, such as positive/app/api/orders/route.ts.
func sourceExamples(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		for _, ext := range SourceExtensions {
			if strings.EqualFold(filepath.Ext(p), ext) {
				out = append(out, p)
				return nil
			}
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}
