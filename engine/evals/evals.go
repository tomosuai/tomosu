// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package evals measures the rules as a whole, beyond each rule's own
// examples (which `rules test` checks):
//
//   - Cross-rule precision: every clean (negative) example is scanned with
//     every rule of its language. A rule that fires on another rule's clean
//     code is a false positive no single rule's tests would see.
//   - Fixes: every drop-in fix a rule writes for its positive examples is
//     applied; the result must still parse (and compile where a compiler is
//     at hand) and the finding must be gone on a rescan.
//   - Runtime examples: every fact a runtime signal's example gives must be
//     one the context graph really gives that target, so an example cannot
//     pass on data production never has.
//   - Corpus noise: every rule runs on pinned open-source repositories;
//     findings per thousand lines show noisy rules, a snapshot shows what any
//     change adds or removes, and hand labels give real precision.
//
// Every check is judged as if it were active, whatever its status, so a rule
// in shadow is measured before anyone sees it.
package evals

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixes"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/premerge"
	"github.com/tomosuai/tomosu/engine/rules"
	"github.com/tomosuai/tomosu/engine/ruletest"
)

// AllowMarker in a clean example names another rule that may fire on that
// line, because the line really has that other problem: `allow-finding: <id>`.
const AllowMarker = "allow-finding:"

var allowRe = regexp.MustCompile(`allow-finding:\s*([A-Za-z0-9_.\-]+)`)

// CrossHit is a finding by one rule on another rule's clean example.
type CrossHit struct {
	Rule    string `json:"rule"`
	Example string `json:"example"`
	Line    int    `json:"line"`
	Code    string `json:"code"`
}

// FixResult is the outcome of applying one drop-in fix.
type FixResult struct {
	Rule    string `json:"rule"`
	Example string `json:"example"`
	Line    int    `json:"line"`
	// Problem is empty when the fix applied, parsed, compiled and removed
	// the finding.
	Problem string `json:"problem,omitempty"`
}

// RuntimeExampleProblem is a runtime example giving a fact the graph never
// gives.
type RuntimeExampleProblem struct {
	Rule    string `json:"rule"`
	Example string `json:"example"`
	Fact    string `json:"fact"`
}

// Report is the outcome of a run.
type Report struct {
	Rules           int                     `json:"rules"`
	CleanExamples   int                     `json:"clean_examples"`
	Cross           []CrossHit              `json:"cross_rule_false_positives"`
	Fixes           []FixResult             `json:"fixes"`
	RuntimeExamples []RuntimeExampleProblem `json:"runtime_example_problems"`
}

// FixFailures lists the fixes that did not pass.
func (r *Report) FixFailures() []FixResult {
	var out []FixResult
	for _, f := range r.Fixes {
		if f.Problem != "" {
			out = append(out, f)
		}
	}
	return out
}

// Failed reports whether any gate failed.
func (r *Report) Failed() bool {
	return len(r.Cross) > 0 || len(r.FixFailures()) > 0 || len(r.RuntimeExamples) > 0
}

// LoadAll loads the catalogue and every rule folder under root.
func LoadAll(root string) (*rules.Set, []string, error) {
	dirs, err := ruletest.Discover(root)
	if err != nil {
		return nil, nil, err
	}
	paths, err := filepath.Glob(filepath.Join(root, "v1", "*.yaml"))
	if err != nil {
		return nil, nil, err
	}
	for _, d := range dirs {
		paths = append(paths, filepath.Join(d, "check.yaml"))
	}
	set, err := rules.LoadPaths(paths...)
	return set, dirs, err
}

// active returns copies of the implemented pre-merge checks for a language,
// judged as active.
func active(set *rules.Set, lang string) []*rules.Check {
	var out []*rules.Check
	for _, c := range set.Sorted() {
		if c.Kind != rules.KindPreMerge || !c.Implemented() || c.Status == rules.StatusRetired || c.Status == rules.StatusDeferred {
			continue
		}
		if !inScope(c, lang) {
			continue
		}
		p := *c
		p.Status = rules.StatusActive
		out = append(out, &p)
	}
	return out
}

func inScope(c *rules.Check, lang string) bool {
	if len(c.Scope.Languages) == 0 {
		return true
	}
	for _, l := range c.Scope.Languages {
		if l == lang {
			return true
		}
	}
	return false
}

// indexPath is the path an example is indexed under (after tests/<kind>/).
func indexPath(dir, file string) string {
	rel, err := filepath.Rel(filepath.Join(dir, "tests"), file)
	if err != nil {
		return filepath.Base(file)
	}
	rel = filepath.ToSlash(rel)
	if i := strings.Index(rel, "/"); i >= 0 {
		rel = rel[i+1:]
	}
	return rel
}

