// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package report renders findings as text, JSON or SARIF 2.1.0.
// Reports carry what a check is called, what it protects
// against and how to fix it; they never carry detection logic.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Report is everything a renderer needs.
type Report struct {
	Findings     []finding.Finding       `json:"findings"`
	Checks       map[string]*rules.Check `json:"-"`
	RulesVersion string                  `json:"rules_version"`
	Repo         string                  `json:"repo,omitempty"`
	Commit       string                  `json:"commit,omitempty"`
	Summary      Summary                 `json:"summary"`
	// Model is set only when model assist ran.
	Model *ModelSummary `json:"model,omitempty"`
}

// Summary counts a run.
type Summary struct {
	Findings     int            `json:"findings"`
	Files        int            `json:"files_scanned"`
	ChecksRun    int            `json:"checks_run"`
	ByOrigin     map[string]int `json:"by_origin"`
	SkippedFiles int            `json:"skipped_files,omitempty"`
	TestFiles    int            `json:"test_files_skipped,omitempty"`
	Diff         string         `json:"diff,omitempty"`
}

// Fill computes ByOrigin and Findings, and the model summary line.
func (r *Report) Fill() {
	if r.Model != nil {
		r.Model.SummaryLine = r.Model.Line()
	}
	r.Summary.Findings = len(r.Findings)
	r.Summary.ByOrigin = map[string]int{}
	for _, f := range r.Findings {
		r.Summary.ByOrigin[f.Origin.Label()]++
	}
}

// JSON writes the report as indented JSON.
func JSON(w io.Writer, r *Report) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// Text writes a human-readable report, highest-ranked first.
func Text(w io.Writer, r *Report) error {
	for i, f := range r.Findings {
		c := r.Checks[f.CheckID]
		name := f.CheckID
		switch {
		case f.Title != "":
			name = f.Title
		case c != nil && c.Name != "":
			name = c.Name
		}
		loc := fmt.Sprintf("%s:%d", f.Location.File, f.Location.StartLine)
		if f.Location.Symbol != "" {
			loc += "  in " + f.Location.Symbol
		}
		if f.ThirdParty != "" {
			loc += "  [third-party: " + f.ThirdParty + " code]"
		}
		fmt.Fprintf(w, "%d. %s · [%s] %s (%s)\n", i+1, firstNonEmpty(f.Severity, finding.SeverityOf(f)), f.Origin.Label(), name, f.CheckID)
		fmt.Fprintf(w, "   How:  %s\n", finding.RouteOf(f).Label)
		fmt.Fprintf(w, "   %s\n", loc)
		if f.Fix != nil && f.Fix.Before != "" && !f.Fix.DropIn() {
			for _, l := range strings.Split(strings.TrimRight(f.Fix.Before, "\n"), "\n") {
				fmt.Fprintf(w, "   │ %s\n", l)
			}
		}
		fmt.Fprintf(w, "   Risk: %s\n", f.Risk)
		if f.AISuggested() {
			fmt.Fprintf(w, "   %s (your own model): no existing rule matched. Check it before acting on it.\n", finding.RouteName[finding.RouteModelFound])
		}
		for _, e := range f.Evidence {
			fmt.Fprintf(w, "   Seen in production: %s\n", e.Summary)
			detail := e.Service
			if e.Window != "" {
				detail += " · " + e.Window
			}
			if e.LinkMethod != "" {
				detail += fmt.Sprintf(" · linked by %s, confidence %.0f%%", e.LinkMethod, e.Confidence*100)
			}
			fmt.Fprintf(w, "     %s\n", strings.TrimPrefix(detail, " · "))
		}
		if f.Fix.DropIn() {
			fmt.Fprintf(w, "   Fix (drop-in, unverified until your tests run):\n")
			for _, l := range strings.Split(strings.TrimRight(f.Fix.Patch, "\n"), "\n") {
				if strings.HasPrefix(l, "---") || strings.HasPrefix(l, "+++") {
					continue
				}
				fmt.Fprintf(w, "     %s\n", l)
			}
		} else {
			if f.Reasoning.WhyThisFix != "" {
				fmt.Fprintf(w, "   Fix:  %s\n", f.Reasoning.WhyThisFix)
			}
			if f.Fix != nil && f.Fix.Kind == finding.FixAIDraft && f.Fix.Patch != "" {
				fmt.Fprintf(w, "   %s: fix drafted by %s (not applied; review it, then apply it yourself):\n", finding.RouteName[finding.RouteModelFix], finding.Agent())
				for _, l := range strings.Split(strings.TrimRight(f.Fix.Patch, "\n"), "\n") {
					if strings.HasPrefix(l, "---") || strings.HasPrefix(l, "+++") {
						continue
					}
					fmt.Fprintf(w, "     %s\n", l)
				}
			}
		}
		if f.Fix != nil && f.Fix.BehaviorNote != "" {
			fmt.Fprintf(w, "   Note: %s\n", f.Fix.BehaviorNote)
		}
		writeModelNote(w, f)
		fmt.Fprintf(w, "   id %s · weight %.2f\n\n", f.ID, f.Weight)
	}
	s := r.Summary
	files := plural(s.Files, "file")
	if s.Diff != "" {
		files += " changed since " + s.Diff
	}
	fmt.Fprintf(w, "%s in %s · %s · rules %s\n", plural(s.Findings, "finding"), files, plural(s.ChecksRun, "check"), r.RulesVersion)
	if s.TestFiles > 0 {
		fmt.Fprintf(w, "%s skipped (use --include-tests to scan them)\n", plural(s.TestFiles, "test file"))
	}
	if s.SkippedFiles > 0 {
		fmt.Fprintf(w, "%s could not be indexed\n", plural(s.SkippedFiles, "file"))
	}
	if r.Model != nil {
		fmt.Fprintln(w, r.Model.Line())
	}
	return nil
}

