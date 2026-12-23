// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"bytes"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/scanreport"
)

// scanReport serves a scanned branch as a PDF report: inline to view in the
// browser, or as a download with ?download=1. It holds what the Findings
// page shows for that branch, never Pro detection logic.
func (s *server) scanReport(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Branches == nil {
		http.Error(w, "branch scans need the running engine", http.StatusNotFound)
		return
	}
	q := r.URL.Query()
	repo, branch, id := q.Get("repo"), q.Get("branch"), q.Get("id")
	var sc *ghscan.Scan
	for _, x := range s.cfg.Branches.Scans() { // newest first
		if (id != "" && x.ID == id) || (id == "" && strings.EqualFold(x.Repo, repo) && x.Branch == branch) {
			x := x
			sc = &x
			break
		}
	}
	if sc != nil {
		s.reachRepo(r, sc.Repo)
	}
	// A scan the person may not see reads as one that is not there.
	if sc == nil || !s.canReadScan(r.Context(), sc) {
		http.Error(w, "No scan of "+repo+" at "+branch+". Scan it on the Pre-Merge page first.", http.StatusNotFound)
		return
	}
	var buf bytes.Buffer
	if err := scanreport.Write(&buf, s.reportInput(*sc)); err != nil {
		http.Error(w, "The report could not be made: "+err.Error(), http.StatusInternalServerError)
		return
	}
	disp := "inline"
	if q.Get("download") == "1" {
		disp = "attachment"
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", disp+`; filename="`+ReportFileName(sc.Repo, sc.Branch, sc.At)+`"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf.Bytes())
}

// reportInput gathers what the report says about a scan: its findings, the
// detectors' names and kinds, and the category names.
func (s *server) reportInput(sc ghscan.Scan) scanreport.Input {
	in := scanreport.Input{
		Product: brand.DisplayName, Agent: finding.Agent(),
		Repo: sc.Repo, Branch: sc.Branch, Commit: sc.Commit, Visibility: sc.Visibility, At: sc.At, By: sc.By,
		Files: sc.Files, Lines: sc.Lines, Languages: sc.Languages, Rules: sc.Rules, Model: sc.Model,
		Findings: sc.Findings, Architecture: sc.Architecture, Categories: s.categoryNames(), Generated: time.Now(),
	}
	in.Detectors = s.reportDetectors(sc.Findings)
	return in
}

// reportDetectors describes the rules behind the findings, for a report.
func (s *server) reportDetectors(fs []finding.Finding) map[string]scanreport.Rule {
	if s.cfg.Console == nil {
		return nil
	}
	fired := map[string]bool{}
	for _, f := range fs {
		fired[f.CheckID] = true
	}
	out := map[string]scanreport.Rule{}
	for _, row := range s.cfg.Console.Rules() {
		if !fired[row.ID] {
			continue
		}
		r := scanreport.Rule{Name: row.Name, Version: row.Version, Analyzer: row.Analyzer, Status: row.Status, Pro: row.Pro}
		if d, err := s.cfg.Console.Rule(row.ID); err == nil && d != nil {
			r.Risk, r.Prevents = d.Risk, d.Prevents
		}
		if r.Pro {
			r.Analyzer = "" // never say how a Pro rule decides
		}
		out[row.ID] = r
	}
	return out
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// ReportFileName is the report's file name: product, repository, branch and
// the scan's date, with nothing a file system or header would trip on.
func ReportFileName(repo, branch string, at time.Time) string {
	n := brand.BinaryName + "-premerge-" + repo + "-" + branch
	n = strings.Trim(unsafeName.ReplaceAllString(n, "-"), "-")
	if len(n) > 120 {
		n = n[:120]
	}
	if !at.IsZero() {
		n += "-" + at.UTC().Format("2006-01-02")
	}
	return n + ".pdf"
}
