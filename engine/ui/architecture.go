// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// What the findings mean for the system: the scanned repository's
// architecture with its open findings on it, today and with their fixes, and
// what they do to scalability and reliability. The Findings page shows it for
// one repository's branch, above the at-a-glance row. The map comes from the
// scan (package archmap); this file places the findings, folds the map to
// what fits a page, and draws it on the server, so it needs no script.

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/archmap"
	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/ghscan"
)

// Drawing sizes, in SVG units.
const (
	archPerTier = 4 // boxes in a row; the rest are folded into the last one
	archBoxW    = 246
	archGapX    = 18
	archLeft    = 112 // room for the tier names
	archGapY    = 44
	archHead    = 48 // a box's title and second line
	archChipH   = 21
	archChips   = 3
)

var archTiers = []struct{ Key, Label string }{
	{archmap.TierUI, "User interface"}, {archmap.TierEntry, "API"}, {archmap.TierRoutes, "Routes"},
	{archmap.TierCode, "Code"}, {archmap.TierData, "Data & services"}, {archmap.TierDelivery, "Build & release"},
}

// archTrait is what a category's findings bear on, and what fixing them adds.
type archTrait struct {
	scale, rely bool
	fixed       string
}

// archTraits covers the categories with a clear answer. The rest are about
// reliability and are named by their category.
var archTraits = map[string]archTrait{
	"01": {true, true, "Timeouts and retries"}, "02": {false, true, "Better visibility"}, "04": {false, true, "Data checked once, written once"},
	"06": {true, false, "Bounded resource use"}, "07": {false, true, "Inputs checked"}, "08": {false, true, "Safe shared state"},
	"10": {false, true, "Clear error messages"}, "11": {true, false, "Rate and size limits"}, "12": {true, true, "Messages not lost"},
	"13": {true, false, "Efficient queries"}, "15": {true, true, "Bounded inputs"}, "16": {false, true, "Checked arithmetic"},
	"17": {false, true, "Dependable waits"}, "18": {true, true, "Safe concurrency"}, "19": {true, false, "Quotas released"},
	"20": {true, true, "Safe coordination"}, "21": {false, true, "Errors handled correctly"}, "22": {false, true, "Safe partial failures"},
	"23": {true, true, "Resources released"}, "24": {true, true, "Cache fails safely"}, "26": {false, true, "Tests catch the fault"},
	"27": {false, true, "Failures logged"}, "A21": {true, false, "Cost limits"},
}

func traitOf(cat string, cats map[string]string) archTrait {
	if t, ok := archTraits[cat]; ok {
		return t
	}
	return archTrait{rely: true, fixed: catLabel(cat, cats)}
}

type archChip struct {
	Text, Full, Class, Mark string
	Y                       int
}

type archBox struct {
	ID, Label, Sub, Class, Href, Title string
	X, Y, W, H                         int
	On                                 bool
	Chips                              []archChip
	More                               string
	MoreY                              int
	items                              []book.Item
	node                               archmap.Node
}

type archRow struct {
	Label string
	Y     int
}

type archLine struct {
	D        string
	Inferred bool
	Quiet    bool // between parts with no findings
	Rail     bool
}

// archPoint is one sentence of the summary.
type archPoint struct {
	Lead, Text, Href string
	Detail           string
	Indirect         bool
}

type archAspect struct {
	Title, Empty string
	N            int
	Points       []archPoint
}

// architecture is the whole section.
type architecture struct {
	Repo, Branch string
	// Rescan is set when the scan was made before maps were kept.
	Rescan string
	Fixed  bool
	Today  string // links to the two views
	After  string
	W, H   int
	Rows   []archRow
	Lines  []archLine
	Boxes  []*archBox
	// Direct findings are in code that runs in production; Indirect ones
	// reach it through releases; Unplaced are in no component of the map.
	Direct, Indirect, Unplaced int
	Drafted, Guidance          int
	Aspects                    []archAspect
	ByModel                    bool
	Dotted                     bool
	Part, Clear                string // the component chosen, if any
	of                         map[string]string
}

// keep reports whether an item is in the component chosen.
func (a *architecture) keep(it book.Item, part string) bool {
	return a == nil || a.Part == "" || a.of[it.ID] == part
}

