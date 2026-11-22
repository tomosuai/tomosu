package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/rules"
	"github.com/tomosuai/tomosu/engine/ruletest"
)

// factSampleDirs are the folders of fact samples the contract also learns
// from, when they exist relative to the working directory (the repository
// root, or engine/ when tests run there).
func factSampleDirs() []string {
	var out []string
	for _, d := range []string{filepath.Join("engine", "indexer", "factsamples"), filepath.Join("indexer", "factsamples")} {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			out = append(out, d)
		}
	}
	return out
}

// rulesContract checks the rules in dirs against the facts learned from
// roots (their examples) and the fact samples. It returns the problems and
// how many fact references were checked.
func rulesContract(roots, dirs []string) ([]ruletest.ContractProblem, int, error) {
	reg, err := ruletest.BuildRegistry(append(append([]string{}, roots...), factSampleDirs()...)...)
	if err != nil {
		return nil, 0, err
	}
	var paths []string
	for _, d := range dirs {
		paths = append(paths, filepath.Join(d, "check.yaml"))
	}
	if len(paths) == 0 {
		return nil, 0, nil
	}
	set, err := rules.LoadPaths(paths...)
	if err != nil {
		return nil, 0, err
	}
	refs := 0
	for _, c := range set.Checks {
		for _, e := range []string{c.Detect.Condition, c.Detect.Applies} {
			rs, _ := ruletest.References(e)
			refs += len(rs)
		}
	}
	return ruletest.Contract(set, reg), refs, nil
}

// rulesFacts lists the facts rules may read: per language and kind of site
// for pre-merge checks (learned from every rule example and fact sample),
// and per target for runtime signals.
func rulesFacts(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("rules facts", flag.ContinueOnError)
	lang := fs.String("lang", "", "only this language")
	target := fs.String("target", "", "only this kind of site or runtime target")
	if err := fs.Parse(args); err != nil {
		return err
	}
	reg, err := ruletest.BuildRegistry(append(pathsOrDefault(fs.Args()), factSampleDirs()...)...)
	if err != nil {
		return err
	}
	for _, l := range reg.Languages() {
		if *lang != "" && l != *lang {
			continue
		}
		fmt.Fprintf(out, "%s (from %d files)\n", l, reg.Files[l])
		var code []string
		for k := range reg.Code[l] {
			if reg.Optional[k] {
				k += "?"
			}
			code = append(code, k)
		}
		sort.Strings(code)
		if *target == "" || *target == "code" {
			fmt.Fprintf(out, "  code: %s\n", strings.Join(code, ", "))
		}
		for _, k := range reg.Kinds(l) {
			if *target != "" && k != *target {
				continue
			}
			fmt.Fprintf(out, "  %s: %s\n", k, strings.Join(reg.Facts(l, k), ", "))
		}
	}
	if *lang == "" || *lang == "runtime" {
		fmt.Fprintln(out, "runtime signals")
		var targets []string
		for t := range graph.RuntimeFacts {
			targets = append(targets, t)
		}
		sort.Strings(targets)
		for _, t := range targets {
			if *target != "" && t != *target {
				continue
			}
			fmt.Fprintf(out, "  %s: %s\n", t, strings.Join(graph.RuntimeFacts[t], ", "))
		}
		if *target == "" || *target == "code" {
			fmt.Fprintf(out, "  code: %s\n", strings.Join(graph.RuntimeCodeFacts, ", "))
		}
	}
	fmt.Fprintln(out, "(? = only when the repository has a manifest; test it with has())")
	return nil
}
