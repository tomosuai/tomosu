// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/ctxgraph"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
	"github.com/tomosuai/tomosu/engine/link"
)

type fixedGraph struct{ g *ctxgraph.Graph }

func (f fixedGraph) Graph() *ctxgraph.Graph { return f.g }

func demoGraph(findingID string, extraRepos int) *ctxgraph.Graph {
	ixs := []*indexer.Index{{Repo: "demo/shop", Commit: "abc", Files: []indexer.File{{Path: "app.py", Sites: []indexer.Site{
		{Kind: indexer.SiteFunction, Line: 60, Facts: map[string]any{"qualname": "checkout", "calls_local": []any{"app.py:charge"}}},
		{Kind: indexer.SiteFunction, Line: 70, Facts: map[string]any{"qualname": "charge"}},
	}}}}}
	for i := 0; i < extraRepos; i++ {
		ixs = append(ixs, &indexer.Index{Repo: "demo/r" + string(rune('a'+i))})
	}
	return ctxgraph.Build(ctxgraph.Input{
		Indexes:  ixs,
		Services: []graph.ServiceSummary{{ID: 7, Name: "shop", Env: "prod", Requests: 10, Code: graph.CodeStatus{Repo: "demo/shop", Commit: "abc"}}},
		Detail: func(int64) *graph.ServiceDetail {
			return &graph.ServiceDetail{Endpoints: []graph.OpView{{Name: "POST /checkout", Link: &link.Link{Repo: "demo/shop", File: "app.py", Symbol: "checkout", Confidence: 0.9}}},
				Dependencies: []graph.OpView{{Name: "POST", Peer: "payments", System: "http"}}}
		},
		Findings: []finding.Finding{{ID: findingID, CheckID: "01.retry-backoff", Severity: "Critical", Location: finding.Location{Repo: "demo/shop", File: "app.py", Symbol: "charge"}}},
	})
}