// writeModelNote prints the model's verdict and any alternative fix.
func writeModelNote(w io.Writer, f finding.Finding) {
	m := f.Model
	if m == nil {
		return
	}
	switch m.Verdict {
	case finding.VerdictConfirmed:
		fmt.Fprintf(w, "   %s: verified\n", finding.Agent())
	case finding.VerdictDoubtful:
		fmt.Fprintf(w, "   %s: doubts it, ranked lower: %s\n", finding.Agent(), m.Reason)
	case finding.VerdictFixUnsuitable:
		fmt.Fprintf(w, "   %s: the rule's fix may not suit this code: %s\n", finding.Agent(), m.Reason)
	}
	if a := m.AlternativeFix; a != nil && a.Patch != "" {
		fmt.Fprintf(w, "   Alternative fix by %s (not applied; the rule's fix above is unchanged):\n", finding.Agent())
		for _, l := range strings.Split(strings.TrimRight(a.Patch, "\n"), "\n") {
			if strings.HasPrefix(l, "---") || strings.HasPrefix(l, "+++") {
				continue
			}
			fmt.Fprintf(w, "     %s\n", l)
		}
	}
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// --- SARIF 2.1.0 ---

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
	VCS     []sarifVCS    `json:"versionControlProvenance,omitempty"`
	// Properties carries the model summary when model assist ran.
	Properties map[string]any `json:"properties,omitempty"`
}

type sarifVCS struct {
	RepositoryURI string `json:"repositoryUri"`
	RevisionID    string `json:"revisionId,omitempty"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name           string      `json:"name"`
	Version        string      `json:"version"`
	InformationURI string      `json:"informationUri,omitempty"`
	Rules          []sarifRule `json:"rules"`
}

type sarifText struct {
	Text string `json:"text"`
}

type sarifRule struct {
	ID                   string         `json:"id"`
	Name                 string         `json:"name,omitempty"`
	ShortDescription     sarifText      `json:"shortDescription"`
	FullDescription      *sarifText     `json:"fullDescription,omitempty"`
	Help                 *sarifText     `json:"help,omitempty"`
	DefaultConfiguration map[string]any `json:"defaultConfiguration"`
	Properties           map[string]any `json:"properties"`
}

type sarifResult struct {
	RuleID              string            `json:"ruleId"`
	RuleIndex           int               `json:"ruleIndex"`
	Level               string            `json:"level"`
	Message             sarifText         `json:"message"`
	Locations           []sarifLocation   `json:"locations"`
	PartialFingerprints map[string]string `json:"partialFingerprints"`
	Fixes               []sarifFix        `json:"fixes,omitempty"`
	Properties          map[string]any    `json:"properties"`
}

type sarifFix struct {
	Description     sarifText     `json:"description"`
	ArtifactChanges []sarifChange `json:"artifactChanges"`
}

type sarifChange struct {
	ArtifactLocation sarifArtifact      `json:"artifactLocation"`
	Replacements     []sarifReplacement `json:"replacements"`
}

type sarifReplacement struct {
	DeletedRegion   sarifRegion   `json:"deletedRegion"`
	InsertedContent *sarifContent `json:"insertedContent,omitempty"`
}

type sarifContent struct {
	Text string `json:"text"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysical `json:"physicalLocation"`
}

type sarifPhysical struct {
	ArtifactLocation sarifArtifact `json:"artifactLocation"`
	Region           sarifRegion   `json:"region"`
}

type sarifArtifact struct {
	URI       string `json:"uri"`
	URIBaseID string `json:"uriBaseId"`
}

type sarifRegion struct {
	StartLine   int `json:"startLine"`
	StartColumn int `json:"startColumn,omitempty"`
	EndLine     int `json:"endLine,omitempty"`
	EndColumn   int `json:"endColumn,omitempty"`
}

// Level maps a check weight to a SARIF level.
func Level(weight float64) string {
	switch {
	case weight >= 0.8:
		return "error"
	case weight >= 0.5:
		return "warning"
	}
	return "note"
}

// severityLevel maps a finding's severity to a SARIF level.
func severityLevel(f finding.Finding) string {
	switch finding.SeverityOf(f) {
	case finding.SeverityCritical:
		return "error"
	case finding.SeverityHigh:
		return "warning"
	}
	return "note"
}