// archScan is the newest scan the person may see of the branch on the page:
// the branch asked for, or the repository's only scanned one.
func (s *server) archScan(ctx context.Context, repo, branch string) *ghscan.Scan {
	if repo == "" || s.cfg.Branches == nil {
		return nil
	}
	var found *ghscan.Scan
	for _, x := range s.cfg.Branches.Scans() { // newest first
		if x.Repo != repo || (branch != "" && x.Branch != branch) {
			continue
		}
		if found == nil {
			x := x
			found = &x
		} else if x.Branch != found.Branch {
			return nil // several branches: the person picks one
		}
	}
	if found == nil || !s.canReadScan(ctx, found) {
		return nil
	}
	return found
}

func archHref(base url.Values, set map[string]string) string {
	q := url.Values{}
	for k, v := range base {
		q[k] = v
	}
	for _, k := range []string{"page", "done"} {
		q.Del(k)
	}
	for k, v := range set {
		if v == "" {
			q.Del(k)
		} else {
			q.Set(k, v)
		}
	}
	return "/findings?" + q.Encode() + "#architecture"
}

// buildArchitecture places items on the scan's map. base is the page's query,
// which every link keeps. Nil when there is nothing to show.
func buildArchitecture(sc *ghscan.Scan, items []book.Item, cats map[string]string, base url.Values) *architecture {
	if sc == nil {
		return nil
	}
	a := &architecture{Repo: sc.Repo, Branch: sc.Branch, of: map[string]string{}}
	if sc.Architecture == nil {
		if len(items) == 0 {
			return nil
		}
		q := url.Values{"repo": {sc.Repo}, "branch": {sc.Branch}}
		if sc.Visibility == "public" && sc.Host == "" {
			q = url.Values{"public": {sc.Repo}}
		}
		a.Rescan = "/scan?" + q.Encode()
		return a
	}
	m := sc.Architecture
	a.Fixed = base.Get("arch") == "fixed"
	a.Today, a.After = archHref(base, map[string]string{"arch": ""}), archHref(base, map[string]string{"arch": "fixed"})

	on := map[string][]book.Item{}
	live := map[string]book.Item{}
	for _, it := range items {
		if it.Location.Branch != sc.Branch || it.Location.Host != sc.Host {
			a.Unplaced++
			continue
		}
		n := m.Node(m.Place(it.Location.File, it.Location.StartLine))
		if n == nil {
			a.Unplaced++
			continue
		}
		on[n.ID] = append(on[n.ID], it)
		live[it.ID] = it
		if n.Tier == archmap.TierDelivery {
			a.Indirect++
		} else {
			a.Direct++
		}
		if it.Fix.HasChange() {
			a.Drafted++
		} else {
			a.Guidance++
		}
	}

	part := base.Get("part")
	fold := map[string]string{} // component → the box it is drawn in
	y := 8
	for _, t := range archTiers {
		var ns []archmap.Node
		for _, n := range m.Nodes {
			if n.Tier == t.Key {
				ns = append(ns, n)
			}
		}
		if len(ns) == 0 {
			continue
		}
		sort.SliceStable(ns, func(i, j int) bool {
			hi, hj := worst(on[ns[i].ID]), worst(on[ns[j].ID])
			if hi != hj {
				return hi < hj
			}
			if x, z := len(on[ns[i].ID]), len(on[ns[j].ID]); x != z {
				return x > z
			}
			return ns[i].Size > ns[j].Size
		})
		var row []*archBox
		for i, n := range ns {
			if len(ns) > archPerTier && i >= archPerTier-1 {
				if i == archPerTier-1 {
					row = append(row, &archBox{ID: "more:" + t.Key, Label: fmt.Sprintf("%d others", len(ns)-i), node: archmap.Node{Tier: t.Key}})
				}
				last := row[len(row)-1]
				last.items = append(last.items, on[n.ID]...)
				last.Title += n.Label + "\n"
				fold[n.ID] = last.ID
				continue
			}
			row = append(row, &archBox{ID: n.ID, Label: n.Label, Sub: n.Sub, node: n, items: on[n.ID]})
			fold[n.ID] = n.ID
		}
		h := archHead
		for i, b := range row {
			b.X, b.Y, b.W = archLeft+i*(archBoxW+archGapX), y, archBoxW
			if b.Sub == "" {
				b.Sub = firstLine(b.Title)
			}
			b.fill(a.Fixed, cats)
			for _, it := range b.items {
				a.of[it.ID] = b.ID
			}
			if len(b.items) > 0 {
				b.On = part == b.ID
				to := b.ID
				if b.On {
					to = ""
					a.Part = strings.TrimSpace(b.Label)
				}
				b.Href = archHref(base, map[string]string{"part": to})
			}
			if b.H > h {
				h = b.H
			}
		}
		for _, b := range row {
			b.H = h
		}
		a.Rows = append(a.Rows, archRow{Label: t.Label, Y: y + 20})
		a.Boxes = append(a.Boxes, row...)
		y += h + archGapY
	}
	if a.Part != "" {
		a.Clear = archHref(base, map[string]string{"part": ""})
	}
	a.W, a.H = archLeft+archPerTier*(archBoxW+archGapX), y-archGapY+8
	a.lines(m, fold)
	a.explain(m, live, cats, base)
	return a
}

