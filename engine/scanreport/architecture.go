// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package scanreport

import (
	"fmt"
	"strings"

	"github.com/tomosuai/tomosu/engine/archview"
)

// architecture is what the findings mean for the system: what they do to
// scalability and reliability, then its diagram today and with the fixes, as
// on the console's Findings page. Three boxes a row, so the text stays
// readable on paper.
func (d *doc) architecture() {
	in := d.in
	if in.Runtime != nil || len(in.Findings) == 0 {
		return
	}
	if in.Architecture == nil {
		d.section(40)
		d.h2(d.num(), "What this means for your architecture", "This scan was made before the architecture was recorded. Scan the branch again to add its diagram to this report, today and with the fixes.")
		return
	}
	items := make([]archview.Item, 0, len(in.Findings))
	for _, f := range in.Findings {
		name := d.detectorName(f)
		if t := strings.TrimSpace(f.Title); t != "" && in.Detectors[f.CheckID].Name == "" {
			name = t
		}
		items = append(items, archview.Item{Finding: f, Name: name})
	}
	view := func(fixed bool) *archview.View {
		return archview.Build(in.Architecture, items, in.Categories, archview.Options{Fixed: fixed, PerTier: 3, Left: 44})
	}
	today, fixed := view(false), view(true)

	d.AddPage()
	d.h2(d.num(), "What this means for your architecture", "Worked out from the code of this scan: its parts, how they connect, and the findings in each.")
	for _, a := range today.Aspects {
		d.h3(a.Title + " (" + plural(a.N, "finding") + ")")
		if len(a.Points) == 0 {
			d.bullet(a.Empty)
		}
		for _, p := range a.Points {
			s := p.Text
			if p.Lead != "" {
				s = p.Lead + ": " + s
			}
			if p.Indirect {
				s += " (through releases)"
			}
			d.bullet(plain.Replace(s))
			if p.Detail != "" {
				d.SetX(marginL + 5)
				d.font("", 8.5, cInk2)
				d.MultiCell(contW-5, 4.3, d.tr(plain.Replace(p.Detail)), "", "L", false)
				d.Ln(1)
			}
		}
		d.Ln(2)
	}

	reach := plural(today.Direct, "finding") + " in code that runs in production"
	if today.Indirect > 0 {
		reach += fmt.Sprintf("; %d in build tools and tests, which reach production through releases (the dashed line on the left): they can break or hold back a build, or let a fault ship", today.Indirect)
	}
	if today.Unplaced > 0 {
		reach += fmt.Sprintf("; %d not tied to a part of this map", today.Unplaced)
	}
	limits := " Hosting, load balancers and replicas are not in the code, so they are not shown, and a connection that could not be worked out is missing."
	if today.Dotted {
		limits = " Dotted lines are likely connections the code does not state outright." + limits
	}
	if today.ByModel {
		limits += " The summary was written by " + in.Agent + " from these findings."
	}
	d.diagram("Today", today, []slice{{"Critical", 0, cCritical}, {"High", 0, cHigh}, {"Low", 0, cLow}}, reach+"."+limits)
	d.diagram("With the fixes", fixed, []slice{
		{fmt.Sprintf("Code change drafted (%d)", fixed.Drafted), 0, cDraft}, {fmt.Sprintf("Guidance only, needs your design decision (%d)", fixed.Guidance), 0, cAccent},
	}, "The proposed result once every fix is in. Your own build and tests have not run on it yet.")
}

var cDraft = rgb{0x1a, 0x7f, 0x4b}

func archColor(class string) rgb {
	switch class {
	case "s-critical":
		return cCritical
	case "s-high":
		return cHigh
	case "s-low":
		return cLow
	case "f-draft":
		return cDraft
	case "f-guide":
		return cAccent
	}
	return cGrid
}

