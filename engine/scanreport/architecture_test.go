// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package scanreport

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/archmap"
)

func archSample() Input {
	in := sample()
	in.Architecture = &archmap.Map{Version: 1,
		Nodes: []archmap.Node{{ID: "e", Tier: archmap.TierEntry, Label: "API"}, {ID: "r", Tier: archmap.TierRoutes, Label: "/checkout"}, {ID: "c", Tier: archmap.TierCode, Label: "catalogue"},
			{ID: "d", Tier: archmap.TierData, Label: "Database"}, {ID: archmap.BuildNode, Tier: archmap.TierDelivery, Label: "Build tools"}},
		Edges: []archmap.Edge{{From: "e", To: "r"}, {From: "r", To: "c", Inferred: true}, {From: "e", To: "d"}},
		Files: map[string]string{"app.py": "e", "services/catalogue/cache.py": "c", "worker.py": archmap.BuildNode},
		Spans: []archmap.Span{{File: "app.py", From: 60, To: 80, Node: "r"}}}
	return in
}

func TestReportShowsTheArchitectureTodayAndFixed(t *testing.T) {
	var b bytes.Buffer
	if err := Write(&b, archSample()); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("SCANREPORT_OUT") != "" {
		_ = os.WriteFile(os.Getenv("SCANREPORT_OUT"), b.Bytes(), 0o600)
	}
	txt := text(t, b.Bytes())
	last := 0
	for _, want := range []string{"What this means for your architecture", "Scalability", "Reliability", "(Today)", "Retry repeats payments", "With the fixes", "Safe partial failures", "Problem categories"} {
		i := strings.Index(txt[last:], want)
		if i < 0 {
			t.Fatalf("%q is missing, or out of order", want)
		}
		last += i
	}
	for _, want := range []string{"/checkout", "catalogue", "Build tools", "3 findings in code that runs in production; 1 in build tools and tests", "Fallback emits no signal", "Code change drafted", "have not run on it yet"} {
		if !strings.Contains(txt, want) {
			t.Errorf("report lacks %q", want)
		}
	}
	if strings.Contains(txt, "PRO-SECRET") {
		t.Error("Pro detection detail in the diagrams")
	}
}

func TestReportOfAnOlderScanAsksForARescan(t *testing.T) {
	var b bytes.Buffer
	if err := Write(&b, sample()); err != nil {
		t.Fatal(err)
	}
	if txt := text(t, b.Bytes()); !strings.Contains(txt, "made before the architecture was recorded") || strings.Contains(txt, "With the fixes") {
		t.Error("an older scan says how to get the diagrams")
	}
	in := sample()
	in.Runtime = &Runtime{Service: "shop"}
	b.Reset()
	if err := Write(&b, in); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text(t, b.Bytes()), "for your architecture") {
		t.Error("a runtime report has no branch scan to draw")
	}
}

// Every tier full, with every box as tall as it gets, still fits its page.
func TestTallArchitectureFitsAPage(t *testing.T) {
	in := archSample()
	m := &archmap.Map{Files: map[string]string{}}
	base := in.Findings[0]
	in.Findings = nil
	for _, tier := range []string{archmap.TierUI, archmap.TierEntry, archmap.TierRoutes, archmap.TierCode, archmap.TierData, archmap.TierDelivery} {
		for i := 0; i < 5; i++ {
			id := fmt.Sprintf("%s%d", tier, i)
			m.Nodes = append(m.Nodes, archmap.Node{ID: id, Tier: tier, Label: id})
			m.Files[id] = id
			for j := 0; j < 5; j++ {
				f := base
				f.ID, f.CheckID, f.Title = fmt.Sprint(id, j), fmt.Sprint("ai.", j), fmt.Sprint("Finding ", j)
				f.Location.File = id
				in.Findings = append(in.Findings, f)
			}
		}
	}
	in.Architecture = m
	var b bytes.Buffer
	if err := Write(&b, in); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("SCANREPORT_TALL") != "" {
		_ = os.WriteFile(os.Getenv("SCANREPORT_TALL"), b.Bytes(), 0o600)
	}
	// Text() never breaks a page, so nothing may be drawn below its edge.
	for _, l := range strings.Split(text(t, b.Bytes()), "\n") {
		var x, y float64
		if n, _ := fmt.Sscanf(l, "BT %f %f Td", &x, &y); n == 2 && y < 0 {
			t.Fatalf("drawn off the page: %s", l)
		}
	}
}
