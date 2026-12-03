// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/tomosuai/tomosu/engine/evals"
	"github.com/tomosuai/tomosu/engine/rules"
)

// rulesEval runs the evals over a rules folder: cross-rule precision on clean
// examples, drop-in fixes, runtime examples and, with --corpus, noise and
// labelled precision on the pinned open-source corpus.
func rulesEval(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("rules eval", flag.ContinueOnError)
	corpus := fs.Bool("corpus", false, "also run the corpus layer (fetch it first with bench/evals/fetch.sh)")
	bench := fs.String("bench", filepath.Join("bench", "evals"), "folder holding corpus.yaml, the snapshot and the labels")
	cache := fs.String("cache", filepath.Join(".cache", "evals", "corpus"), "folder the corpus was fetched into")
	update := fs.Bool("update", false, "with --corpus: rewrite the snapshot of counts and the performance baseline instead of comparing with them")
	jsonOut := fs.String("json", "", "also write the full report as JSON to this file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	root := "rules"
	if fs.NArg() > 0 {
		root = fs.Arg(0)
	}
	ev, err := rules.NewEvaluator(rules.DefaultLimits)
	if err != nil {
		return err
	}
	ctx := context.Background()
	rep, err := evals.Run(ctx, ev, root)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "%d rules, %d clean examples scanned with every rule, %d drop-in fixes applied\n", rep.Rules, rep.CleanExamples, len(rep.Fixes))
	for _, c := range rep.Cross {
		fmt.Fprintf(out, "FAIL cross-rule  %s fires on %s:%d  %s\n", c.Rule, c.Example, c.Line, c.Code)
	}
	for _, f := range rep.FixFailures() {
		fmt.Fprintf(out, "FAIL fix         %s on %s:%d  %s\n", f.Rule, f.Example, f.Line, f.Problem)
	}
	for _, p := range rep.RuntimeExamples {
		fmt.Fprintf(out, "FAIL runtime     %s %s gives %s, which the graph never gives\n", p.Rule, p.Example, p.Fact)
	}
	failed := len(rep.Cross) > 0 || len(rep.FixFailures()) > 0 || len(rep.RuntimeExamples) > 0
	var cr *evals.CorpusReport
	if *corpus {
		set, _, err := evals.LoadAll(root)
		if err != nil {
			return err
		}
		cr, err = evals.RunCorpus(ctx, ev, set, evals.CorpusOptions{
			Manifest: filepath.Join(*bench, "corpus.yaml"), Cache: *cache,
			Snapshot: filepath.Join(*bench, "corpus.snapshot.json"), Labels: filepath.Join(*bench, "labels.yaml"), Update: *update,
			Perf: filepath.Join(*bench, "performance.json")})
		if err != nil {
			return err
		}
		if len(cr.Missing) > 0 {
			return fmt.Errorf("corpus not fetched: %v (run bench/evals/fetch.sh)", cr.Missing)
		}
		fmt.Fprintf(out, "corpus: %d repositories, thousand lines by language %v\n", cr.Repos, cr.KLOC)
		withFindings := 0
		for _, n := range cr.Rules {
			if n.Findings == 0 {
				continue
			}
			withFindings++
			fmt.Fprintf(out, "  %-48s %4d findings  %5.2f/kloc  precision %3.0f%% of %d labelled\n", n.Rule, n.Findings, n.PerKLOC, 100*n.Precision(), n.Labelled)
		}
		fmt.Fprintf(out, "  %d rules fire on the corpus, %d do not\n", withFindings, len(cr.Rules)-withFindings)
		p := cr.Perf
		fmt.Fprintf(out, "  performance: indexing %.1fs, rule checking %.1fs for %d thousand lines; peak heap %.0f MB (calibrated %.4g / %.4g)\n",
			p.IndexSeconds, p.EvalSeconds, p.KLOC, p.PeakHeapMB, p.IndexRatio, p.EvalRatio)
		for _, d := range cr.SlowerThan {
			fmt.Fprintf(out, "FAIL performance %s (rerun with --update once the change is intended)\n", d)
		}
		for _, d := range cr.Drift {
			fmt.Fprintf(out, "FAIL snapshot    %s (rerun with --update once the change is intended)\n", d)
		}
		for _, n := range cr.Imprecise() {
			fmt.Fprintf(out, "FAIL precision   %s: %d of %d labelled findings are real (bar %.0f%%)\n", n.Rule, n.Real, n.Labelled, 100*evals.MinPrecision)
		}
		for _, n := range cr.NeedLabels() {
			for _, f := range n.Unlabelled {
				fmt.Fprintf(out, "LABEL            %s %s %s:%d  %s\n", f.Rule, f.Repo, f.File, f.Line, f.Code)
			}
		}
		failed = failed || cr.Failed()
	}
	if *jsonOut != "" {
		if err := writeReport(*jsonOut, rep, cr); err != nil {
			return err
		}
	}
	if failed {
		return errors.New("rule evals failed")
	}
	fmt.Fprintln(out, "all rule evals passed")
	return nil
}

func writeReport(path string, rep *evals.Report, cr *evals.CorpusReport) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	return enc.Encode(map[string]any{"examples": rep, "corpus": cr})
}
