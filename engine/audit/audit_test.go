// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package audit

import (
	"bytes"
	"encoding/csv"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/indexer"
)

func fn(sym string) indexer.Site { return indexer.Site{Kind: "function", Symbol: sym} }

func TestWeaknessRateAndSections(t *testing.T) {
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	idx := &indexer.Index{Repo: "acme/shop", Files: []indexer.File{
		{Path: "app.py", Sites: []indexer.Site{fn("checkout"), fn("pay"), {Kind: "call", Symbol: "pay"}}},
		{Path: "db.py", Sites: []indexer.Site{fn("load")}},
		{Path: "util.py", Sites: []indexer.Site{fn("a"), fn("b")}},
		{Path: "cli.py"},
	}}
	f := func(file, sym string, o finding.Origin) finding.Finding {
		return finding.Finding{CheckID: "01.x", Category: "01", Origin: o, Location: finding.Location{Repo: "acme/shop", File: file, Symbol: sym}}
	}
	in := Input{Since: now.AddDate(0, 0, -30), Until: now,
		Code:     []Code{{Repo: "acme/shop", Commit: "abc", Index: idx, Loaded: now}},
		Findings: []finding.Finding{f("app.py", "checkout", finding.OriginBoth), f("app.py", "checkout", finding.OriginPreMerge), f("db.py", "load", finding.OriginPreMerge)},
		Events: []events.Event{
			{At: now.Add(-time.Hour), Kind: events.KindScan, Repo: "acme/shop", Source: "cli", Count: 3},
			{At: now.Add(-2 * time.Hour), Kind: events.KindModelRun, Repo: "acme/shop", Source: "run", Label: "anthropic", Data: map[string]any{"requests": float64(4), "confirmed": float64(2)}},
			{At: now.Add(-3 * time.Hour), Kind: events.KindReaction, Label: "rejected", Detail: "false-positive", CheckID: "01.x", Source: "ui:octo"},
			{At: now.Add(-4 * time.Hour), Kind: events.KindSetting, Actor: "ana", Detail: "llm.enabled"},
			{At: now.AddDate(0, 0, -40), Kind: events.KindScan, Repo: "acme/shop"}, // outside the period
		},
		PRs: []fixpr.Record{{Repo: "acme/shop", Number: 1, State: fixpr.StateMerged, OpenedAt: now.Add(-time.Hour)}},
	}
	r := Build(in)
	s := r.Summary
	if s.Files != 4 || s.FilesWithFindings != 2 || s.FileWeaknessRate != 0.5 {
		t.Fatalf("files: %+v", s)
	}
	if s.Functions != 5 || s.FunctionsWithFindings != 2 || s.FunctionWeaknessRate != 0.4 {
		t.Fatalf("functions: %+v", s)
	}
	if s.OpenFindings != 3 || s.Scans != 1 || s.AgentRuns != 1 || s.ModelRequests != 4 || s.Rejected != 1 || s.PRsMerged != 1 || s.Changes != 1 {
		t.Fatalf("summary: %+v", s)
	}
	if len(r.Files) != 2 || r.Files[0].File != "app.py" || r.Files[0].Findings != 2 {
		t.Fatalf("files: %+v", r.Files)
	}
	if r.Activity[0].Actor != "octo" {
		t.Fatalf("actor from source: %+v", r.Activity)
	}
	var b bytes.Buffer
	r.Text(&b)
	if !strings.Contains(b.String(), "reliability weakness rate 50.0%") {
		t.Fatalf("text:\n%s", b.String())
	}
	for _, table := range Tables {
		b.Reset()
		if err := r.CSV(&b, table); err != nil {
			t.Fatal(err)
		}
		rows, err := csv.NewReader(&b).ReadAll()
		if err != nil || len(rows) < 2 {
			t.Fatalf("%s csv: %v %v", table, err, rows)
		}
	}
	if err := r.CSV(&b, "nope"); err == nil {
		t.Fatal("unknown table")
	}
	if _, err := ParseSince("2w", now); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseSince("soon", now); err == nil {
		t.Fatal("bad since")
	}
}

// The audit report counts open findings by how each was produced, so a
// report read months later says which came from a rule and which from a
// model.
func TestReportCountsHowFindingsWereFound(t *testing.T) {
	tmpl := &finding.Fix{Kind: finding.FixTemplate, Patch: "p"}
	in := Input{Findings: []finding.Finding{
		{ID: "1", CheckID: "01.x", Location: finding.Location{Repo: "o/r", File: "a.py"}, Fix: tmpl},
		{ID: "2", CheckID: "01.y", Location: finding.Location{Repo: "o/r", File: "b.py"}, Fix: tmpl},
		{ID: "3", CheckID: "14.z", Location: finding.Location{Repo: "o/r", File: "c.py"}, Fix: &finding.Fix{Kind: finding.FixGuidance}},
		{ID: "4", CheckID: finding.AICheckPrefix + "w", Location: finding.Location{Repo: "o/r", File: "d.py"},
			Fix: &finding.Fix{Kind: finding.FixAIDraft, Patch: "p"}, Model: &finding.ModelNote{}},
	}}
	r := Build(in)
	want := map[string]int{finding.RouteRuleFix: 2, finding.RouteGuidance: 1, finding.RouteModelFound: 1}
	for k, n := range want {
		if r.Summary.ByRoute[k] != n {
			t.Errorf("ByRoute[%s] = %d, want %d (all: %v)", k, r.Summary.ByRoute[k], n, r.Summary.ByRoute)
		}
	}
	var b strings.Builder
	r.Text(&b)
	if !strings.Contains(b.String(), "How they were found") {
		t.Errorf("the text report must break findings down:\n%s", b.String())
	}
}