func firstLine(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	if len(l) > 2 {
		l = append(l[:2:2], "…")
	}
	return clip(strings.Join(l, ", "), 36)
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return s
}

func worst(items []book.Item) int {
	w := 9
	for _, it := range items {
		if r := finding.SeverityRank(it.Severity); r < w {
			w = r
		}
	}
	return w
}

// fill writes a box's chips: its weak points today, or what fixing them adds.
func (b *archBox) fill(fixed bool, cats map[string]string) {
	b.Label = clip(b.Label, 30)
	b.Sub = clip(b.Sub, 38)
	b.Class, b.H = "none", archHead
	if len(b.items) == 0 {
		return
	}
	items := append([]book.Item(nil), b.items...)
	sort.SliceStable(items, func(i, j int) bool {
		return finding.SeverityRank(items[i].Severity) < finding.SeverityRank(items[j].Severity)
	})
	var chips []archChip
	at := map[string]int{}
	n := map[string]int{}
	for _, it := range items {
		c := archChip{Text: it.Name, Class: "s-" + strings.ToLower(it.Severity), Mark: "●"}
		if fixed {
			c = archChip{Text: traitOf(it.Category, cats).fixed, Class: "f-draft", Mark: "✓"}
			if !it.Fix.HasChange() {
				c.Class, c.Mark = "f-guide", "◇"
			}
		}
		k := c.Mark + c.Text
		n[k]++
		if _, ok := at[k]; !ok {
			at[k] = len(chips)
			chips = append(chips, c)
		}
	}
	for i := range chips {
		c := &chips[i]
		c.Full = c.Text
		if x := n[c.Mark+c.Text]; x > 1 {
			c.Full = fmt.Sprintf("%s ×%d", c.Text, x)
			c.Text = fmt.Sprintf("%s ×%d", clip(c.Text, 28), x)
		} else {
			c.Text = clip(c.Text, 33)
		}
	}
	if fixed {
		b.Class = "f-draft"
		for _, c := range chips {
			if c.Class == "f-guide" {
				b.Class = "f-guide" // still needs a decision
			}
		}
	} else {
		b.Class = "s-" + strings.ToLower(items[0].Severity)
	}
	if len(chips) > archChips {
		b.More = fmt.Sprintf("and %d more", len(chips)-archChips)
		chips = chips[:archChips]
	}
	for i := range chips {
		chips[i].Y = archHead + 14 + i*archChipH
	}
	b.Chips = chips
	b.H = archHead + len(chips)*archChipH + 8
	if b.More != "" {
		b.MoreY = b.H + 8
		b.H += archChipH
	}
}