func TestContextGraphPage(t *testing.T) {
	h, err := Handler(Config{Runtime: reportRuntime{}, Token: testToken, Graph: fixedGraph{demoGraph("f-1", 6)}})
	if err != nil {
		t.Fatal(err)
	}
	// The default is the system map: business areas, services, dependencies;
	// no files or functions.
	page := getPage(t, h, "/graph")
	for _, want := range []string{"Context graph", `href="/graph"`, "System map", "business areas", ">Checkout<", "shop", "payments", `href="/graph?area=Checkout&amp;repo=demo%2Fshop"`,
		"Infrastructure", "Learning Signals", "Unlock to get this feature", "Showing 5 of 7 repositories", `<option value="demo/shop" selected>`, "services linked to code", "Cypher (Neo4j)"} {
		if !strings.Contains(page, want) {
			t.Errorf("system map lacks %q", want)
		}
	}
	if strings.Contains(page, "app.py:70") || strings.Contains(page, ">function") {
		t.Error("the system map shows no functions")
	}
	// Cards below the graph say what is in view, and the page refreshes
	// itself like Runtime.
	for _, want := range []string{"In this view", "Business areas", "Services", "Dependencies called", `data-autorefresh="15"`, "Live · updated"} {
		if !strings.Contains(page, want) {
			t.Errorf("system cards lack %q", want)
		}
	}
	// The window: zoom and full screen as icon buttons inside it
	// (console.js, no inline script).
	for _, want := range []string{`class="card gcanvas" data-graph`, `class="gview"`, `class="gtools"`, `class="gscroll"`, `aria-label="Zoom in"`, `aria-label="Zoom out"`,
		`aria-label="Fit to the window"`, `aria-label="Full screen"`} {
		if !strings.Contains(page, want) {
			t.Errorf("graph window lacks %q", want)
		}
	}
	if strings.Contains(page, `class="gfs-open">Full screen`) {
		t.Error("the toolbar uses icons, not text")
	}
	if js, _ := os.ReadFile("static/console.js"); !strings.Contains(string(js), "[data-graph]") || !strings.Contains(string(js), "__holdRefresh") {
		t.Error("console.js handles the graph window and holds the refresh in full screen")
	}
	// The console's Content-Security-Policy blocks inline handlers, so the
	// pickers submit through console.js (data-autosubmit), and a button.
	if strings.Contains(page, "onchange=") || !strings.Contains(page, "data-autosubmit") {
		t.Error("the pickers must not use inline handlers")
	}
	// An area: its endpoints, the functions behind them, a finding badge.
	area := getPage(t, h, "/graph?area=Checkout")
	for _, want := range []string{"POST /checkout", ">checkout<", ">charge<", "Functions with open findings", `class="gbadge`, `<a href="/graph?repo=demo%2Fshop">System</a>`, "<strong>Checkout</strong>"} {
		if !strings.Contains(area, want) {
			t.Errorf("area view lacks %q", want)
		}
	}
	if p := getPage(t, h, "/graph?focus=area%3ACheckout"); !strings.Contains(p, "<strong>Checkout</strong>") {
		t.Error("Jump to an area opens it")
	}
	// The code level, as before.
	code := getPage(t, h, "/graph?focus=svc%3A7")
	for _, want := range []string{"Open findings", "Handled by", "checkout (90%)", "demo/shop@abc", "01.retry-backoff"} {
		if !strings.Contains(code, want) {
			t.Errorf("code view lacks %q", want)
		}
	}
	// Picking a repository draws that repository's system map; an older
	// link that focused a repository does the same.
	for _, u := range []string{"/graph?repo=demo%2Fshop", "/graph?focus=repo%3Ademo%2Fshop"} {
		if p := getPage(t, h, u); !strings.Contains(p, "System map") || !strings.Contains(p, ">Checkout<") || !strings.Contains(p, `<option value="demo/shop" selected>`) {
			t.Errorf("%s: choosing a repository draws its system map", u)
		}
	}
	// Another repository shows only its own graph.
	if p := getPage(t, h, "/graph?repo=demo%2Fra"); strings.Contains(p, ">Checkout<") || !strings.Contains(p, `<option value="demo/ra" selected>`) {
		t.Error("each repository has its own graph")
	}
	// Clicking a node refocuses the graph on it.
	if p := getPage(t, h, "/graph?focus=fn%3Ademo%2Fshop%3Aapp.py%3Acharge&depth=1"); !strings.Contains(p, "app.py:70") || !strings.Contains(p, "Critical: open findings here") || !strings.Contains(p, `<a href="/graph?area=Checkout&amp;repo=demo%2Fshop">Checkout</a>`) {
		t.Error("focus on a function shows it with its finding and its area in the trail")
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	var g ctxgraph.Graph
	resp, _ := http.Get(srv.URL + "/api/graph?focus=svc:7&depth=2")
	if err := json.NewDecoder(resp.Body).Decode(&g); err != nil || len(g.Nodes) == 0 || len(g.Locked) != 4 {
		t.Fatalf("api: %v %+v", err, g)
	}
	for format, want := range map[string]string{"graphml": "<graphml", "cypher": "MERGE (n:Service"} {
		r, _ := http.Get(srv.URL + "/api/graph?format=" + format)
		b := readAll(r.Body)
		if !strings.Contains(b, want) || !strings.Contains(r.Header.Get("Content-Disposition"), "attachment") {
			t.Errorf("%s export: %.80s", format, b)
		}
	}
	for _, v := range []string{"view=system", "view=area&area=Checkout"} {
		var vg ctxgraph.Graph
		r, _ := http.Get(srv.URL + "/api/graph?" + v)
		if err := json.NewDecoder(r.Body).Decode(&vg); err != nil || len(vg.Nodes) == 0 {
			t.Errorf("api %s: %v", v, err)
		}
	}
	if r, _ := http.Get(srv.URL + "/api/graph?view=area&area=nope"); r.StatusCode != 404 {
		t.Errorf("unknown area: %d", r.StatusCode)
	}
	if r, _ := http.Get(srv.URL + "/api/graph?focus=nope"); r.StatusCode != 404 {
		t.Errorf("unknown focus: %d", r.StatusCode)
	}
	if r, _ := http.Get(srv.URL + "/api/graph?format=dot"); r.StatusCode != 400 {
		t.Errorf("bad format: %d", r.StatusCode)
	}
	unlock := getPage(t, h, "/graph/unlock?back=/graph")
	for _, want := range []string{"enterprise context graph", "Kubernetes, AWS and Terraform", "Continue with Google", "No source code"} {
		if !strings.Contains(unlock, want) {
			t.Errorf("unlock page lacks %q", want)
		}
	}
	if svc := getPage(t, h, "/services/7"); !strings.Contains(svc, "Open in Production Context Graph") && strings.Contains(svc, "What to fix") {
		t.Error("service page links to the graph")
	}
}

// Without a graph (scan, ui) the page and API are absent; the unlock page
// still explains the feature.
func TestNoGraphNoPage(t *testing.T) {
	h, _ := Handler(Config{Runtime: reportRuntime{}, Token: testToken})
	srv := httptest.NewServer(h)
	defer srv.Close()
	for _, p := range []string{"/graph", "/api/graph"} {
		if r, _ := http.Get(srv.URL + p); r.StatusCode != 404 {
			t.Errorf("%s without a graph: %d", p, r.StatusCode)
		}
	}
	if !strings.Contains(getPage(t, h, "/graph/unlock"), "enterprise context graph") {
		t.Error("unlock page")
	}
}

// The finding page shows how the finding connects to production.
func TestFindingConnects(t *testing.T) {
	b, _, _ := booktest.Setup(t, "../..", true)
	probe, _ := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken})
	ps := httptest.NewServer(probe)
	id := findingID(t, ps, "01.retry-backoff", "checkout")
	ps.Close()
	h, _ := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Graph: fixedGraph{demoGraph(id, 0)}})
	srv := httptest.NewServer(h)
	defer srv.Close()
	page := get(t, srv.URL+"/findings/"+id)
	for _, want := range []string{"How this connects", "charge", "POST /checkout", "shop", "Open in Production Context Graph", "Learning signals and the infrastructure"} {
		if !strings.Contains(page, want) {
			t.Errorf("finding page lacks %q", want)
		}
	}
}
