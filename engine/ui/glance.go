// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"context"
	"net/url"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
)

// The findings "at a glance" row: findings by language, the categories with
// the most findings split by severity, and how many come with a code change.
// The Findings page shows it above the list and the Dashboard for the
// repository chosen there. Every part is a link that narrows the Findings
// list, so the row is a way in, not only a picture.

// glanceSeg is one part of a bar or one entry in a legend.
type glanceSeg struct {
	Key, Label, Class, Href string
	N, Pct                  int
	On                      bool
}

// glanceCat is one category row: its name, a bar as wide as its share of
// the largest category, split by severity.
type glanceCat struct {
	Key, Label, Href string
	N, Width         int
	Sev              []glanceSeg
	On               bool
}

// glance is the whole row.
type glance struct {
	Total int
	Langs []glanceSeg
	Cats  []glanceCat
	// MoreCats counts the categories beyond the ones shown.
	MoreCats int
	// Change and Guidance split findings by what accepting one gives: a
	// code change, or written guidance only.
	Change, Guidance int
	Sev              []glanceSeg
	// Lang and Cat are the filters in force, named for the chips.
	Lang, Cat string
	// Clear removes both filters.
	Clear string
}

// glanceLangOrder keeps each language's colour and place the same on every
// page, so "Go is green" holds wherever the bar appears.
var glanceLangOrder = []struct{ Key, Label string }{
	{"python", "Python"}, {"javascript", "JavaScript"}, {"typescript", "TypeScript"},
	{"go", "Go"}, {"rust", "Rust"}, {"java", "Java"}, {"sql", "SQL"},
	{"other", "Other"}, {"runtime", "Production only"},
}

// glanceMaxCats is how many category rows the card shows before "and N more".
const glanceMaxCats = 6

// langKey is the language filter value for a finding: the language of its
// file, "other" for a file in a language the console does not name, and
// "runtime" for a production signal not linked to any file.
func langKey(f finding.Finding) string {
	if f.Location.File == "" {
		return "runtime"
	}
	if l := language(f.Location.File); l != "" {
		return strings.ToLower(l)
	}
	return "other"
}

func langLabel(key string) string {
	for _, l := range glanceLangOrder {
		if l.Key == key {
			return l.Label
		}
	}
	return key
}

// glanceHref is the Findings list with one filter set (or cleared, when it
// is already the one in force), keeping every other choice on the page.
func glanceHref(base url.Values, key, val string) string {
	q := url.Values{}
	for k, vs := range base {
		q[k] = append([]string{}, vs...)
	}
	q.Del("page")
	if val == "" || q.Get(key) == val {
		q.Del(key)
	} else {
		q.Set(key, val)
	}
	if s := q.Encode(); s != "" {
		return "/findings?" + s
	}
	return "/findings"
}

func pctOf(n, total int) int {
	if total == 0 {
		return 0
	}
	return (n*100 + total/2) / total
}