// diagram draws a view with its title, legend and note, on a new page unless
// it fits below at close to full size.
func (d *doc) diagram(title string, v *archview.View, legend []slice, note string) {
	const around = 32.0 // title, legend and note
	full := contW / float64(v.W)
	if d.GetY()+float64(v.H)*full*0.88+around > pageH-marginB {
		d.AddPage()
	}
	d.h3(title)
	x0, y0 := marginL, d.GetY()+1
	k := min(full, (pageH-marginB-around+7-y0)/float64(v.H)) // mm per unit
	at := func(x, y int) (float64, float64) { return x0 + float64(x)*k, y0 + float64(y)*k }
	size := func(units float64) float64 { return units * k * 72 / 25.4 }

	d.SetLineCapStyle("round")
	for _, l := range v.Lines {
		c, dash := cMuted, []float64{}
		switch {
		case l.Rail:
			dash = []float64{1.6, 1}
		case l.Inferred:
			dash = []float64{0.1, 1}
		}
		if l.Quiet {
			c = cGrid
		}
		d.SetDrawColor(c.r, c.g, c.b)
		d.SetLineWidth(0.25)
		d.SetDashPattern(dash, 0)
		for _, s := range l.Path {
			p := make([]float64, len(s.P))
			for i := 0; i+1 < len(s.P); i += 2 {
				p[i], p[i+1] = at(s.P[i], s.P[i+1])
			}
			switch s.Op {
			case 'M':
				d.MoveTo(p[0], p[1])
			case 'L':
				d.LineTo(p[0], p[1])
			case 'C':
				d.CurveBezierCubicTo(p[0], p[1], p[2], p[3], p[4], p[5])
			}
		}
		d.DrawPath("D")
	}
	d.SetDashPattern([]float64{}, 0)
	d.SetLineCapStyle("butt")

	// Tier names run up the left edge.
	for _, r := range v.Rows {
		_, mid := at(0, r.Top+r.H/2)
		d.font("", size(11), cInk2)
		w := d.GetStringWidth(d.tr(r.Label))
		x := x0 + 14*k
		d.TransformBegin()
		d.TransformRotate(90, x, mid)
		d.Text(x-w/2, mid, d.tr(r.Label))
		d.TransformEnd()
	}

	for _, b := range v.Boxes {
		x, y := at(b.X, b.Y)
		w, h := float64(b.W)*k, float64(b.H)*k
		d.draw(archColor(b.Class))
		d.fill(cWhite)
		d.SetLineWidth(0.35)
		if b.Class == "none" {
			d.SetLineWidth(0.25)
		}
		if b.Class == "f-guide" {
			d.SetDashPattern([]float64{1.4, 0.9}, 0)
		}
		d.RoundedRect(x, y, w, h, 9*k, "1234", "FD")
		d.SetDashPattern([]float64{}, 0)
		put := func(ux, uy int, style string, units float64, c rgb, s string) {
			tx, ty := at(b.X+ux, b.Y+uy)
			d.font(style, size(units), c)
			d.Text(tx, ty, d.tr(fit(d, s, float64(b.W-ux-8)*k)))
		}
		put(12, 21, "B", 13, cInk, b.Label)
		put(12, 38, "", 11.5, cInk2, b.Sub)
		for _, c := range b.Chips {
			mx, my := at(b.X+17, b.Y+c.Y-4)
			d.mark(c.Class, mx, my, 4.5*k)
			put(28, c.Y, "", 12, cInk, c.Text)
		}
		if b.More != "" {
			put(28, b.MoreY, "", 11.5, cInk2, b.More)
		}
	}
	d.SetXY(marginL, y0+float64(v.H)*k+3)
	d.legend(marginL, d.GetY(), legend)
	d.SetXY(marginL, d.GetY()+6)
	d.font("", 8, cInk2)
	d.MultiCell(contW, 4, d.tr(note), "", "L", false)
	d.Ln(4)
}

// mark is a chip's sign: a dot in its severity's colour, a tick for a drafted
// change, a diamond for guidance. The built-in fonts have no such characters.
func (d *doc) mark(class string, x, y, r float64) {
	d.draw(archColor(class))
	d.SetLineWidth(0.35)
	switch class {
	case "f-draft":
		d.Line(x-r, y, x-r*0.3, y+r*0.8)
		d.Line(x-r*0.3, y+r*0.8, x+r, y-r*0.9)
	case "f-guide":
		d.MoveTo(x, y-r)
		d.LineTo(x+r, y)
		d.LineTo(x, y+r)
		d.LineTo(x-r, y)
		d.ClosePath()
		d.DrawPath("D")
	default:
		d.Circle(x, y, r, "F")
	}
}
