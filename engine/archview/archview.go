// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package archview lays out a scan's architecture map (package archmap) with
// its findings on it: which part each finding is in, today's weak points or
// what the fixes add, and what they do to scalability and reliability. The
// console draws it as SVG and the PDF report on its pages, so both say the
// same.
package archview

import (
	"fmt"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/archmap"
	"github.com/tomosuai/tomosu/engine/finding"
)

// Drawing sizes, in SVG units.
const (
	archBoxW  = 246
	archGapX  = 18
	archGapY  = 44
	archHead  = 48 // a box's title and second line
	archChipH = 21
	archChips = 3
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

func catName(cat string, cats map[string]string) string {
	if n := cats[cat]; n != "" {
		return n
	}
	return "Category " + cat
}

func traitOf(cat string, cats map[string]string) archTrait {
	if t, ok := archTraits[cat]; ok {
		return t
	}
	return archTrait{rely: true, fixed: catName(cat, cats)}
}

// Item is a finding and the name people know it by.
type Item struct {
	finding.Finding
	Name string
}

// Options is how the map is drawn.
type Options struct {
	Fixed   bool // with the fixes, instead of today
	PerTier int  // boxes in a row; the rest are folded into the last one
	Left    int  // room for the tier names
}

// Chip is one line in a box: a weak point, or what fixing it adds.
type Chip struct {
	Text, Full, Class, Mark string
	Y                       int // within the box
}

// Box is one part of the system, or the parts of its tier that do not fit.
type Box struct {
	ID, Label, Sub, Class, Title string
	X, Y, W, H                   int
	Chips                        []Chip
	More                         string
	MoreY                        int
	items                        []Item
	node                         archmap.Node
}

// Count is how many findings are in the box.
func (b *Box) Count() int { return len(b.items) }

// Row is a tier's name, where to write it, and its boxes' top and height.
type Row struct {
	Label  string
	Y      int
	Top, H int
}

// Step is one move of a line: M to a point, L straight to it, or C along a
// Bézier curve (two control points and the end).
type Step struct {
	Op byte
	P  []int
}

func to(x, y int) Step                { return Step{'M', []int{x, y}} }
func line(x, y int) Step              { return Step{'L', []int{x, y}} }
func curve(a, b, c, d, x, y int) Step { return Step{'C', []int{a, b, c, d, x, y}} }

// Line is a connection.
type Line struct {
	Path     []Step
	Inferred bool
	Quiet    bool // between parts with no findings
	Rail     bool // releases, from build tools and tests to what runs
}

// D is the line as SVG path data.
func (l Line) D() string {
	var b strings.Builder
	for _, s := range l.Path {
		b.WriteByte(s.Op)
		for i, n := range s.P {
			if i > 0 {
				b.WriteByte(' ')
			}
			fmt.Fprint(&b, n)
		}
	}
	return b.String()
}

// Point is one sentence of the summary, about the finding it names.
type Point struct {
	Lead, Text, Detail, Finding string
	Indirect                    bool
}

// Aspect is what the findings do to scalability, or to reliability.
type Aspect struct {
	Title, Empty string
	N            int
	Points       []Point
}

// View is the map laid out, in drawing units from the top left.
type View struct {
	W, H  int
	Rows  []Row
	Lines []Line
	Boxes []*Box
	// Direct findings are in code that runs in production; Indirect ones
	// reach it through releases; Unplaced are in no component of the map.
	Direct, Indirect, Unplaced int
	Drafted, Guidance          int
	Aspects                    []Aspect
	ByModel                    bool
	Dotted                     bool
	left                       int
	of                         map[string]string
}

// BoxOf is the id of the box a finding is drawn in, or "".
func (a *View) BoxOf(finding string) string { return a.of[finding] }

// Build lays out m with items on it. cats names the categories by id.
func Build(m *archmap.Map, items []Item, cats map[string]string, o Options) *View {
	a := &View{left: o.Left, of: map[string]string{}}
	for i := range items {
		items[i].Severity = finding.SeverityOf(items[i].Finding)
	}
	on := map[string][]Item{}
	live := map[string]Item{}
	for _, it := range items {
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
		var row []*Box
		for i, n := range ns {
			if len(ns) > o.PerTier && i >= o.PerTier-1 {
				if i == o.PerTier-1 {
					row = append(row, &Box{ID: "more:" + t.Key, Label: fmt.Sprintf("%d others", len(ns)-i), node: archmap.Node{Tier: t.Key}})
				}
				last := row[len(row)-1]
				last.items = append(last.items, on[n.ID]...)
				last.Title += n.Label + "\n"
				fold[n.ID] = last.ID
				continue
			}
			row = append(row, &Box{ID: n.ID, Label: n.Label, Sub: n.Sub, node: n, items: on[n.ID]})
			fold[n.ID] = n.ID
		}
		h := archHead
		for i, b := range row {
			b.X, b.Y, b.W = a.left+i*(archBoxW+archGapX), y, archBoxW
			if b.Sub == "" {
				b.Sub = firstLine(b.Title)
			}
			b.fill(o.Fixed, cats)
			for _, it := range b.items {
				a.of[it.ID] = b.ID
			}
			if b.H > h {
				h = b.H
			}
		}
		for _, b := range row {
			b.H = h
		}
		a.Rows = append(a.Rows, Row{Label: t.Label, Y: y + 20, Top: y, H: h})
		a.Boxes = append(a.Boxes, row...)
		y += h + archGapY
	}
	a.W, a.H = a.left+o.PerTier*(archBoxW+archGapX), y-archGapY+8
	a.lines(m, fold)
	a.explain(m, live, cats)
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

func worst(items []Item) int {
	w := 9
	for _, it := range items {
		if r := finding.SeverityRank(it.Severity); r < w {
			w = r
		}
	}
	return w
}

// fill writes a box's chips: its weak points today, or what fixing them adds.
func (b *Box) fill(fixed bool, cats map[string]string) {
	b.Label = clip(b.Label, 30)
	b.Sub = clip(b.Sub, 38)
	b.Class, b.H = "none", archHead
	if len(b.items) == 0 {
		return
	}
	items := append([]Item(nil), b.items...)
	sort.SliceStable(items, func(i, j int) bool {
		return finding.SeverityRank(items[i].Severity) < finding.SeverityRank(items[j].Severity)
	})
	var chips []Chip
	at := map[string]int{}
	n := map[string]int{}
	for _, it := range items {
		c := Chip{Text: it.Name, Class: "s-" + strings.ToLower(it.Severity), Mark: "●"}
		if fixed {
			c = Chip{Text: traitOf(it.Category, cats).fixed, Class: "f-draft", Mark: "✓"}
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

func (a *View) lines(m *archmap.Map, fold map[string]string) {
	box := map[string]*Box{}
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
		a.Lines = append(a.Lines, Line{Path: a.path(f, t), Inferred: !stated[k], Quiet: len(f.items) == 0 && len(t.items) == 0})
		a.Dotted = a.Dotted || !stated[k]
	}
	// Releases carry build tools and tests into everything that runs: a rail
	// beside the tiers rather than a line to each part.
	var ship *Box
	for _, b := range a.Boxes {
		if b.node.Tier == archmap.TierDelivery && ship == nil {
			ship = b
		}
	}
	if ship == nil || ship == a.Boxes[0] {
		return
	}
	x, top, last := a.left-12, a.Boxes[0].Y+34, -1
	d := []Step{to(ship.X, ship.Y+34), line(x, ship.Y+34), line(x, top)}
	for _, b := range a.Boxes {
		if t := b.node.Tier; b.Y != last && t != archmap.TierDelivery && t != archmap.TierData {
			last = b.Y
			d = append(d, to(x, b.Y+34), line(b.X, b.Y+34))
		}
	}
	a.Lines = append(a.Lines, Line{Path: d, Rail: true})
}

// path draws a connection. One that passes other rows runs down the gap beside
// its box, so it does not disappear behind them.
func (a *View) path(f, t *Box) []Step {
	x1, y1, x2, y2 := f.X+f.W/2, f.Y+f.H, t.X+t.W/2, t.Y-2
	from, end := 0, 0 // the first row passed starts, and the last one ends
	for _, b := range a.Boxes {
		if b.Y > f.Y && b.Y < t.Y {
			if from == 0 || b.Y < from {
				from = b.Y
			}
			if b.Y+b.H > end {
				end = b.Y + b.H
			}
		}
	}
	if from == 0 {
		mid := (y1 + y2) / 2
		return []Step{to(x1, y1), curve(x1, mid, x2, mid, x2, y2)}
	}
	gap := f.X + f.W + archGapX/2
	if t.X < f.X {
		gap = f.X - archGapX/2
	}
	m1, m2 := (y1+from)/2, (end+y2)/2
	return []Step{to(x1, y1), curve(x1, m1, gap, m1, gap, from), line(gap, end), curve(gap, m2, x2, m2, x2, y2)}
}

// explain writes the summary: the model's sentences that still rest on an open
// finding, or each aspect's most urgent findings in the rules' own words.
func (a *View) explain(m *archmap.Map, live map[string]Item, cats map[string]string) {
	sc := Aspect{Title: "Scalability", Empty: "No open finding here limits growth."}
	re := Aspect{Title: "Reliability", Empty: "No open finding here affects reliability."}
	var ids []string
	for id := range live {
		ids = append(ids, id)
	}
	node := func(it Item) *archmap.Node { return m.Node(m.Place(it.Location.File, it.Location.StartLine)) }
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
	for _, asp := range []*Aspect{&sc, &re} {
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
			asp.Points = append(asp.Points, Point{Lead: n.Label, Text: it.Name, Detail: sentences(it.Risk), Finding: it.ID, Indirect: n.Tier == archmap.TierDelivery})
		}
		var said []Point
		for _, c := range m.Claims {
			if (c.Aspect == "scalability") != scale {
				continue
			}
			for _, id := range c.Findings {
				if it, open := live[id]; open {
					said = append(said, Point{Text: c.Text, Finding: id, Indirect: node(it).Tier == archmap.TierDelivery})
					break
				}
			}
		}
		if len(said) > 0 {
			asp.Points, a.ByModel = said, true
		}
	}
	a.Aspects = []Aspect{sc, re}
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
