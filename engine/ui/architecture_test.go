// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"html"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/archmap"
	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
)

func archRig(t *testing.T, m *archmap.Map) *httptest.Server {
	t.Helper()
	scans := ghscan.OpenStore(t.TempDir())
	b, _, _ := booktest.SetupWith(t, "../..", true, func(c *book.Config) { c.Branches = scans.Findings })
	f := func(id, cat, title, file string, line int, fix *finding.Fix) finding.Finding {
		return finding.Finding{ID: id, CheckID: finding.AICheckPrefix + cat + "." + id, CheckVersion: 1, Category: cat, Title: title, Origin: finding.OriginPreMerge, Weight: 0.8,
			Risk: title + " risk. More about it.", Fix: fix, Location: finding.Location{Repo: "acme/shop", Branch: "main", File: file, StartLine: line}}
	}
	draft := &finding.Fix{Kind: finding.FixAIDraft, Patch: "--- a\n+++ b\n"}
	guide := &finding.Fix{Kind: finding.FixGuidance, Guidance: "Decide."}
	if err := scans.Put(ghscan.Scan{Repo: "acme/shop", Branch: "main", At: time.Now(), Architecture: m, Findings: []finding.Finding{
		f("fb-up", "11", "Unbounded <uploads>", "server.py", 15, draft),
		f("fb-rate", "11", "No rate limit", "server.py", 1, guide),
		f("fb-plug", "21", "Plugin hides errors", "plugins/x.js", 3, draft),
		f("fb-test", "26", "Test never fails", "tests/test_a.py", 3, draft),
	}}); err != nil {
		t.Fatal(err)
	}
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Branches: &testScanner{store: scans}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func shopMap() *archmap.Map {
	return &archmap.Map{Version: 1,
		Nodes: []archmap.Node{{ID: "ui:", Tier: archmap.TierUI, Label: "pages"}, {ID: "entry:", Tier: archmap.TierEntry, Label: "API"}, {ID: "routes:up", Tier: archmap.TierRoutes, Label: "/upload"},
			{ID: "data:db", Tier: archmap.TierData, Label: "MongoDB"}, {ID: archmap.BuildNode, Tier: archmap.TierDelivery, Label: "Build tools"}, {ID: archmap.TestsNode, Tier: archmap.TierDelivery, Label: "Tests"}},
		Edges: []archmap.Edge{{From: "ui:", To: "entry:", Inferred: true}, {From: "entry:", To: "routes:up"}, {From: "routes:up", To: "data:db"}},
		Files: map[string]string{"server.py": "entry:", "plugins/x.js": archmap.BuildNode, "tests/test_a.py": archmap.TestsNode},
		Spans: []archmap.Span{{File: "server.py", From: 10, To: 20, Node: "routes:up"}},
		Claims: []archmap.Claim{{Aspect: "scalability", Text: "Big uploads stall everyone.", Findings: []string{"fb-up"}},
			{Aspect: "reliability", Text: "About a finding that is gone.", Findings: []string{"fb-gone"}}}}
}

func TestFindingsShowTheArchitecture(t *testing.T) {
	srv := archRig(t, shopMap())
	base := srv.URL + "/findings?repo=acme%2Fshop&branch=main"
	page := get(t, base)
	at := strings.Index(page, `id="architecture"`)
	if at < 0 || at > strings.Index(page, "Findings by language") {
		t.Fatal("the architecture comes before the at-a-glance cards")
	}
	for _, want := range []string{"Unbounded &lt;uploads&gt;", "2 findings in code that runs in production · 2 in build tools and tests", "Big uploads stall everyone.", "Plugin hides errors", `class="ln dot"`, "MongoDB"} {
		if !strings.Contains(page, want) {
			t.Errorf("today lacks %q", want)
		}
	}
	if strings.Contains(page, "finding that is gone") {
		t.Error("a sentence about a finding no longer open is still shown")
	}
	fixed := get(t, base+"&arch=fixed")
	for _, want := range []string{"Rate and size limits", "3 with a drafted code change", "1 guidance only, needing your design decision", "have not run on it yet"} {
		if !strings.Contains(fixed, want) {
			t.Errorf("with fixes lacks %q", want)
		}
	}
	// Choosing a part narrows the list to it and keeps the rest of the query.
	part := get(t, base+"&arch=fixed&part="+url.QueryEscape("routes:up"))
	if !strings.Contains(part, "1 matching finding<") || !strings.Contains(part, "Part: /upload") {
		t.Error("the list is not narrowed to the part")
	}
	if !strings.Contains(html.UnescapeString(part), "arch=fixed&branch=main&repo=acme%2Fshop#architecture") {
		t.Error("clearing the part keeps the view")
	}
	if p := get(t, base+"&part=nope"); !strings.Contains(p, "4 matching findings") {
		t.Error("an unknown part must not hide everything")
	}
	// Several repositories have no one architecture.
	if strings.Contains(get(t, srv.URL+"/findings"), `id="architecture"`) {
		t.Error("shown without a repository chosen")
	}
	if strings.Contains(get(t, srv.URL+"/api/scans"), "routes:up") {
		t.Error("the scan list must not carry every map")
	}
}

func TestOldScansAskForARescan(t *testing.T) {
	page := get(t, archRig(t, nil).URL+"/findings?repo=acme%2Fshop&branch=main")
	if !strings.Contains(page, "made before the architecture was recorded") || strings.Contains(page, "<svg class=\"amap\"") {
		t.Error("an older scan says how to get the diagram")
	}
}

func TestArchitectureFoldsWideTiers(t *testing.T) {
	m := &archmap.Map{Files: map[string]string{}}
	for _, n := range []string{"a", "b", "c", "d", "e", "f"} {
		m.Nodes = append(m.Nodes, archmap.Node{ID: "routes:" + n, Tier: archmap.TierRoutes, Label: "/" + n})
		m.Files[n+".py"] = "routes:" + n
	}
	var items []book.Item
	for _, n := range []string{"b", "c", "d", "e", "f"} {
		items = append(items, book.Item{Name: "x", Finding: finding.Finding{ID: n, Severity: "Low", Location: finding.Location{File: n + ".py", Branch: "main"}}})
	}
	a := buildArchitecture(&ghscan.Scan{Repo: "x/y", Branch: "main", Architecture: m}, items, nil, url.Values{"part": {"more:routes"}})
	n := 0
	for _, it := range items {
		if a.keep(it, "more:routes") {
			n++
		}
	}
	if len(a.Boxes) != 4 || a.Direct != 5 || n != 2 {
		t.Errorf("boxes %d, counted %d, in the folded box %d", len(a.Boxes), a.Direct, n)
	}
}

// The Report button's PDF carries the scan's map: the report of a scan with
// one is not the older scan's "scan again" page.
func TestReportCarriesTheArchitecture(t *testing.T) {
	size := func(m *archmap.Map) int {
		pdf := get(t, archRig(t, m).URL+"/scan/report?repo=acme/shop&branch=main")
		if !strings.HasPrefix(pdf, "%PDF-") {
			t.Fatalf("not a PDF: %.80s", pdf)
		}
		return strings.Count(pdf, "/Type /Page\n")
	}
	with, without := size(shopMap()), size(nil)
	if with <= without {
		t.Errorf("pages with the diagrams: %d, without: %d", with, without)
	}
}
