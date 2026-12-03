// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// `rules propose`: AI-suggested patterns people accepted repeatedly become
// candidate deterministic rules. Each proposal is written
// as a rule folder with positive and negative examples taken from local agent
// memory. With model assist on, the customer's own model writes the
// condition and the engine tests it against the examples, sending failures
// back a bounded number of times. A rule that passes is written in shadow
// (evaluated, never shown); one that does not is written as a candidate for
// a person to finish. Promotion is always a person's decision.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/models"
	"github.com/tomosuai/tomosu/engine/rules"
	"github.com/tomosuai/tomosu/engine/ruletest"
)

type proposed struct {
	Pattern  string `json:"pattern"`
	ID       string `json:"id"`
	Dir      string `json:"dir"`
	Status   string `json:"status"` // shadow (tests pass) or candidate
	Attempts int    `json:"attempts"`
	Note     string `json:"note,omitempty"`
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	s = strings.Trim(slugRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "-")
	}
	if s == "" {
		s = "pattern"
	}
	return s
}

func rulesPropose(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("rules propose", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	cf := configFlag(fs)
	minAcc := fs.Int("min", agentmem.ProposeMinAccepted, "accepted findings a pattern needs")
	pattern := fs.String("pattern", "", "propose only this pattern key (from 'digest --json')")
	dest := fs.String("out", "", "where to write rule folders (default <data-dir>/proposed-rules)")
	attempts := fs.Int("attempts", 3, "condition attempts with the model before giving up")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	if _, err := parseAnywhere(fs, args); err != nil {
		return err
	}
	days, err := agentConfig(fs, *cf, errw)
	if err != nil {
		return err
	}
	cfg, _ := loadConfig(*cf, false, io.Discard)
	es, err := agentmem.Open(ef.dir(), days).Load()
	if err != nil {
		return err
	}
	ix := agentmem.NewIndex(es)
	pats := ix.Patterns(allReactions(ef))
	root := firstNonEmpty(*dest, filepath.Join(ef.dir(), "proposed-rules"))
	ev, err := rules.NewEvaluator(rules.DefaultLimits)
	if err != nil {
		return err
	}
	var mc *models.Config
	if cfg != nil && cfg.LLM.Enabled {
		m := cfg.ModelsConfig()
		mc = &m
	}
	var results []proposed
	for _, p := range pats {
		if (*pattern != "" && p.Key != *pattern) || (*pattern == "" && p.Accepted < *minAcc) {
			continue
		}
		r, err := proposeOne(context.Background(), ev, mc, p, root, *attempts)
		if err != nil {
			return err
		}
		results = append(results, r)
	}
	if *asJSON {
		return writeJSONOut(out, map[string]any{"proposed": results})
	}
	if len(results) == 0 {
		fmt.Fprintf(out, "no pattern has been accepted %d or more times yet (see `digest`)\n", *minAcc)
		return nil
	}
	for _, r := range results {
		fmt.Fprintf(out, "%s  %s  %s (%d attempt(s))\n", r.Status, r.ID, r.Dir, r.Attempts)
		if r.Note != "" {
			fmt.Fprintf(out, "  %s\n", r.Note)
		}
	}
	fmt.Fprintln(out, "Shadow rules are evaluated but never shown. Review a rule, then load it with --rules or contribute it (`rules contribute`); making it active is your decision.")
	return nil
}

// proposeOne writes one rule folder and, with a model, tries to make its
// condition pass the examples.
func proposeOne(ctx context.Context, ev *rules.Evaluator, mc *models.Config, p agentmem.Pattern, root string, attempts int) (proposed, error) {
	id := p.Category + ".proposed-" + slug(p.Title)
	dir := filepath.Join(root, id)
	res := proposed{Pattern: p.Key, ID: id, Dir: dir, Status: string(rules.StatusCandidate)}
	for _, d := range []string{"tests/positive", "tests/negative"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			return res, err
		}
	}
	ext, lang := ".py", "python"
	var risk, rec string
	var pos, neg []string
	for i, e := range p.Examples {
		if e.Language != "" {
			lang = e.Language
			if l, ok := indexer.ExtensionFor(e.Language); ok {
				ext = l
			}
		}
		risk, rec = firstNonEmpty(risk, e.Risk), firstNonEmpty(rec, e.Recommendation)
		if e.Example != "" {
			name := fmt.Sprintf("example%d%s", i+1, ext)
			os.WriteFile(filepath.Join(dir, "tests", "positive", name), []byte(e.Example), 0o644)
			pos = append(pos, siteFacts(lang, name, e.Example, true)...)
		}
		if e.Fixed != "" {
			name := fmt.Sprintf("fixed%d%s", i+1, ext)
			os.WriteFile(filepath.Join(dir, "tests", "negative", name), []byte(e.Fixed), 0o644)
			neg = append(neg, siteFacts(lang, name, e.Fixed, false)...)
		}
	}
	c := rules.Check{
		ID: id, Category: p.Category, Kind: rules.KindPreMerge, Name: p.Title, Version: 1, Tier: rules.TierUnassigned,
		Status: rules.StatusCandidate, Contributor: "local (proposed from accepted AI-suggested findings)",
		Scope:  rules.Scope{Languages: []string{lang}},
		Detect: &rules.Detect{Analyzer: "cel", Target: "call", Condition: "false"},
		Risk:   firstNonEmpty(risk, "TODO"), Prevents: firstNonEmpty(risk, "TODO"),
		Remediation: rules.Remediation{Summary: firstNonEmpty(rec, "TODO")},
		Notes:       fmt.Sprintf("Proposed by `rules propose` from pattern %q: seen %d time(s) in %d repo(s), accepted %d, rejected %d.", p.Key, p.Count, p.Repos, p.Accepted, p.Rejected),
	}
	write := func() error {
		b, err := yaml.Marshal(map[string]any{"checks": []rules.Check{c}})
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "check.yaml"), b, 0o644)
	}
	if err := write(); err != nil {
		return res, err
	}
	switch {
	case mc == nil:
		res.Note = "model assist is off, so the condition is left as `false` for you to write; the examples are in place"
		return res, nil
	case len(pos) == 0 || len(neg) == 0:
		res.Note = "no positive or no negative example was recorded (a negative comes from a verified AI draft); add one, then write the condition"
		return res, nil
	}
	in := models.ProposeInput{Category: p.Category, Title: p.Title, Risk: risk, Positive: pos, Negative: neg}
	for res.Attempts < attempts {
		res.Attempts++
		prop, err := models.ProposeRule(ctx, *mc, in, nil)
		if err != nil {
			res.Note = "the model did not return a usable rule: " + err.Error()
			break
		}
		c.Detect = &rules.Detect{Analyzer: "cel", Target: prop.Target, Condition: prop.Condition}
		if err := write(); err != nil {
			return res, err
		}
		failures := testProposal(ctx, ev, dir)
		if len(failures) == 0 {
			c.Status = rules.StatusShadow
			res.Status, res.Note = string(rules.StatusShadow), "passes its examples"
			return res, write()
		}
		in.Previous, in.Feedback = prop.Target+": "+prop.Condition, strings.Join(failures, "; ")
		res.Note = "did not pass its examples: " + in.Feedback
	}
	c.Detect = &rules.Detect{Analyzer: "cel", Target: c.Detect.Target, Condition: c.Detect.Condition}
	return res, write()
}