// buildGlance summarises items. base holds the Findings list's current query
// (repository, view, origin…), which every link keeps; lang and cat are the
// language and category filters in force. Nil when there is nothing to show.
func buildGlance(items []book.Item, cats map[string]string, base url.Values, lang, cat string) *glance {
	if len(items) == 0 {
		return nil
	}
	g := &glance{Total: len(items)}
	byLang := map[string]int{}
	byCat := map[string]map[string]int{}
	catN := map[string]int{}
	bySev := map[string]int{}
	for _, it := range items {
		byLang[langKey(it.Finding)]++
		sev := strings.ToLower(it.Severity)
		bySev[sev]++
		c := it.Category
		if byCat[c] == nil {
			byCat[c] = map[string]int{}
		}
		byCat[c][sev]++
		catN[c]++
		if it.Fix.HasChange() {
			g.Change++
		} else {
			g.Guidance++
		}
	}
	for _, l := range glanceLangOrder {
		if n := byLang[l.Key]; n > 0 {
			g.Langs = append(g.Langs, glanceSeg{Key: l.Key, Label: l.Label, Class: "lg-" + l.Key, N: n,
				Pct: pctOf(n, g.Total), On: lang == l.Key, Href: glanceHref(base, "lang", l.Key)})
		}
	}
	keys := make([]string, 0, len(catN))
	for k := range catN {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if catN[keys[i]] != catN[keys[j]] {
			return catN[keys[i]] > catN[keys[j]]
		}
		return keys[i] < keys[j]
	})
	// The category in force stays visible even when it is not in the top
	// rows, so its chip and its row agree.
	if cat != "" {
		for i, k := range keys {
			if k == cat && i >= glanceMaxCats {
				keys = append([]string{k}, append(keys[:i:i], keys[i+1:]...)...)
				break
			}
		}
	}
	top := 0
	for i, k := range keys {
		if i >= glanceMaxCats {
			g.MoreCats = len(keys) - glanceMaxCats
			break
		}
		if catN[k] > top {
			top = catN[k]
		}
		row := glanceCat{Key: k, Label: catLabel(k, cats), N: catN[k], On: cat == k, Href: glanceHref(base, "cat", k)}
		for _, s := range []string{"critical", "high", "low"} {
			if n := byCat[k][s]; n > 0 {
				row.Sev = append(row.Sev, glanceSeg{Key: s, Class: "sev-" + s, N: n, Pct: pctOf(n, catN[k])})
			}
		}
		g.Cats = append(g.Cats, row)
	}
	for i := range g.Cats {
		g.Cats[i].Width = pctOf(g.Cats[i].N, top)
		if g.Cats[i].Width < 4 {
			g.Cats[i].Width = 4 // a sliver is still visible and clickable
		}
	}
	for _, s := range []struct{ Key, Label string }{{"critical", "Critical"}, {"high", "High"}, {"low", "Low"}} {
		if n := bySev[s.Key]; n > 0 {
			g.Sev = append(g.Sev, glanceSeg{Key: s.Key, Label: s.Label, Class: "sev-" + s.Key, N: n,
				Pct: pctOf(n, g.Total), On: base.Get("sev") == s.Key, Href: glanceHref(base, "sev", s.Key)})
		}
	}
	if lang != "" {
		g.Lang = langLabel(lang)
	}
	if cat != "" {
		g.Cat = catLabel(cat, cats)
	}
	noFilter := url.Values{}
	for k, vs := range base {
		noFilter[k] = vs
	}
	noFilter.Del("lang")
	noFilter.Del("cat")
	g.Clear = glanceHref(noFilter, "", "")
	return g
}

// catLabel names a category: its catalogue name, or its id when the
// catalogue has none.
func catLabel(id string, cats map[string]string) string {
	if n := cats[id]; n != "" {
		return n
	}
	if id == "" {
		return "Uncategorised"
	}
	return "Category " + id
}

// keepGlance reports whether an item passes the language and category
// filters.
func keepGlance(it book.Item, lang, cat string) bool {
	return (lang == "" || langKey(it.Finding) == lang) && (cat == "" || it.Category == cat)
}

// dashGlance is the row for the Dashboard: open findings, in the repository
// chosen there (or all of them).
func (s *server) dashGlance(ctx context.Context, repo string) *glance {
	if s.cfg.Recs == nil {
		return nil
	}
	items, err := s.cfg.Recs.List(ctx, book.Filter{View: "open"})
	if err != nil {
		return nil
	}
	base := url.Values{}
	if repo != "" {
		var kept []book.Item
		for _, it := range items {
			if it.Location.Repo == repo || strings.HasSuffix(repo, "/"+it.Location.Repo) {
				kept = append(kept, it)
			}
		}
		items = kept
		// The Findings list filters by the repository as findings name it,
		// which can be shorter than the dashboard's (owner/name vs name).
		if len(items) > 0 {
			repo = items[0].Location.Repo
		}
		base.Set("repo", repo)
	}
	return buildGlance(items, s.categoryNames(), base, "", "")
}

