// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/tomosuai/tomosu/engine/rules"
)

// rulesCoverage prints which pre-merge checks have detection logic, by
// category and language, and which are still catalogue entries only.
func rulesCoverage(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("rules coverage", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print as JSON")
	missing := fs.Bool("missing", false, "list the checks without detection logic")
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	set, err := rules.LoadPaths(pathsOrDefault(pos)...)
	if err != nil {
		return err
	}
	cov := rules.Coverage(set)
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(cov)
	}
	langs := rules.CoverageLanguages
	short := map[string]string{"python": "py", "javascript": "js", "typescript": "ts", "go": "go", "rust": "rs"}
	fmt.Fprintf(out, "%-9s %8s %11s %7s %7s", "category", "in scope", "implemented", "active", "shadow")
	for _, l := range langs {
		fmt.Fprintf(out, " %4s", short[l])
	}
	fmt.Fprintln(out)
	var tot rules.CategoryCoverage
	tot.ByLanguage = map[string]int{}
	for _, c := range cov {
		fmt.Fprintf(out, "%-9s %8d %11d %7d %7d", c.Category, c.InScope, c.Implemented, c.Active, c.Shadow)
		for _, l := range langs {
			fmt.Fprintf(out, " %4d", c.ByLanguage[l])
			tot.ByLanguage[l] += c.ByLanguage[l]
		}
		fmt.Fprintln(out)
		tot.InScope += c.InScope
		tot.Implemented += c.Implemented
		tot.Active += c.Active
		tot.Shadow += c.Shadow
	}
	fmt.Fprintf(out, "%-9s %8d %11d %7d %7d", "total", tot.InScope, tot.Implemented, tot.Active, tot.Shadow)
	for _, l := range langs {
		fmt.Fprintf(out, " %4d", tot.ByLanguage[l])
	}
	fmt.Fprintln(out)
	if *missing {
		for _, c := range cov {
			if len(c.Missing) > 0 {
				fmt.Fprintf(out, "\n%s without detection logic (%d):\n  %s\n", c.Category, len(c.Missing), strings.Join(c.Missing, "\n  "))
			}
		}
	}
	return nil
}