// testProposal runs the rule folder's examples and returns the failures.
func testProposal(ctx context.Context, ev *rules.Evaluator, dir string) []string {
	rs, err := ruletest.Run(ctx, ev, dir)
	if err != nil {
		return []string{err.Error()}
	}
	var out []string
	for _, r := range rs {
		if !r.OK() {
			out = append(out, r.String())
		}
	}
	return out
}

// siteFacts indexes an example and returns, as JSON, the facts of the sites
// on the marked lines (positive) or every site (negative).
func siteFacts(lang, name, src string, marked bool) []string {
	l, err := indexer.New(lang)
	if err != nil {
		return nil
	}
	defer l.Close()
	f, err := l.Index(name, []byte(src))
	if err != nil {
		return nil
	}
	lines := strings.Split(src, "\n")
	var out []string
	for _, s := range f.Sites {
		if s.Kind == indexer.SiteFunction {
			continue
		}
		if marked && (s.Line < 1 || s.Line > len(lines) || !strings.Contains(lines[s.Line-1], "expect-finding")) {
			continue
		}
		b, _ := json.Marshal(map[string]any{"kind": s.Kind, "line": s.Line, "facts": s.Facts})
		out = append(out, string(b))
	}
	if len(out) > 12 {
		out = out[:12]
	}
	return out
}