func (a *architecture) lines(m *archmap.Map, fold map[string]string) {
	box := map[string]*archBox{}
	for _, b := range a.Boxes {
		box[b.ID] = b
	}
	stated := map[[2]string]bool{}
	var order [][2]string
	add := func(k [2]string, s bool) {
		if _, ok := stated[k]; !ok {
			order = append(order, k)
		}
		stated[k] = stated[k] || s
	}
	for _, e := range m.Edges {
		f, t := box[fold[e.From]], box[fold[e.To]]
		if f == nil || t == nil || f == t {
			continue
		}
		if f.Y >= t.Y {
			continue // calls back up a tier would only cross everything
		}
		add([2]string{f.ID, t.ID}, !e.Inferred)
	}
	for _, k := range order {
		f, t := box[k[0]], box[k[1]]
		a.Lines = append(a.Lines, archLine{D: a.path(f, t), Inferred: !stated[k], Quiet: len(f.items) == 0 && len(t.items) == 0})
		a.Dotted = a.Dotted || !stated[k]
	}
	// Releases carry build tools and tests into everything that runs: a rail
	// beside the tiers rather than a line to each part.
	var ship *archBox
	for _, b := range a.Boxes {
		if b.node.Tier == archmap.TierDelivery && ship == nil {
			ship = b
		}
	}
	if ship == nil || ship == a.Boxes[0] {
		return
	}
	x, top, last := archLeft-12, a.Boxes[0].Y+34, -1
	d := fmt.Sprintf("M%d %d H%d V%d", ship.X, ship.Y+34, x, top)
	for _, b := range a.Boxes {
		if t := b.node.Tier; b.Y != last && t != archmap.TierDelivery && t != archmap.TierData {
			last = b.Y
			d += fmt.Sprintf(" M%d %d H%d", x, b.Y+34, b.X)
		}
	}
	a.Lines = append(a.Lines, archLine{D: d, Rail: true})
}

// path draws a connection. One that passes other rows runs down the gap beside
// its box, so it does not disappear behind them.
func (a *architecture) path(f, t *archBox) string {
	x1, y1, x2, y2 := f.X+f.W/2, f.Y+f.H, t.X+t.W/2, t.Y-2
	from, to := 0, 0 // the first row passed starts, and the last one ends
	for _, b := range a.Boxes {
		if b.Y > f.Y && b.Y < t.Y {
			if from == 0 || b.Y < from {
				from = b.Y
			}
			if b.Y+b.H > to {
				to = b.Y + b.H
			}
		}
	}
	if from == 0 {
		mid := (y1 + y2) / 2
		return fmt.Sprintf("M%d %d C%d %d %d %d %d %d", x1, y1, x1, mid, x2, mid, x2, y2)
	}
	gap := f.X + f.W + archGapX/2
	if t.X < f.X {
		gap = f.X - archGapX/2
	}
	m1, m2 := (y1+from)/2, (to+y2)/2
	return fmt.Sprintf("M%d %d C%d %d %d %d %d %d V%d C%d %d %d %d %d %d", x1, y1, x1, m1, gap, m1, gap, from, to, gap, m2, x2, m2, x2, y2)
}

// explain writes the summary: the model's sentences that still rest on an open
// finding, or each aspect's most urgent findings in the rules' own words.
func (a *architecture) explain(m *archmap.Map, live map[string]book.Item, cats map[string]string, base url.Values) {
	sc := archAspect{Title: "Scalability", Empty: "No open finding here limits growth."}
	re := archAspect{Title: "Reliability", Empty: "No open finding here affects reliability."}
	var ids []string
	for id := range live {
		ids = append(ids, id)
	}
	node := func(it book.Item) *archmap.Node { return m.Node(m.Place(it.Location.File, it.Location.StartLine)) }
	sort.Slice(ids, func(i, j int) bool {
		x, y := live[ids[i]], live[ids[j]]
		if p, q := finding.SeverityRank(x.Severity), finding.SeverityRank(y.Severity); p != q {
			return p < q
		}
		if p, q := node(x).Tier == archmap.TierDelivery, node(y).Tier == archmap.TierDelivery; p != q {
			return q // what runs in production first
		}
		if x.Weight != y.Weight {
			return x.Weight > y.Weight
		}
		return x.ID < y.ID
	})
	for _, asp := range []*archAspect{&sc, &re} {
		scale := asp == &sc
		seen := map[string]bool{}
		for _, id := range ids {
			it := live[id]
			t := traitOf(it.Category, cats)
			if scale && !t.scale || !scale && !t.rely {
				continue
			}
			asp.N++
			if len(asp.Points) >= 3 || seen[it.Name] {
				continue
			}
			seen[it.Name] = true
			n := node(it)
			asp.Points = append(asp.Points, archPoint{Lead: n.Label, Text: it.Name, Detail: sentences(it.Risk), Href: "/findings/" + url.PathEscape(it.ID), Indirect: n.Tier == archmap.TierDelivery})
		}
		var said []archPoint
		for _, c := range m.Claims {
			if (c.Aspect == "scalability") != scale {
				continue
			}
			for _, id := range c.Findings {
				if it, open := live[id]; open {
					said = append(said, archPoint{Text: c.Text, Href: "/findings/" + url.PathEscape(id), Indirect: node(it).Tier == archmap.TierDelivery})
					break
				}
			}
		}
		if len(said) > 0 {
			asp.Points, a.ByModel = said, true
		}
	}
	a.Aspects = []archAspect{sc, re}
}

