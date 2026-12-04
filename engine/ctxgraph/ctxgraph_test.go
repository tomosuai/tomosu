// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ctxgraph

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/link"
)

func shopIndex(repo string) *indexer.Index {
	return &indexer.Index{Repo: repo, Commit: "abc1234567890", Files: []indexer.File{
		{Path: "app.py", Language: "python", Sites: []indexer.Site{
			{Kind: indexer.SiteFunction, Line: 10, Facts: map[string]any{"qualname": "checkout", "route": map[string]any{"method": "POST", "path": "/checkout"}, "calls_local": []any{"app.py:charge"}}},
			{Kind: indexer.SiteFunction, Line: 30, Facts: map[string]any{"qualname": "charge", "effects": []any{"http"}}},
		}},
		{Path: "tests/test_app.py", Sites: []indexer.Site{{Kind: indexer.SiteFunction, Facts: map[string]any{"qualname": "test_x"}}}},
	}}
}

func input() Input {
	return Input{
		Indexes:  []*indexer.Index{shopIndex("acme/shop")},
		Services: []graph.ServiceSummary{{ID: 7, Name: "shop", Env: "prod", Requests: 100, Code: graph.CodeStatus{Indexed: true, Repo: "acme/shop", Commit: "abc1234"}}, {ID: 8, Name: "payments", Env: "prod"}},
		Detail: func(id int64) *graph.ServiceDetail {
			if id != 7 {
				return nil
			}
			return &graph.ServiceDetail{
				Endpoints:    []graph.OpView{{Name: "POST /checkout", Count: 90, Link: &link.Link{Repo: "acme/shop", File: "app.py", Symbol: "checkout", Method: "http.route", Confidence: 0.9}}},
				Dependencies: []graph.OpView{{Name: "POST", Peer: "payments", System: "http"}, {Name: "SELECT orders", System: "postgresql", Peer: "db:5432"}},
			}
		},
		Findings: []finding.Finding{
			{ID: "f1", CheckID: "01.retry-backoff", Severity: "Critical", Origin: finding.OriginBoth, Location: finding.Location{Repo: "acme/shop", File: "app.py", Symbol: "charge"}, Evidence: []finding.Evidence{{Service: "prod / shop"}}},
			{ID: "f2", CheckID: "x", Location: finding.Location{Repo: "acme/shop", File: "app.py", Symbol: "charge", Branch: "feature"}},
		},
		PRs: []fixpr.Record{{FindingID: "f1", Repo: "acme/shop", Number: 4, State: fixpr.StateOpen}},
	}
}

func TestBuildConnectsCodeAndProduction(t *testing.T) {
	g := Build(input())
	for _, id := range []string{RepoID("acme/shop"), FileID("acme/shop", "app.py"), FuncID("acme/shop", "app.py", "checkout"), ServiceID(7), EndpointID(7, "POST /checkout"), "dep:postgresql:db:5432", FindingID("f1"), "fix:f1"} {
		if g.Node(id) == nil {
			t.Errorf("missing node %s", id)
		}
	}
	if g.Node(FileID("acme/shop", "tests/test_app.py")) != nil || g.Node(FindingID("f2")) != nil {
		t.Error("test files and branch-scan findings stay out")
	}
	has := func(from, to, typ string) bool {
		for _, e := range g.Edges {
			if e.From == from && e.To == to && e.Type == typ {
				return true
			}
		}
		return false
	}
	checks := [][3]string{
		{ServiceID(7), RepoID("acme/shop"), Runs},
		{EndpointID(7, "POST /checkout"), FuncID("acme/shop", "app.py", "checkout"), HandledBy},
		{FuncID("acme/shop", "app.py", "checkout"), FuncID("acme/shop", "app.py", "charge"), Calls},
		{ServiceID(7), ServiceID(8), Calls}, // a dependency that is a known service
		{FindingID("f1"), FuncID("acme/shop", "app.py", "charge"), FoundIn},
		{FindingID("f1"), ServiceID(7), FiredOn},
		{FindingID("f1"), "fix:f1", FixedBy},
	}
	for _, c := range checks {
		if !has(c[0], c[1], c[2]) {
			t.Errorf("missing edge %v", c)
		}
	}
	if n := g.Node(FuncID("acme/shop", "app.py", "charge")); !n.Hot || n.Severity != "Critical" {
		t.Errorf("finding marks its function: %+v", n)
	}
	st := g.Stats()
	if st.Services != 2 || st.ServicesLinked != 1 || st.Endpoints != 1 || st.EndpointsLinked != 1 {
		t.Errorf("stats: %+v", st)
	}
	if g.DefaultFocus() != ServiceID(7) {
		t.Errorf("default focus: %s", g.DefaultFocus())
	}
	chain := g.Path("f1")
	var labels []string
	for _, n := range chain {
		labels = append(labels, n.Label)
	}
	if got := strings.Join(labels, " > "); !strings.HasPrefix(got, "01.retry-backoff > charge > POST /checkout > shop") {
		t.Errorf("path: %s", got)
	}
}

func TestFreeGraphShowsFiveRepositories(t *testing.T) {
	in := input()
	for i := 0; i < 7; i++ {
		in.Indexes = append(in.Indexes, shopIndex(fmt.Sprintf("acme/r%d", i)))
	}
	g := Build(in)
	if len(g.Repos) != FreeRepos || len(g.MoreRepos) != 3 {
		t.Fatalf("repos %v more %v", g.Repos, g.MoreRepos)
	}
	if g.Repos[0] != "acme/shop" {
		t.Errorf("the repository production runs comes first: %v", g.Repos)
	}
	if g.Node(RepoID("acme/r6")) != nil {
		t.Error("repositories beyond the free five are not in the graph")
	}
	in.Limit = -1
	if g := Build(in); len(g.Repos) != 8 || len(g.MoreRepos) != 0 {
		t.Errorf("no limit: %d", len(g.Repos))
	}
	if len(g.Locked) != 4 {
		t.Error("paid layers are listed as locked")
	}
}

func TestFocusAndExport(t *testing.T) {
	g := Build(input())
	f := g.Focus(ServiceID(7), 1, 2)
	// Two neighbours of the service, plus its finding's fix (findings and
	// fixes are always shown on nodes in view).
	if f == nil || f.Node(ServiceID(7)) == nil || len(f.Nodes) != 4 || f.More[ServiceID(7)] == 0 || f.Node("fix:f1") == nil {
		t.Fatalf("focus: %d nodes, more %v", len(f.Nodes), f.More)
	}
	if f.Node(FindingID("f1")) == nil {
		t.Errorf("findings are shown first: %+v", f.Nodes)
	}
	if g.Focus("nope", 2, 5) != nil {
		t.Error("unknown focus")
	}
	for _, format := range Formats {
		var b bytes.Buffer
		if err := g.Export(&b, format); err != nil || b.Len() == 0 {
			t.Fatalf("%s: %v", format, err)
		}
		if format == "cypher" && !strings.Contains(b.String(), "MERGE (a)-[:HANDLED_BY]->(b)") {
			t.Error("cypher has the edges")
		}
		if format == "graphml" && !strings.Contains(b.String(), `<edge id="e0"`) {
			t.Error("graphml has the edges")
		}
	}
	if err := g.Export(&bytes.Buffer{}, "dot"); err == nil {
		t.Error("unknown format")
	}
}