const glanceHTML = `{{define "glance"}}<style>
.glance{display:grid;grid-template-columns:repeat(auto-fit,minmax(260px,1fr));gap:12px;margin:12px 0 16px}
.glance .gcard{background:var(--card);border:1px solid var(--line);border-radius:12px;padding:14px 16px;min-width:0}
.glance h3{margin:0 0 10px;font-size:14px;font-weight:600}
.glance .gbar{display:flex;gap:2px;height:10px;border-radius:5px;overflow:hidden;background:var(--line)}
.glance .gbar a{display:block;min-width:3px}
.glance .gbar a.on,.glance .grow.on .gtrack{outline:2px solid var(--fg);outline-offset:-2px}
.glance .glegend{display:flex;flex-wrap:wrap;gap:6px 14px;margin-top:10px;font-size:13px}
.glance .glegend a{color:inherit;text-decoration:none;white-space:nowrap}.glance .glegend a:hover{text-decoration:underline}
.glance .glegend a.on{font-weight:600}
.glance .glegend i{display:inline-block;width:9px;height:9px;border-radius:50%;margin-right:6px;vertical-align:0}
.glance .glegend .muted{font-weight:400}
.glance .grow{display:block;color:inherit;text-decoration:none;margin-bottom:8px}
.glance .grow:hover .gname{text-decoration:underline}
.glance .ghead{display:flex;justify-content:space-between;gap:8px;font-size:13px;margin-bottom:3px}
.glance .gname{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;min-width:0}
.glance .grow.on .gname{font-weight:600}
.glance .gtrack{display:flex;gap:1px;height:6px;border-radius:3px;overflow:hidden}
.glance .gtrack span{display:block;min-width:2px}
.glance .gbig{font-size:28px;font-weight:700;line-height:1.1}
.glance .gsplit{display:grid;grid-template-columns:auto 1fr;gap:4px 10px;margin-top:10px;font-size:13px}
.glance .gsplit b{text-align:right}
.glance .gchips{display:flex;flex-wrap:wrap;gap:6px;align-items:center;margin:-4px 0 12px;font-size:13px}
.glance .sev-critical{background:var(--sev-critical)}.glance .sev-high{background:var(--sev-high)}.glance .sev-low{background:var(--sev-low)}
.glance .lg-python{background:#3b7bd4}.glance .lg-javascript{background:#d9a514}.glance .lg-typescript{background:#2f9bb3}.glance .lg-go{background:#2fa36b}
.glance .lg-rust{background:#c4632d}.glance .lg-java{background:#9a5bc6}.glance .lg-sql{background:#7a8794}.glance .lg-other{background:#b9a27a}.glance .lg-runtime{background:#8f96a3}
</style>
<div class="glance" aria-label="Findings at a glance">
<div class="gcard"><h3>Findings by language</h3>
<div class="gbar" role="img" aria-label="{{range $i, $l := .Langs}}{{if $i}}, {{end}}{{.Label}} {{.Pct}}%{{end}}">{{range .Langs}}<a class="{{.Class}}{{if .On}} on{{end}}" style="flex:{{.N}} 1 0" href="{{.Href}}" title="{{.Label}}: {{.N}} ({{.Pct}}%)"></a>{{end}}</div>
<div class="glegend">{{range .Langs}}<a href="{{.Href}}"{{if .On}} class="on"{{end}}><i class="{{.Class}}"></i>{{.Label}} <span class="muted">{{.Pct}}% ({{.N}})</span></a>{{end}}</div></div>
<div class="gcard"><h3>Top categories</h3>
{{range .Cats}}<a class="grow{{if .On}} on{{end}}" href="{{.Href}}" title="{{.Label}}: {{.N}}"><div class="ghead"><span class="gname">{{.Label}}</span><span class="muted">{{.N}}</span></div>
<div class="gtrack" style="width:{{.Width}}%">{{range .Sev}}<span class="{{.Class}}" style="flex:{{.N}} 1 0" title="{{.N}} {{.Key}}"></span>{{end}}</div></a>{{end}}
{{if .MoreCats}}<div class="muted" style="font-size:12px">and {{.MoreCats}} more categor{{if eq .MoreCats 1}}y{{else}}ies{{end}}</div>{{end}}</div>
<div class="gcard"><h3>Total findings</h3><div class="gbig">{{.Total}}</div>
<div class="gbar" style="margin-top:8px" role="img" aria-label="By severity: {{range $i, $s := .Sev}}{{if $i}}, {{end}}{{.Label}} {{.N}}{{end}}">{{range .Sev}}<a class="{{.Class}}{{if .On}} on{{end}}" style="flex:{{.N}} 1 0" href="{{.Href}}" title="{{.Label}}: {{.N}}"></a>{{end}}</div>
<div class="glegend">{{range .Sev}}<a href="{{.Href}}"{{if .On}} class="on"{{end}}><i class="{{.Class}}"></i>{{.Label}} <span class="muted">{{.N}}</span></a>{{end}}</div>
<div class="gsplit"><b>{{.Change}}</b><span>with a code change</span><b>{{.Guidance}}</b><span>guidance only</span></div></div>
</div>
{{if or .Lang .Cat}}<div class="gchips">{{with .Lang}}<span class="chip">Language: {{.}}</span>{{end}}{{with .Cat}}<span class="chip">Category: {{.}}</span>{{end}}<a href="{{.Clear}}">Clear ×</a></div>{{end}}
{{end}}`