// sentences is the start of a finding's risk: up to two sentences.
func sentences(risk string) string {
	risk = strings.Join(strings.Fields(risk), " ")
	end := 0
	for n := 0; n < 2; n++ {
		i := strings.Index(risk[end:], ". ")
		if i < 0 {
			end = len(risk)
			break
		}
		end += i + 2
	}
	return clip(strings.TrimSpace(risk[:end]), 230)
}

const architectureHTML = `{{define "architecture"}}<style>
.arch{background:var(--card);border:1px solid var(--line);border-radius:12px;padding:16px;margin:12px 0;scroll-margin-top:12px}
.arch h3{margin:0;font-size:15px}.arch .ahead{display:flex;flex-wrap:wrap;gap:8px 16px;align-items:center;justify-content:space-between;margin-bottom:12px}
.arch .ahead h3{margin:0}.arch .aswitch{display:inline-flex;gap:0;margin:0;border:1px solid var(--line);border-radius:8px;overflow:hidden;font-size:13px}
.arch .aswitch a{padding:6px 12px;color:inherit;text-decoration:none}.arch .aswitch a.on{background:var(--accent);color:var(--on-accent);font-weight:600}
.arch .aspects{display:grid;grid-template-columns:repeat(auto-fit,minmax(320px,1fr));gap:12px 28px;margin-bottom:14px}
.arch h4{margin:0 0 6px;font-size:13px}.arch ul{margin:0;padding-left:18px;font-size:13px}.arch li{margin-bottom:5px}
.arch li a{color:inherit;text-decoration:none}.arch li a:hover{text-decoration:underline}
.arch .ascroll{overflow-x:auto}.arch svg.amap{display:block;width:100%;min-width:900px;height:auto;font:13px system-ui,sans-serif}
.arch .amap text{fill:var(--fg)}.arch .amap .m{fill:var(--muted);font-size:11.5px}.arch .amap .t{font-weight:600}.arch .amap .c{font-size:12px}
.arch .amap .box{fill:var(--card);stroke:var(--line);stroke-width:1.5}.arch .amap a:hover .box{stroke-width:2.5}
.arch .amap .s-critical .box{stroke:var(--sev-critical)}.arch .amap .s-high .box{stroke:var(--sev-high)}.arch .amap .s-low .box{stroke:var(--sev-low)}
.arch .amap .f-draft .box{stroke:var(--ok)}.arch .amap .f-guide .box{stroke:var(--accent);stroke-dasharray:6 4}.arch .amap .on .box{stroke-width:3.5}
.arch .amap .mk.s-critical{fill:var(--sev-critical)}.arch .amap .mk.s-high{fill:var(--sev-high)}.arch .amap .mk.s-low{fill:var(--sev-low)}
.arch .amap .mk.f-draft{fill:var(--ok)}.arch .amap .mk.f-guide{fill:var(--accent)}
.arch .amap .ln{fill:none;stroke:var(--muted);stroke-width:1.3;opacity:.65}.arch .amap .ln.quiet{opacity:.28}.arch .amap .ln.rail{stroke-dasharray:7 4;opacity:.5}.arch .amap .ln.dot{stroke-dasharray:2 5}
.arch .afoot{font-size:12.5px;color:var(--muted);margin-top:10px}.arch .afoot p{margin:4px 0}
</style>
<section class="arch" id="architecture" aria-label="What this means for your architecture">
{{if .Rescan}}<h3>What this means for your architecture</h3><p class="muted" style="margin:6px 0 0">This scan was made before the architecture was recorded. <a href="{{.Rescan}}">Scan {{.Repo}} at {{.Branch}} again</a> to see a diagram of it with these findings, today and with their fixes.</p>
{{else}}<div class="ahead"><h3>What this means for your architecture</h3>
<nav class="aswitch" aria-label="Architecture view"><a href="{{.Today}}"{{if not .Fixed}} class="on" aria-current="true"{{end}}>Today</a><a href="{{.After}}"{{if .Fixed}} class="on" aria-current="true"{{end}}>With fixes</a></nav></div>
<div class="aspects">{{range .Aspects}}<div><h4>{{.Title}} <span class="muted">· {{.N}} finding{{if ne .N 1}}s{{end}}</span></h4>
{{if .Points}}<ul>{{range .Points}}<li><a href="{{.Href}}">{{with .Lead}}<strong>{{.}}</strong>: {{end}}{{.Text}}</a>{{if .Indirect}} <span class="muted">(through releases)</span>{{end}}{{with .Detail}}<div class="muted">{{.}}</div>{{end}}</li>{{end}}</ul>{{else}}<div class="muted" style="font-size:13px">{{.Empty}}</div>{{end}}</div>{{end}}</div>
<div class="ascroll"><svg class="amap" viewBox="0 0 {{.W}} {{.H}}" role="group" aria-label="Architecture of {{.Repo}} at {{.Branch}}, {{if .Fixed}}with fixes{{else}}today{{end}}">
{{range .Lines}}<path class="ln{{if .Inferred}} dot{{end}}{{if .Quiet}} quiet{{end}}{{if .Rail}} rail{{end}}" d="{{.D}}"></path>{{end}}
{{range .Rows}}<text class="m" x="0" y="{{.Y}}">{{.Label}}</text>{{end}}
{{range .Boxes}}{{if .Href}}<a href="{{.Href}}" aria-label="{{.Label}}: {{len .Chips}} kinds of finding. {{if .On}}Show all findings{{else}}Show only its findings{{end}}">{{end}}<g class="{{.Class}}{{if .On}} on{{end}}" transform="translate({{.X}} {{.Y}})">{{with .Title}}<title>{{.}}</title>{{end}}<rect class="box" width="{{.W}}" height="{{.H}}" rx="9"></rect>
<text class="t" x="12" y="21">{{.Label}}</text><text class="m" x="12" y="38">{{.Sub}}</text>
{{range .Chips}}<g><title>{{.Full}}</title><text class="mk {{.Class}}" x="12" y="{{.Y}}">{{.Mark}}</text><text class="c" x="28" y="{{.Y}}">{{.Text}}</text></g>{{end}}
{{if .More}}<text class="m" x="28" y="{{.MoreY}}">{{.More}}</text>{{end}}</g>{{if .Href}}</a>{{end}}{{end}}
</svg></div>
<div class="afoot">{{if .Fixed}}<p><span style="color:var(--ok)">✓</span> {{.Drafted}} with a drafted code change · <span style="color:var(--accent)">◇</span> {{.Guidance}} guidance only, needing your design decision. This is the proposed result once every fix is in; your own build and tests have not run on it yet.</p>{{end}}
<p>{{.Direct}} finding{{if ne .Direct 1}}s{{end}} in code that runs in production{{if .Indirect}} · {{.Indirect}} in build tools and tests, which reach production through releases (the dashed line on the left): they can break or hold back a build, or let a fault ship{{end}}{{if .Unplaced}} · {{.Unplaced}} not tied to a part of this map{{end}}. Select a part to see only its findings.</p>
<p>Worked out from the code of {{.Branch}} when it was scanned{{if .Dotted}}; dotted lines are likely connections the code does not state outright{{end}}. Hosting, load balancers and replicas are not in the code, so they are not shown, and a connection that could not be worked out is missing.{{if .ByModel}} The summary was written by {{product}} Agent from these findings.{{end}}</p></div>
{{if .Part}}<div style="font-size:13px;margin-top:8px"><span class="chip">Part: {{.Part}}</span> <a href="{{.Clear}}">Clear ×</a></div>{{end}}{{end}}</section>{{end}}`
