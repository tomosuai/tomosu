// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// The rule builder: a rule made from a few answers (rulegen), checked on its
// own examples and on your code, then saved as one of your rules in shadow.
// Used by the console's New rule page and by `rules create`.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/fixes"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/premerge"
	"github.com/tomosuai/tomosu/engine/rulegen"
	"github.com/tomosuai/tomosu/engine/rules"
	"github.com/tomosuai/tomosu/engine/ui"
)

// fixedExample applies a rule's drop-in fix to its bad example, the way
// `rules test` checks a tests/fixes example: the first site the rule matches
// gets the fix. ok is false when the rule has no fix template or the
// template does not apply to the example.
func fixedExample(ev *rules.Evaluator, ch *rules.Check, src string) (string, bool) {
	if ch.Remediation.Fix == nil || ch.Detect == nil {
		return "", false
	}
	lang, _ := indexer.ForExtension(".py")
	ix, err := indexer.New(lang)
	if err != nil {
		return "", false
	}
	f, err := ix.Index("example.py", []byte(src))
	ix.Close()
	if err != nil {
		return "", false
	}
	one := &indexer.Index{Files: []indexer.File{f}}
	indexer.LinkCalls(one)
	f = one.Files[0]
	run := *ch
	run.Status = rules.StatusActive
	for i := range f.Sites {
		site := &f.Sites[i]
		if run.Detect.Target != "" && run.Detect.Target != site.Kind {
			continue
		}
		m, err := ev.Eval(context.Background(), &run, rules.Facts{Site: site.Facts, Code: f.Facts})
		if err != nil || !m.Matched {
			continue
		}
		a, err := fixes.Generate(context.Background(), ev, &run, &f, []byte(src), site)
		if err != nil {
			return "", false
		}
		return string(a.NewSource), true
	}
	return "", false
}

// flaggedLines runs one check on a snippet and returns the lines it flags.
func flaggedLines(ev *rules.Evaluator, ch *rules.Check, src string) ([]int, error) {
	dir, err := os.MkdirTemp("", "rule-snippet-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "example.py"), []byte(src), 0o600); err != nil {
		return nil, err
	}
	idx, err := premerge.IndexRepo(context.Background(), dir, premerge.IndexOptions{Repo: "example", Commit: "example"})
	if err != nil {
		return nil, err
	}
	run := *ch
	run.Status = rules.StatusActive
	res, err := premerge.Evaluate(context.Background(), ev, []*rules.Check{&run}, idx, premerge.Options{IncludeTests: true})
	if err != nil {
		return nil, err
	}
	seen := map[int]bool{}
	var lines []int
	for _, f := range res.Findings {
		if !seen[f.Location.StartLine] {
			seen[f.Location.StartLine] = true
			lines = append(lines, f.Location.StartLine)
		}
	}
	sort.Ints(lines)
	return lines, nil
}

// buildRule turns answers into a rule folder in dir (check.yaml and tests),
// with the bad example's flagged lines marked. It returns the check.
func buildRule(ev *rules.Evaluator, spec rulegen.Spec, dir string) (*rules.Check, string, []int, error) {
	src, files, err := rulegen.Build(spec)
	if err != nil {
		return nil, "", nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, "", nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "check.yaml"), []byte(src), 0o644); err != nil {
		return nil, "", nil, err
	}
	set, err := rules.LoadPaths(filepath.Join(dir, "check.yaml"))
	if err != nil {
		return nil, src, nil, err
	}
	cs := set.Sorted()
	if len(cs) != 1 {
		return nil, src, nil, errors.New("the rule did not load")
	}
	for _, p := range rules.Validate(set, ev) {
		if p.Error {
			return nil, src, nil, fmt.Errorf("the condition is not valid: %s", p.Msg)
		}
	}
	ch := cs[0]
	bad, err := flaggedLines(ev, ch, spec.Bad)
	if err != nil {
		return nil, src, nil, err
	}
	if len(bad) == 0 {
		return ch, src, nil, errors.New("the rule does not flag your bad example: check the function names (as written in the code, for example requests.post) and the condition")
	}
	if spec.Good != "" {
		good, err := flaggedLines(ev, ch, spec.Good)
		if err != nil {
			return nil, src, nil, err
		}
		if len(good) > 0 {
			return ch, src, bad, fmt.Errorf("the rule also flags your good example (line %d): make the condition stricter or fix the example", good[0])
		}
	}
	files["tests/positive/example.py"] = rulegen.MarkBad(spec.Bad, bad)
	// A rule with a drop-in fix needs a fix example (rules test checks that
	// the fix turns the bad code into the .fixed version), so the rule it
	// writes passes its own tests.
	if fixed, ok := fixedExample(ev, ch, spec.Bad); ok {
		files["tests/fixes/example.py"] = spec.Bad
		files["tests/fixes/example.py.fixed"] = fixed
		// With no good example given, the fixed code is one: the rule must
		// leave it alone.
		if _, ok := files["tests/negative/example.py"]; !ok {
			files["tests/negative/example.py"] = fixed
		}
	}
	for p, c := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return nil, src, bad, err
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			return nil, src, bad, err
		}
	}
	return ch, src, bad, nil
}

