// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/archmap"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/report"
	"github.com/tomosuai/tomosu/engine/rules"
	"github.com/tomosuai/tomosu/engine/scanreport"
)

// writeScanPDF writes `scan --pdf`: the same report the console's Scan page
// offers for a scanned branch. Pro detection logic is never included.
func writeScanPDF(path string, rep *report.Report, src *ruleSource, byID map[string]*rules.Check, arch *archmap.Map, files int, branch, visibility string) error {
	now := time.Now()
	in := scanreport.Input{
		Product: brand.DisplayName, Agent: finding.Agent(), Repo: rep.Repo, Branch: branch, Commit: rep.Commit,
		Visibility: visibility, At: now, Files: files, Rules: rep.RulesVersion, Findings: rep.Findings, Architecture: arch,
		Categories: map[string]string{}, Detectors: map[string]scanreport.Rule{}, Generated: now,
	}
	if rep.Model != nil {
		in.Model = rep.Model.Line()
	}
	for _, c := range src.categories {
		in.Categories[c.ID] = c.Name
	}
	for _, f := range rep.Findings {
		ch := byID[f.CheckID]
		if ch == nil {
			continue
		}
		r := scanreport.Rule{Name: ch.Name, Version: ch.Version, Status: string(ch.Status), Risk: ch.Risk, Prevents: ch.Prevents, Pro: ch.Tier == rules.TierPro}
		if !r.Pro {
			r.Analyzer = analyzerOf(ch)
		}
		in.Detectors[f.CheckID] = r
	}
	tmp := path + ".tmp"
	fh, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if err := scanreport.Write(fh, in); err != nil {
		fh.Close()
		os.Remove(tmp)
		return err
	}
	if err := fh.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// gitBranch is the folder's current git branch, or "" outside git.
func gitBranch(dir string) string {
	b, err := exec.Command("git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(b))
	if s == "HEAD" {
		return ""
	}
	return s
}