// Narrowing the report to one repository moves the figures with the tables,
// so no tile shows a total for everything under one repository's name.
func TestReportOnlyOneRepository(t *testing.T) {
	tmpl := &finding.Fix{Kind: finding.FixTemplate, Patch: "p"}
	in := Input{Findings: []finding.Finding{
		{ID: "1", CheckID: "01.x", Location: finding.Location{Repo: "o/a", File: "a.py", Symbol: "f"}, Fix: tmpl},
		{ID: "2", CheckID: "01.y", Location: finding.Location{Repo: "o/a", File: "b.py", Symbol: "g"}, Fix: tmpl},
		{ID: "3", CheckID: "01.z", Location: finding.Location{Repo: "o/b", File: "c.py", Symbol: "h"}, Fix: tmpl},
	}}
	full := Build(in)
	if full.Summary.OpenFindings != 3 {
		t.Fatalf("the whole report has %d open findings, want 3", full.Summary.OpenFindings)
	}

	only := full.Only("o/a")
	if only.Summary.OpenFindings != 2 || only.Summary.Repos != 1 {
		t.Errorf("narrowed summary = %d findings in %d repositories, want 2 in 1",
			only.Summary.OpenFindings, only.Summary.Repos)
	}
	if len(only.Repos) != 1 || only.Repos[0].Repo != "o/a" {
		t.Errorf("narrowed report must hold only o/a, got %+v", only.Repos)
	}
	for _, f := range only.Files {
		if f.Repo != "o/a" {
			t.Errorf("file from another repository survived: %+v", f)
		}
	}
	if only.Summary.ByRoute[finding.RouteRuleFix] != 2 {
		t.Errorf("ByRoute = %v, want 2 rule fixes", only.Summary.ByRoute)
	}
	// The whole report is unchanged: Only returns a new one.
	if full.Summary.OpenFindings != 3 || len(full.Repos) != 2 {
		t.Error("Only must not change the report it was called on")
	}
	// An unknown repository is empty, not everything.
	if n := full.Only("o/missing").Summary.OpenFindings; n != 0 {
		t.Errorf("an unknown repository gave %d findings, want 0", n)
	}
	// No repository chosen means the whole report.
	if full.Only("").Summary.OpenFindings != 3 {
		t.Error("an empty name must leave the report whole")
	}
	if c := full.RepoCounts(); c["o/a"] != 2 || c["o/b"] != 1 {
		t.Errorf("RepoCounts = %v", c)
	}
}

// Pre-merge and runtime findings alike can come from a rule or from the
// model, so the report crosses the two and the text prints the cross.
func TestReportCrossesOriginWithRoute(t *testing.T) {
	tmpl := &finding.Fix{Kind: finding.FixTemplate, Patch: "p"}
	in := Input{Findings: []finding.Finding{
		{ID: "1", CheckID: "01.x", Origin: finding.OriginPreMerge, Fix: tmpl,
			Location: finding.Location{Repo: "o/r", File: "a.py"}},
		{ID: "2", CheckID: "R11.y", Origin: finding.OriginRuntime,
			Location: finding.Location{Repo: "o/r", File: "b.py"}},
		{ID: "3", CheckID: "22.z", Origin: finding.OriginBoth, Model: &finding.ModelNote{},
			Fix:      &finding.Fix{Kind: finding.FixAIDraft, Patch: "p"},
			Location: finding.Location{Repo: "o/r", File: "c.py"}},
	}}
	r := Build(in)
	want := map[string]int{
		"Pre-merge review/" + finding.RouteRuleFix:     1,
		"Runtime/" + finding.RouteRuntimeOnly:          1,
		"Pre-merge + Runtime/" + finding.RouteModelFix: 1,
	}
	for k, n := range want {
		if r.Summary.OriginRoute[k] != n {
			t.Errorf("OriginRoute[%q] = %d, want %d (all: %v)", k, r.Summary.OriginRoute[k], n, r.Summary.OriginRoute)
		}
	}
	cols, names, rows := r.Summary.OriginRouteRows()
	if len(cols) != 3 || len(names) != 3 {
		t.Errorf("columns = %v, want the three routes in use", names)
	}
	if len(rows) != 3 {
		t.Errorf("rows = %d, want one per origin in use", len(rows))
	}
	// Each row ends with its total.
	for _, row := range rows {
		if row[len(row)-1].(int) != 1 {
			t.Errorf("row %v must end with its total", row)
		}
	}
	var b strings.Builder
	r.Text(&b)
	if !strings.Contains(b.String(), "Where they came from, and how") {
		t.Errorf("the text report must print the cross:\n%s", b.String())
	}
	// Narrowing keeps the cross for that repository.
	if n := r.Only("o/r").Summary.OriginRoute["Runtime/"+finding.RouteRuntimeOnly]; n != 1 {
		t.Errorf("the cross must survive narrowing, got %d", n)
	}
}