// SARIF writes a SARIF 2.1.0 log that GitHub code scanning and IDEs accept.
func SARIF(w io.Writer, r *Report) error {
	ruleIdx := map[string]int{}
	var rulesOut []sarifRule
	ids := map[string]bool{}
	for _, f := range r.Findings {
		ids[f.CheckID] = true
	}
	sorted := make([]string, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Strings(sorted)
	for _, id := range sorted {
		c := r.Checks[id]
		sr := sarifRule{ID: id, ShortDescription: sarifText{Text: id}, Properties: map[string]any{}}
		weight := 0.5
		if c != nil {
			sr.Name = sarifName(c.Name)
			sr.ShortDescription = sarifText{Text: c.Name}
			if c.Prevents != "" {
				sr.FullDescription = &sarifText{Text: c.Prevents}
			}
			if c.Remediation.Summary != "" {
				sr.Help = &sarifText{Text: c.Remediation.Summary}
			}
			sr.Properties["category"] = c.Category
			sr.Properties["tags"] = []string{"reliability", "category-" + c.Category}
			sr.Properties["check_version"] = c.Version
			if c.Weight > 0 {
				weight = c.Weight
			}
		}
		sr.DefaultConfiguration = map[string]any{"level": Level(weight)}
		ruleIdx[id] = len(rulesOut)
		rulesOut = append(rulesOut, sr)
	}
	results := make([]sarifResult, 0, len(r.Findings))
	for _, f := range r.Findings {
		msg := f.Risk
		if f.Reasoning.WhyThisFix != "" {
			msg += " Fix: " + f.Reasoning.WhyThisFix
		}
		results = append(results, sarifResult{
			RuleID: f.CheckID, RuleIndex: ruleIdx[f.CheckID], Level: severityLevel(f),
			Message: sarifText{Text: fmt.Sprintf("[%s] %s", f.Origin.Label(), msg)},
			Locations: []sarifLocation{{PhysicalLocation: sarifPhysical{
				ArtifactLocation: sarifArtifact{URI: f.Location.File, URIBaseID: "%SRCROOT%"},
				Region:           sarifRegion{StartLine: f.Location.StartLine, EndLine: f.Location.EndLine},
			}}},
			PartialFingerprints: map[string]string{"findingId/v1": f.ID},
			Fixes:               sarifFixes(f),
			Properties: map[string]any{
				"origin": string(f.Origin), "origin_label": f.Origin.Label(), "weight": f.Weight,
				"route": finding.RouteOf(f).Key, "route_label": finding.RouteOf(f).Label,
				"category": f.Category, "symbol": f.Location.Symbol, "rules_version": f.RulesVersion, "third_party": f.ThirdParty,
			},
		})
		if f.AISuggested() {
			results[len(results)-1].Properties["ai_suggested"] = true
		}
		if f.Model != nil && f.Model.Verdict != "" {
			results[len(results)-1].Properties["model_verdict"] = f.Model.Verdict
		}
	}
	run := sarifRun{
		Tool: sarifTool{Driver: sarifDriver{Name: brand.DisplayName, Version: brand.Version,
			InformationURI: brand.DocsURL, Rules: orEmptyRules(rulesOut)}},
		Results: results,
	}
	if r.Repo != "" {
		run.VCS = []sarifVCS{{RepositoryURI: r.Repo, RevisionID: r.Commit}}
	}
	if r.Model != nil {
		run.Properties = map[string]any{"model": r.Model, "model_summary": r.Model.Line()}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(sarifLog{Schema: "https://json.schemastore.org/sarif-2.1.0.json", Version: "2.1.0", Runs: []sarifRun{run}})
}

// sarifFixes renders a drop-in fix as SARIF replacements (insertions).
func sarifFixes(f finding.Finding) []sarifFix {
	if !f.Fix.DropIn() {
		return nil
	}
	ch := sarifChange{ArtifactLocation: sarifArtifact{URI: f.Location.File, URIBaseID: "%SRCROOT%"}}
	for _, e := range f.Fix.Edits {
		ch.Replacements = append(ch.Replacements, sarifReplacement{
			DeletedRegion:   sarifRegion{StartLine: e.Line, StartColumn: e.Col, EndLine: e.Line, EndColumn: e.Col},
			InsertedContent: &sarifContent{Text: e.Text},
		})
	}
	return []sarifFix{{Description: sarifText{Text: f.Fix.Guidance + " (unverified until your tests run)"}, ArtifactChanges: []sarifChange{ch}}}
}

func orEmptyRules(r []sarifRule) []sarifRule {
	if r == nil {
		return []sarifRule{}
	}
	return r
}

// sarifName turns "External call timeouts" into "ExternalCallTimeouts".
func sarifName(s string) string {
	var b strings.Builder
	up := true
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9':
			if up && r >= 'a' && r <= 'z' {
				r -= 'a' - 'A'
			}
			b.WriteRune(r)
			up = false
		default:
			up = true
		}
	}
	return b.String()
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