// scanOne indexes src under path in a temporary source root and evaluates
// checks on it, with drop-in fixes.
func scanOne(ctx context.Context, ev *rules.Evaluator, checks []*rules.Check, path string, src []byte) (*premerge.Result, *indexer.File, error) {
	lang, ok := indexer.ForExtension(filepath.Ext(path))
	if !ok {
		return nil, nil, fmt.Errorf("no indexer for %s", path)
	}
	ix, err := indexer.New(lang)
	if err != nil {
		return nil, nil, err
	}
	defer ix.Close()
	f, err := ix.Index(path, src)
	if err != nil {
		return nil, nil, err
	}
	tmp, err := os.MkdirTemp("", "tomosu-eval-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(tmp)
	full := filepath.Join(tmp, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return nil, nil, err
	}
	if err := os.WriteFile(full, src, 0o644); err != nil {
		return nil, nil, err
	}
	idx := &indexer.Index{Files: []indexer.File{f}}
	indexer.LinkCalls(idx)
	res, err := premerge.Evaluate(ctx, ev, checks, idx, premerge.Options{IncludeTests: true, SourceRoot: tmp})
	return res, &idx.Files[0], err
}

func sources(root string) ([]string, error) {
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
		for _, e := range ruletest.SourceExtensions {
			if strings.EqualFold(filepath.Ext(p), e) {
				out = append(out, p)
			}
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

func lineAt(src []byte, n int) string {
	lines := strings.Split(string(src), "\n")
	if n < 1 || n > len(lines) {
		return ""
	}
	s := strings.TrimSpace(lines[n-1])
	if len(s) > 120 {
		s = s[:117] + "..."
	}
	return s
}

// Run evaluates the rules in root: cross-rule precision, fixes and runtime
// examples. The corpus is run separately (RunCorpus).
func Run(ctx context.Context, ev *rules.Evaluator, root string) (*Report, error) {
	set, dirs, err := LoadAll(root)
	if err != nil {
		return nil, err
	}
	rep := &Report{Rules: len(dirs)}
	byLang := map[string][]*rules.Check{}
	for _, dir := range dirs {
		own, err := rules.LoadPaths(filepath.Join(dir, "check.yaml"))
		if err != nil {
			return nil, err
		}
		for _, c := range own.Sorted() {
			c = set.Checks[c.ID]
			if c == nil || !c.Implemented() {
				continue
			}
			if c.Kind == rules.KindRuntime {
				rep.RuntimeExamples = append(rep.RuntimeExamples, runtimeExamples(c, dir)...)
				continue
			}
			// Clean examples, scanned with every rule of their language.
			negs, err := sources(filepath.Join(dir, "tests", "negative"))
			if err != nil {
				return nil, err
			}
			for _, file := range negs {
				lang, ok := indexer.ForExtension(filepath.Ext(file))
				if !ok {
					continue
				}
				if byLang[lang] == nil {
					byLang[lang] = active(set, lang)
				}
				src, err := os.ReadFile(file)
				if err != nil {
					return nil, err
				}
				rep.CleanExamples++
				allowed := map[string]bool{}
				for _, m := range allowRe.FindAllStringSubmatch(string(src), -1) {
					allowed[m[1]] = true
				}
				res, _, err := scanOne(ctx, ev, byLang[lang], indexPath(dir, file), src)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", file, err)
				}
				for _, fd := range res.Findings {
					// The rule's own clean examples are judged by rules test.
					if fd.CheckID == c.ID || allowed[fd.CheckID] {
						continue
					}
					rel, _ := filepath.Rel(root, file)
					rep.Cross = append(rep.Cross, CrossHit{Rule: fd.CheckID, Example: filepath.ToSlash(rel),
						Line: fd.Location.StartLine, Code: lineAt(src, fd.Location.StartLine)})
				}
			}
			// Drop-in fixes on the rule's own positive examples.
			if c.Remediation.Fix == nil {
				continue
			}
			poss, err := sources(filepath.Join(dir, "tests", "positive"))
			if err != nil {
				return nil, err
			}
			for _, file := range poss {
				rs, err := fixExample(ctx, ev, c, root, dir, file)
				if err != nil {
					return nil, err
				}
				rep.Fixes = append(rep.Fixes, rs...)
			}
		}
	}
	sort.Slice(rep.Cross, func(i, j int) bool {
		if rep.Cross[i].Rule != rep.Cross[j].Rule {
			return rep.Cross[i].Rule < rep.Cross[j].Rule
		}
		return rep.Cross[i].Example < rep.Cross[j].Example
	})
	return rep, nil
}

// fixExample applies each drop-in fix the rule writes for one positive
// example, one at a time, and checks the result.
func fixExample(ctx context.Context, ev *rules.Evaluator, c *rules.Check, root, dir, file string) ([]FixResult, error) {
	src, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	probe := *c
	probe.Status = rules.StatusActive
	checks := []*rules.Check{&probe}
	path := indexPath(dir, file)
	res, f, err := scanOne(ctx, ev, checks, path, src)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	before := len(res.Findings)
	rel, _ := filepath.Rel(root, file)
	var out []FixResult
	for _, fd := range res.Findings {
		if fd.Fix == nil || len(fd.Fix.Edits) == 0 {
			continue
		}
		r := FixResult{Rule: c.ID, Example: filepath.ToSlash(rel), Line: fd.Location.StartLine}
		r.Problem = checkFix(ctx, ev, checks, path, src, f, fd, before)
		out = append(out, r)
	}
	return out, nil
}

func checkFix(ctx context.Context, ev *rules.Evaluator, checks []*rules.Check, path string, src []byte, f *indexer.File, fd finding.Finding, before int) string {
	fixed, err := fixes.ApplyText(src, fd.Fix.Edits)
	if err != nil {
		return "does not apply: " + err.Error()
	}
	res, nf, err := scanOne(ctx, ev, checks, path, fixed)
	if err != nil {
		return "fixed code cannot be scanned: " + err.Error()
	}
	if nf.ParseErrors > f.ParseErrors {
		return fmt.Sprintf("fixed code has %d parse error(s), the original %d", nf.ParseErrors, f.ParseErrors)
	}
	if msg := compiles(path, fixed); msg != "" {
		return "fixed code does not compile: " + msg
	}
	if len(res.Findings) >= before {
		return "the finding is still there after the fix"
	}
	return ""
}

// compiles runs the language's own syntax check where one is at hand
// (python3, node, gofmt); without one, the indexer's parse is the check.
func compiles(path string, src []byte) string {
	tmp, err := os.MkdirTemp("", "tomosu-compile-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(tmp)
	base := filepath.Base(path)
	ext := strings.ToLower(filepath.Ext(path))
	var tool string
	switch ext {
	case ".py":
		tool = "python3"
	case ".js", ".mjs", ".cjs":
		tool = "node"
	case ".go":
		tool = "gofmt"
	default:
		return ""
	}
	if _, err := exec.LookPath(tool); err != nil {
		return ""
	}
	check := func(name string, args ...string) string {
		file := filepath.Join(tmp, name)
		if err := os.WriteFile(file, src, 0o644); err != nil {
			return ""
		}
		var stderr bytes.Buffer
		x := exec.Command(tool, append(args, file)...)
		x.Stderr = &stderr
		if x.Run() == nil {
			return ""
		}
		msg := strings.TrimSpace(strings.ReplaceAll(stderr.String(), file, base))
		if i := strings.Index(msg, "\n"); i > 0 && len(msg) > 300 {
			msg = msg[:i]
		}
		if msg == "" {
			msg = tool + " found a syntax error"
		}
		return msg
	}
	switch ext {
	case ".py":
		return check(base, "-m", "py_compile")
	case ".go":
		return check(base, "-e", "-l")
	case ".js":
		// A .js file is CommonJS or an ES module, and nothing outside the
		// file says which (the examples have no package.json). Node before
		// 20.19 checks every .js as CommonJS, so modules fail; 20.19 and
		// later guess, and pass a module with a syntax error. Naming the
		// file .cjs, then .mjs, gives the same strict check on every Node
		// version; the code compiles if it parses as either.
		stem := strings.TrimSuffix(base, filepath.Ext(base))
		cjs := check(stem+".cjs", "--check")
		if cjs == "" {
			return ""
		}
		esm := check(stem+".mjs", "--check")
		if esm == "" {
			return ""
		}
		if looksLikeModule(cjs) {
			return esm
		}
		return cjs
	default: // .mjs and .cjs say which they are
		return check(base, "--check")
	}
}

// looksLikeModule reports whether node's CommonJS error is about ES module
// syntax, so the module check's error is the one worth showing.
func looksLikeModule(msg string) bool {
	for _, s := range []string{"outside a module", "ES module", "Unexpected token 'export'", "import.meta"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// runtimeExamples checks that a runtime signal's examples give only facts
// the graph gives its target.
func runtimeExamples(c *rules.Check, dir string) []RuntimeExampleProblem {
	have := map[string]bool{}
	for _, k := range graph.RuntimeFacts[c.Detect.Target] {
		have[k] = true
	}
	code := map[string]bool{}
	for _, k := range graph.RuntimeCodeFacts {
		code[k] = true
	}
	var out []RuntimeExampleProblem
	files, _ := filepath.Glob(filepath.Join(dir, "tests", "*", "*.json"))
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		var ex struct {
			Runtime map[string]any `json:"runtime"`
			Code    map[string]any `json:"code"`
			Site    map[string]any `json:"site"`
		}
		if json.Unmarshal(b, &ex) != nil {
			continue
		}
		rel := filepath.Join(filepath.Base(filepath.Dir(file)), filepath.Base(file))
		for k := range ex.Runtime {
			if !have[k] {
				out = append(out, RuntimeExampleProblem{c.ID, rel, "runtime." + k})
			}
		}
		for k := range ex.Code {
			if !code[k] {
				out = append(out, RuntimeExampleProblem{c.ID, rel, "code." + k})
			}
		}
		for k := range ex.Site {
			out = append(out, RuntimeExampleProblem{c.ID, rel, "site." + k})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Rule+out[i].Example+out[i].Fact < out[j].Rule+out[j].Example+out[j].Fact
	})
	return out
}
