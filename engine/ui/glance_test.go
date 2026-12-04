// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"bytes"
	"net/url"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
)

func glanceItem(file, cat, sev string, fix *finding.Fix) book.Item {
	return book.Item{Finding: finding.Finding{ID: file + cat + sev, Category: cat, Severity: sev, Fix: fix,
		Location: finding.Location{Repo: "shop", File: file}}}
}

func glanceItems() []book.Item {
	change := &finding.Fix{Kind: finding.FixTemplate, Patch: "--- a\n+++ b\n"}
	return []book.Item{
		glanceItem("api/orders.py", "01", "Critical", change),
		glanceItem("api/pay.py", "22", "High", nil),
		glanceItem("svc/main.go", "01", "Low", change),
		glanceItem("svc/db.go", "13", "High", nil),
		glanceItem("svc/db.go", "13", "Low", nil),
		glanceItem("web/app.ts", "18", "High", nil),
		glanceItem("migrations/0002.sql", "13", "Critical", nil),
	}
}

func TestBuildGlanceCounts(t *testing.T) {
	g := buildGlance(glanceItems(), map[string]string{"01": "Stability", "13": "Database performance"},
		url.Values{"repo": {"shop"}, "view": {"open"}}, "", "")
	if g == nil || g.Total != 7 {
		t.Fatalf("total: %+v", g)
	}
	langs := map[string]int{}
	pct := 0
	for _, l := range g.Langs {
		langs[l.Label] = l.N
		pct += l.Pct
	}
	want := map[string]int{"Python": 2, "Go": 3, "TypeScript": 1, "SQL": 1}
	for k, n := range want {
		if langs[k] != n {
			t.Errorf("%s: got %d, want %d (%v)", k, langs[k], n, langs)
		}
	}
	if pct < 98 || pct > 102 {
		t.Errorf("language shares add up to %d%%", pct)
	}
	// Languages keep a fixed order (and colour): Python before Go before SQL.
	if g.Langs[0].Label != "Python" || g.Langs[len(g.Langs)-1].Label != "SQL" {
		t.Errorf("order: %+v", g.Langs)
	}
	if g.Cats[0].Key != "13" || g.Cats[0].N != 3 || g.Cats[0].Width != 100 || g.Cats[0].Label != "Database performance" {
		t.Errorf("top category: %+v", g.Cats[0])
	}
	if g.Cats[len(g.Cats)-1].Label != "Category 22" {
		t.Errorf("a category with no name is named by its id: %+v", g.Cats)
	}
	if g.Change != 2 || g.Guidance != 5 {
		t.Errorf("change %d, guidance %d", g.Change, g.Guidance)
	}
	if g.Sev[0].Label != "Critical" || g.Sev[0].N != 2 {
		t.Errorf("severity: %+v", g.Sev)
	}
}

func TestGlanceLinksKeepTheViewAndToggle(t *testing.T) {
	base := url.Values{"repo": {"shop"}, "view": {"open"}, "page": {"3"}, "lang": {"go"}}
	g := buildGlance(glanceItems(), nil, base, "go", "")
	for _, l := range g.Langs {
		u, _ := url.Parse(l.Href)
		q := u.Query()
		if u.Path != "/findings" || q.Get("repo") != "shop" || q.Get("view") != "open" || q.Has("page") {
			t.Errorf("%s: %s", l.Label, l.Href)
		}
		switch l.Key {
		case "go":
			if !l.On || q.Has("lang") {
				t.Errorf("the language in force is marked and its link clears it: %+v", l)
			}
		case "python":
			if l.On || q.Get("lang") != "python" {
				t.Errorf("python: %+v", l)
			}
		}
	}
	if g.Lang != "Go" || strings.Contains(g.Clear, "lang=") || !strings.Contains(g.Clear, "repo=shop") {
		t.Errorf("chip %q, clear %q", g.Lang, g.Clear)
	}
}

func TestGlanceFilterAndRuntimeOnly(t *testing.T) {
	items := append(glanceItems(), book.Item{Finding: finding.Finding{ID: "rt", Category: "R11", Severity: "High"}})
	var kept int
	for _, it := range items {
		if keepGlance(it, "go", "13") {
			kept++
		}
	}
	if kept != 2 {
		t.Errorf("Go findings in category 13: %d", kept)
	}
	g := buildGlance(items, nil, url.Values{}, "", "")
	last := g.Langs[len(g.Langs)-1]
	if last.Key != "runtime" || last.Label != "Production only" || last.N != 1 {
		t.Errorf("a signal with no file is production only: %+v", last)
	}
	if buildGlance(nil, nil, url.Values{}, "", "") != nil {
		t.Error("nothing to show is nil")
	}
}

func TestGlanceChosenCategoryStaysVisible(t *testing.T) {
	var items []book.Item
	for i, c := range []string{"01", "02", "10", "11", "12", "13", "17"} {
		for n := 0; n <= 7-i; n++ {
			items = append(items, glanceItem("a.py", c, "Low", nil))
		}
	}
	g := buildGlance(items, nil, url.Values{}, "", "17")
	if len(g.Cats) != glanceMaxCats || g.MoreCats != 1 {
		t.Fatalf("rows %d, more %d", len(g.Cats), g.MoreCats)
	}
	found := false
	for _, c := range g.Cats {
		found = found || (c.Key == "17" && c.On)
	}
	if !found {
		t.Errorf("the chosen category is shown: %+v", g.Cats)
	}
}

func TestGlanceRenders(t *testing.T) {
	g := buildGlance(glanceItems(), nil, url.Values{"view": {"open"}}, "go", "")
	var b bytes.Buffer
	if err := pageTmpl.ExecuteTemplate(&b, "glance", g); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"Findings by language", "Top categories", "Total findings", "lg-go on",
		"Go <span class=\"muted\">43% (3)</span>", "Language: Go", "with a code change"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
}
