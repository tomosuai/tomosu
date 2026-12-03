// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ctxgraph

import (
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/link"
)

func TestAreaWords(t *testing.T) {
	for in, want := range map[string]string{"POST /checkout": "checkout", "GET /api/v1/orders/{id}": "orders", "/": "", "GET /quote/{sku}": "quote"} {
		if got := fromRoute(in); got != want {
			t.Errorf("fromRoute(%q) = %q", in, got)
		}
	}
	for in, want := range map[string]string{"src/payments/stripe.py": "payments", "billing.py": "billing", "app.py": "", "app/orders/views.py": "orders"} {
		if got := fromPath(in); got != want {
			t.Errorf("fromPath(%q) = %q", in, got)
		}
	}
	if kindOf("Health") != Platform || kindOf("Auth") != Supporting || kindOf("Checkout") != Core {
		t.Error("kinds")
	}
}

func shop() Input {
	fn := func(q string, line int, extra map[string]any) indexer.Site {
		f := map[string]any{"qualname": q}
		for k, v := range extra {
			f[k] = v
		}
		return indexer.Site{Kind: indexer.SiteFunction, Line: line, Facts: f}
	}
	ix := &indexer.Index{Repo: "acme/shop", Commit: "c1", Files: []indexer.File{
		{Path: "app.py", Sites: []indexer.Site{
			fn("checkout", 10, map[string]any{"route": map[string]any{"method": "POST", "path": "/checkout"}, "calls_local": []any{"app.py:charge", "app.py:get_cached"}}),
			fn("orders", 20, map[string]any{"route": map[string]any{"method": "GET", "path": "/orders"}, "calls_local": []any{"app.py:get_cached"}, "effects": []any{"db"}}),
			fn("health", 30, map[string]any{"route": map[string]any{"method": "GET", "path": "/health"}}),
			fn("charge", 40, map[string]any{"effects": []any{"http"}}),
			fn("get_cached", 50, map[string]any{"effects": []any{"cache"}}),
		}},
		{Path: "payments/refunds.py", Sites: []indexer.Site{fn("refund", 5, map[string]any{"effects": []string{"http"}})}},
	}}
	return Input{Indexes: []*indexer.Index{ix},
		Services: []graph.ServiceSummary{{ID: 1, Name: "shop", Requests: 100, Code: graph.CodeStatus{Repo: "acme/shop"}}},
		Detail: func(int64) *graph.ServiceDetail {
			return &graph.ServiceDetail{Endpoints: []graph.OpView{
				{Name: "POST /checkout", Count: 60, ErrorRate: 0.1, Link: &link.Link{Repo: "acme/shop", File: "app.py", Symbol: "checkout"}},
				{Name: "GET /orders", Count: 30, Link: &link.Link{Repo: "acme/shop", File: "app.py", Symbol: "orders"}},
				{Name: "GET /health", Count: 10, Link: &link.Link{Repo: "acme/shop", File: "app.py", Symbol: "health"}},
			}, Dependencies: []graph.OpView{{Name: "POST", Peer: "payments.example", System: "http", Count: 60}, {Name: "SELECT", Peer: "db", System: "postgresql", Count: 30}}}
		}}
}

func TestAreasFromRoutesFoldersAndCallers(t *testing.T) {
	g := Build(shop())
	areas, of := g.Areas()
	want := map[string]string{
		FuncID("acme/shop", "app.py", "checkout"):            "Checkout",
		FuncID("acme/shop", "app.py", "charge"):              "Checkout", // only checkout calls it
		FuncID("acme/shop", "app.py", "get_cached"):          sharedArea, // two areas call it
		FuncID("acme/shop", "payments/refunds.py", "refund"): "Payments", // folder
		EndpointID(1, "GET /health"):                         "Health",
	}
	for id, a := range want {
		if of[id] != a {
			t.Errorf("%s: area %q, want %q", id, of[id], a)
		}
	}
	if a := areas["Checkout"]; a == nil || a.Kind != Core || a.Requests != 60 || len(a.Services) != 1 || !contains(a.Uses, "External APIs") {
		t.Errorf("checkout: %+v", a)
	}
	if areas["Health"].Kind != Platform {
		t.Error("health is platform")
	}
}

func TestSystemMapIsCompact(t *testing.T) {
	g := Build(shop())
	m := g.SystemMap()
	types := map[string]int{}
	for _, n := range m.Nodes {
		types[n.Type]++
		if n.Type == Function || n.Type == File {
			t.Fatalf("no code in the system map: %+v", n)
		}
	}
	if types[AreaNode] < 3 || types[Service] != 1 || types[Dependency] != 2 {
		t.Fatalf("system map: %v", types)
	}
	if m.Node(AreaID("Platform")) == nil || m.Node(AreaID("Health")) != nil {
		t.Error("platform areas fold into one box")
	}
	// Areas link to the service, the service to its dependencies, once each.
	n := 0
	for _, e := range m.Edges {
		if e.From == ServiceID(1) && e.Type == Calls {
			n++
		}
	}
	if n != 2 {
		t.Errorf("service edges: %d", n)
	}

	// Without telemetry, areas point at the kinds of dependency in code.
	code := Build(Input{Indexes: shop().Indexes})
	cm := code.SystemMap()
	if cm.Node("kind:external apis") == nil || cm.Node("kind:databases") == nil {
		t.Errorf("code-only system map: %+v", cm.Nodes)
	}
}

func TestAreaViewAndOverrides(t *testing.T) {
	g := Build(shop())
	v := g.AreaView("checkout")
	if v == nil || v.Node(EndpointID(1, "POST /checkout")) == nil || v.Node(FuncID("acme/shop", "app.py", "charge")) == nil || v.Node("kind:external apis") == nil {
		t.Fatalf("area view: %+v", v)
	}
	if v.Node(EndpointID(1, "GET /orders")) != nil {
		t.Error("other areas stay out")
	}
	if g.AreaView("nope") != nil {
		t.Error("unknown area")
	}
	if p := g.AreaView("Platform"); p == nil || p.Node(EndpointID(1, "GET /health")) == nil {
		t.Error("the Platform box opens its areas")
	}
	in := shop()
	in.Areas = Overrides{"Payments": {"/checkout", "payments/"}, "Fulfilment": {"orders"}}
	g2 := Build(in)
	areas, _ := g2.Areas()
	if areas["Payments"] == nil || areas["Checkout"] != nil || areas["Fulfilment"] == nil || len(areas["Payments"].Endpoints) != 1 {
		var names []string
		for n := range areas {
			names = append(names, n)
		}
		t.Errorf("overrides: %s", strings.Join(names, ", "))
	}
}