// PreviewRule builds the rule in a scratch folder and tests it.
func (c *console) PreviewRule(spec rulegen.Spec) (*ui.RuleDraft, error) {
	tmp, err := os.MkdirTemp("", "rule-new-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	d := &ui.RuleDraft{ID: rulegen.IDFor(spec)}
	ch, src, bad, err := buildRule(c.eval, spec, tmp)
	d.YAML, d.BadLines = src, bad
	if err != nil {
		return d, err
	}
	if prev, _ := c.find(ch.ID); prev != nil {
		return d, fmt.Errorf("a rule %s already exists: change the name or the id", ch.ID)
	}
	t, _, err := c.testIn(&ruleFile{origin: "custom", dir: tmp}, src)
	d.Test = t
	return d, err
}

// CreateRule saves the rule as one of your rules (in shadow).
func (c *console) CreateRule(spec rulegen.Spec, actor string) (string, error) {
	d, err := c.PreviewRule(spec)
	if err != nil {
		return "", err
	}
	if d.Test != nil && (len(d.Test.Errors) > 0 || !d.Test.OK) {
		return "", fmt.Errorf("not saved: the rule does not pass its examples")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	dir := filepath.Join(c.customDir(), d.ID)
	if _, err := os.Stat(dir); err == nil {
		return "", fmt.Errorf("a rule %s already exists", d.ID)
	}
	if _, _, _, err := buildRule(c.eval, spec, dir); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	c.logRule(d.ID, "created with the rule builder", actor)
	c.reloadCustom()
	return d.ID, nil
}

// rules create: the rule builder from the command line.
func rulesCreate(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("rules create", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	var s rulegen.Spec
	fs.StringVar(&s.Name, "name", "", "the rule's name")
	fs.StringVar(&s.Category, "category", "", "category id, for example 01")
	fs.StringVar(&s.Severity, "severity", "High", "Critical, High or Low")
	fs.StringVar(&s.Calls, "calls", "", "functions to look at, comma-separated (requests.post, httpx.*)")
	fs.StringVar(&s.Pattern, "when", rulegen.MissingArg, "missing-arg, in-loop, result-ignored, outside-try, any-call or custom")
	fs.StringVar(&s.Arg, "arg", "", "the argument that must be there (missing-arg)")
	fs.StringVar(&s.ArgValue, "value", "", "value to add as a one-click fix (missing-arg)")
	fs.StringVar(&s.Target, "target", "call", "what a custom condition looks at")
	fs.StringVar(&s.Condition, "condition", "", "custom CEL condition")
	fs.StringVar(&s.Risk, "risk", "", "what can go wrong")
	fs.StringVar(&s.Prevents, "prevents", "", "what it prevents (optional)")
	fs.StringVar(&s.Fix, "fix", "", "how to fix it")
	fs.StringVar(&s.ID, "id", "", "rule id (default: category and name)")
	badFile := fs.String("bad", "", "file with code the rule must flag")
	goodFile := fs.String("good", "", "file with code the rule must leave alone (optional)")
	outDir := fs.String("out", "", "folder to write the rule into (default: your rules in the data folder, where the engine picks them up)")
	if _, err := parseAnywhere(fs, args); err != nil {
		return err
	}
	if *badFile != "" {
		b, err := os.ReadFile(*badFile)
		if err != nil {
			return err
		}
		s.Bad = string(b)
	}
	if *goodFile != "" {
		b, err := os.ReadFile(*goodFile)
		if err != nil {
			return err
		}
		s.Good = string(b)
	}
	if p := s.Check(); len(p) > 0 {
		return usageError{"rules create: " + strings.Join(p, "; ")}
	}
	ev, err := rules.NewEvaluator(rules.DefaultLimits)
	if err != nil {
		return err
	}
	root := firstNonEmpty(*outDir, filepath.Join(ef.dir(), "custom-rules"))
	dir := filepath.Join(root, rulegen.IDFor(s))
	if _, err := os.Stat(dir); err == nil {
		return codeError{code: exitScanError, msg: dir + " already exists"}
	}
	_, src, bad, err := buildRule(ev, s, dir)
	if err != nil {
		os.RemoveAll(dir)
		return codeError{code: exitScanError, msg: err.Error()}
	}
	fmt.Fprintf(out, "%s\n---\nCreated %s in %s (status: shadow). It flags the bad example on line(s) %v.\nTest it: %s rules test %s · try it on code: %s rules try %s <path>\n",
		strings.TrimSpace(src), rulegen.IDFor(s), dir, bad, brand.BinaryName, dir, brand.BinaryName, dir)
	return nil
}
