// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package scanreport writes a pre-merge scan as a short PDF report: a summary
// with charts, what the findings mean for the architecture (today and with
// the fixes), the problem categories found, the pattern detectors that
// fired, the findings, the recommended fixes grouped by how each was made
// (Rule Passed with Code Fix, Rule updated by the agent, Rule Passed with
// Guidance, New rule discovered by the agent),
// and an appendix on how the rules decide.
//
// The report holds only what the console already shows for the scan. Pro
// detection logic (conditions, parameters, weights) is never written; a Pro
// detector is named, with its risk and fix, and nothing about how it
// matched.
package scanreport

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/go-pdf/fpdf"

	"github.com/tomosuai/tomosu/engine/archmap"
	"github.com/tomosuai/tomosu/engine/finding"
)

// Rule is what the report says about one pattern detector.
type Rule struct {
	Name     string
	Version  int
	Analyzer string // "cel" or "go:<name>"
	Status   string
	Risk     string
	Prevents string
	Pro      bool
}

// Input is one scan and what the report needs to describe it.
type Input struct {
	Product    string // display name, e.g. "Tomosu"
	Agent      string // the agent's name, e.g. "Tomosu Agent"
	Repo       string
	Branch     string
	Commit     string
	Visibility string // "public", "private" or ""
	At         time.Time
	By         string
	Files      int
	Lines      int
	Languages  []string
	Rules      string // rules bundle version
	Model      string // what model assist did, or "" for rules only
	Findings   []finding.Finding
	// Architecture is the scanned code's map, or nil when the scan has none.
	Architecture *archmap.Map
	// Detectors describes the rules by check id; Categories names the
	// categories by id. Either may be missing an entry: the report falls
	// back to what the finding itself says.
	Detectors  map[string]Rule
	Categories map[string]string
	Generated  time.Time
	// Runtime, when set, makes this a runtime report: what production shows
	// on one service and what to fix in its code, instead of a branch scan.
	Runtime *Runtime
}

// Runtime is one service as seen in production, for a runtime report.
type Runtime struct {
	Service   string // the service key, e.g. "prod / shop-api"
	Window    string // e.g. "the last 15 minutes"
	Versions  []string
	Instances int
	Requests  int64
	ErrorRate float64
	P95Ms     float64
	Endpoints int
	Linked    int
	// Index is the code index the running version is linked to, or why
	// there is none.
	Index string
}

// kind is the report's name; subject is what it is about.
func (in Input) kind() string {
	if in.Runtime != nil {
		return "Runtime reliability report"
	}
	return "Pre-merge reliability report"
}

func (in Input) subject() string {
	if in.Runtime != nil {
		return in.Runtime.Service
	}
	if in.Branch != "" {
		return in.Repo + " @ " + in.Branch
	}
	return in.Repo
}

// Colours. Severity uses the fixed status scale and is always printed with
// its label; series use the categorical order; ink and hairlines are the
// neutral chrome.
var (
	cCritical = rgb{0xd0, 0x3b, 0x3b}
	cHigh     = rgb{0xec, 0x83, 0x5a}
	cLow      = rgb{0x89, 0x87, 0x81}
	cInk      = rgb{0x0b, 0x0b, 0x0b}
	cInk2     = rgb{0x52, 0x51, 0x4e}
	cMuted    = rgb{0x89, 0x87, 0x81}
	cGrid     = rgb{0xe1, 0xe0, 0xd9}
	cPanel    = rgb{0xf4, 0xf3, 0xef}
	cWhite    = rgb{0xff, 0xff, 0xff}
	cAccent   = rgb{0x2a, 0x78, 0xd6}
	cCode     = rgb{0xf6, 0xf5, 0xf2}
	cAdded    = rgb{0xe3, 0xf4, 0xe3}
	cRemoved  = rgb{0xfb, 0xe5, 0xe4}
	series    = []rgb{{0x2a, 0x78, 0xd6}, {0xeb, 0x68, 0x34}, {0x1b, 0xaf, 0x7a}, {0xed, 0xa1, 0x00}, {0xe8, 0x7b, 0xa4}}
)

type rgb struct{ r, g, b int }

const (
	pageW   = 210.0
	pageH   = 297.0
	marginL = 16.0
	marginR = 16.0
	marginT = 20.0
	marginB = 18.0
	contW   = pageW - marginL - marginR
)

// maxListed is how many findings the last section lists; the rest are
// counted. The console has them all.
const maxListed = 80

type doc struct {
	*fpdf.Fpdf
	tr func(string) string
	in Input
	n  int // numbered sections so far
}

// Write renders the report.
func Write(w io.Writer, in Input) (err error) {
	// A fault while laying out the PDF becomes an error the page can show,
	// not a dropped connection and a blank report.
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("laying out the PDF failed: %v", p)
		}
	}()
	if in.Product == "" {
		in.Product = "Tomosu"
	}
	if in.Agent == "" {
		in.Agent = in.Product + " Agent"
	}
	if in.Generated.IsZero() {
		in.Generated = time.Now()
	}
	fs := append([]finding.Finding(nil), in.Findings...)
	sort.SliceStable(fs, func(i, j int) bool {
		a, b := finding.SeverityRank(finding.SeverityOf(fs[i])), finding.SeverityRank(finding.SeverityOf(fs[j]))
		if a != b {
			return a < b
		}
		if fs[i].Location.File != fs[j].Location.File {
			return fs[i].Location.File < fs[j].Location.File
		}
		return fs[i].Location.StartLine < fs[j].Location.StartLine
	})
	in.Findings = fs

	p := fpdf.New("P", "mm", "A4", "")
	d := &doc{Fpdf: p, tr: p.UnicodeTranslatorFromDescriptor(""), in: in}
	p.SetMargins(marginL, marginT, marginR)
	p.SetAutoPageBreak(true, marginB)
	p.SetCreationDate(in.Generated)
	p.SetModificationDate(in.Generated)
	p.SetTitle(in.kind()+": "+in.subject(), true)
	p.SetCreator(in.Product, true)
	p.SetProducer(in.Product, true)
	p.AliasNbPages("{nb}")
	p.SetHeaderFuncMode(d.header, false)
	p.SetFooterFunc(d.footer)

	a := analyse(in)
	d.summary(a)
	d.architecture()
	d.categories(a)
	d.detectors(a)
	d.findingsList()
	d.recommendedFixes()
	d.howItDecides(a)
	if err := p.Error(); err != nil {
		return err
	}
	return p.Output(w)
}

// ---- analysis ----------------------------------------------------------

type sevCount struct{ Critical, High, Low int }

func (s *sevCount) add(sev string) {
	switch sev {
	case finding.SeverityCritical:
		s.Critical++
	case finding.SeverityHigh:
		s.High++
	default:
		s.Low++
	}
}
func (s sevCount) total() int { return s.Critical + s.High + s.Low }
func (s sevCount) top() string {
	switch {
	case s.Critical > 0:
		return finding.SeverityCritical
	case s.High > 0:
		return finding.SeverityHigh
	}
	return finding.SeverityLow
}

type catGroup struct {
	ID, Name  string
	Sev       sevCount
	Detectors map[string]bool
}

type detGroup struct {
	CheckID  string
	Name     string
	Category string
	Version  int
	Rule     Rule
	Known    bool
	Agent    bool
	Sev      sevCount
	Routes   map[string]int
	Example  finding.Finding
	Files    map[string]bool
	Verdicts map[string]int
}

type analysis struct {
	Sev        sevCount
	Cats       []*catGroup
	Dets       []*detGroup
	Routes     map[string]int
	Files      map[string]int
	ThirdParty int
	Verdicts   map[string]int
}

func analyse(in Input) analysis {
	a := analysis{Routes: map[string]int{}, Files: map[string]int{}, Verdicts: map[string]int{}}
	cats := map[string]*catGroup{}
	dets := map[string]*detGroup{}
	for _, f := range in.Findings {
		sev := finding.SeverityOf(f)
		a.Sev.add(sev)
		route := finding.RouteOf(f)
		a.Routes[route.Key]++
		if f.Location.File != "" {
			a.Files[f.Location.File]++
		}
		if f.ThirdParty != "" {
			a.ThirdParty++
		}
		if f.Model != nil && f.Model.Verdict != "" {
			a.Verdicts[f.Model.Verdict]++
		}
		c := cats[f.Category]
		if c == nil {
			c = &catGroup{ID: f.Category, Name: categoryName(in, f.Category), Detectors: map[string]bool{}}
			cats[f.Category] = c
		}
		c.Sev.add(sev)
		c.Detectors[f.CheckID] = true

		dg := dets[f.CheckID]
		if dg == nil {
			r, ok := in.Detectors[f.CheckID]
			dg = &detGroup{CheckID: f.CheckID, Category: f.Category, Version: f.CheckVersion, Rule: r, Known: ok,
				Agent: f.AISuggested(), Routes: map[string]int{}, Example: f, Files: map[string]bool{}, Verdicts: map[string]int{}}
			dg.Name = firstNonEmpty(r.Name, finding.FallbackName(f))
			if ok && r.Version > 0 {
				dg.Version = r.Version
			}
			dets[f.CheckID] = dg
		}
		dg.Sev.add(sev)
		dg.Routes[route.Key]++
		dg.Files[f.Location.File] = true
		if f.Model != nil && f.Model.Verdict != "" {
			dg.Verdicts[f.Model.Verdict]++
		}
	}
	for _, c := range cats {
		a.Cats = append(a.Cats, c)
	}
	sort.Slice(a.Cats, func(i, j int) bool {
		if a.Cats[i].Sev.total() != a.Cats[j].Sev.total() {
			return a.Cats[i].Sev.total() > a.Cats[j].Sev.total()
		}
		return a.Cats[i].ID < a.Cats[j].ID
	})
	for _, dg := range dets {
		a.Dets = append(a.Dets, dg)
	}
	sort.Slice(a.Dets, func(i, j int) bool {
		x, y := a.Dets[i], a.Dets[j]
		if rx, ry := finding.SeverityRank(x.Sev.top()), finding.SeverityRank(y.Sev.top()); rx != ry {
			return rx < ry
		}
		if x.Sev.total() != y.Sev.total() {
			return x.Sev.total() > y.Sev.total()
		}
		return x.Name < y.Name
	})
	return a
}

func categoryName(in Input, id string) string {
	if n := in.Categories[id]; n != "" {
		return n
	}
	return ""
}

func catLabel(id, name string) string {
	if name == "" {
		return id
	}
	return id + " " + name
}

// ---- page furniture ------------------------------------------------------

func (d *doc) header() {
	if d.PageNo() == 1 {
		return
	}
	d.SetY(9)
	d.font("", 7.5, cMuted)
	d.CellFormat(contW/2, 4, d.tr(d.in.Product+" · "+d.in.kind()), "", 0, "L", false, 0, "")
	d.CellFormat(contW/2, 4, d.tr(fit(d, d.in.subject(), contW/2)), "", 1, "R", false, 0, "")
	d.hair(marginL, 14, pageW-marginR, 14)
	d.SetY(marginT)
}

func (d *doc) footer() {
	d.SetY(-12)
	d.font("", 7.5, cMuted)
	left := "Generated " + d.in.Generated.UTC().Format("2 Jan 2006 15:04 UTC")
	if d.in.Rules != "" {
		left += " · rules " + d.in.Rules
	}
	d.CellFormat(contW/2, 4, d.tr(left), "", 0, "L", false, 0, "")
	d.CellFormat(contW/2, 4, fmt.Sprintf("Page %d of {nb}", d.PageNo()), "", 0, "R", false, 0, "")
}

// ---- section 1: summary --------------------------------------------------

func (d *doc) summary(a analysis) {
	in := d.in
	d.AddPage()
	// Title band.
	d.fill(cAccent)
	d.Rect(0, 0, pageW, 3, "F")
	d.SetY(14)
	d.font("B", 9, cAccent)
	band := "PRE-MERGE SCAN"
	if in.Runtime != nil {
		band = "RUNTIME"
	}
	d.CellFormat(contW, 5, d.tr(strings.ToUpper(in.Product)+"  ·  "+band), "", 1, "L", false, 0, "")
	d.font("B", 21, cInk)
	d.CellFormat(contW, 11, d.tr(in.kind()), "", 1, "L", false, 0, "")
	d.font("", 12, cInk2)
	title := strings.Replace(in.subject(), " @ ", "  @  ", 1)
	d.CellFormat(contW, 7, d.tr(fit(d, title, contW)), "", 1, "L", false, 0, "")
	d.Ln(3)

	// Facts grid.
	facts := [][2]string{
		{"Scanned", in.At.UTC().Format("2 Jan 2006 15:04 UTC") + suffix(" by ", in.By)},
		{"Commit", short(in.Commit)},
		{"Repository", visibilityLabel(in.Visibility)},
		{"Code read", codeRead(in)},
		{"Rules", firstNonEmpty(in.Rules, "-")},
		{in.Agent, firstNonEmpty(in.Model, "not used: rules only")},
	}
	if rt := in.Runtime; rt != nil {
		facts = [][2]string{
			{"Window", firstNonEmpty(rt.Window, "-") + ", as of " + in.Generated.UTC().Format("2 Jan 2006 15:04 UTC")},
			{"Running", runningLabel(rt)},
			{"Traffic", fmt.Sprintf("%s requests, %.1f%% errors, p95 %.0f ms", thousands(int(rt.Requests)), rt.ErrorRate*100, rt.P95Ms)},
			{"Linked", fmt.Sprintf("%d of %d endpoints linked to code", rt.Linked, rt.Endpoints)},
			{"Code index", firstNonEmpty(rt.Index, "-")},
			{"Rules", firstNonEmpty(in.Rules, "-")},
			{in.Agent, firstNonEmpty(in.Model, "not used: rules only")},
		}
	}
	colW := contW / 2
	for i, f := range facts {
		x := marginL + float64(i%2)*colW
		if i%2 == 0 && i > 0 {
			d.Ln(5.5)
		}
		d.SetX(x)
		d.font("", 7.5, cMuted)
		d.CellFormat(24, 5.5, d.tr(strings.ToUpper(f[0])), "", 0, "L", false, 0, "")
		d.font("", 9, cInk)
		d.CellFormat(colW-25, 5.5, d.tr(fit(d, f[1], colW-25)), "", 0, "L", false, 0, "")
	}
	d.Ln(10)

	// KPI tiles.
	tiles := []struct {
		v, l string
		c    rgb
	}{
		{fmt.Sprint(a.Sev.total()), "findings", cInk},
		{fmt.Sprint(a.Sev.Critical), "critical", cCritical},
		{fmt.Sprint(a.Sev.High), "high", cHigh},
		{fmt.Sprint(a.Sev.Low), "low", cLow},
		{fmt.Sprint(len(a.Cats)), "problem categories", cInk},
		{fmt.Sprint(len(a.Dets)), "detectors fired", cInk},
	}
	gap := 3.0
	tw := (contW - gap*float64(len(tiles)-1)) / float64(len(tiles))
	y := d.GetY()
	for i, t := range tiles {
		x := marginL + float64(i)*(tw+gap)
		d.fill(cPanel)
		d.RoundedRect(x, y, tw, 19, 2, "1234", "F")
		if t.c != cInk {
			d.fill(t.c)
			d.Rect(x, y+3, 1.2, 13, "F")
		}
		d.SetXY(x, y+2.5)
		d.font("B", 17, cInk)
		d.CellFormat(tw, 8, t.v, "", 2, "C", false, 0, "")
		d.SetX(x)
		d.font("", 7.5, cInk2)
		d.CellFormat(tw, 5, d.tr(t.l), "", 0, "C", false, 0, "")
	}
	d.SetY(y + 24)

	// What it says, in three sentences.
	d.h3("At a glance")
	for _, s := range glance(in, a) {
		d.bullet(s)
	}
	d.Ln(3)

	if a.Sev.total() == 0 {
		return
	}

	// Charts: severity donut and how they were found.
	y = d.GetY()
	if y > pageH-marginB-62 {
		d.AddPage()
		y = d.GetY()
	}
	d.chartTitle(marginL, y, contW*0.42, "Findings by severity")
	d.donut(marginL+22, y+31, 19, []slice{
		{"Critical", float64(a.Sev.Critical), cCritical},
		{"High", float64(a.Sev.High), cHigh},
		{"Low", float64(a.Sev.Low), cLow},
	}, fmt.Sprint(a.Sev.total()), "findings")
	rx := marginL + contW*0.48
	d.chartTitle(rx, y, contW*0.52, "How they were found and fixed")
	var bars []bar
	for _, k := range finding.RouteOrder {
		if n := a.Routes[k]; n > 0 {
			bars = append(bars, bar{Label: routeLabel(k, in.Agent), Segs: []seg{{float64(n), routeColor(k)}}})
		}
	}
	d.hbars(rx, y+9, contW*0.52, bars, 34, 6.5, false)
	d.SetY(y + 58)

	// Categories chart.
	var cb []bar
	for i, c := range a.Cats {
		if i == 10 {
			break
		}
		cb = append(cb, bar{Label: catLabel(c.ID, c.Name), Segs: []seg{
			{float64(c.Sev.Critical), cCritical}, {float64(c.Sev.High), cHigh}, {float64(c.Sev.Low), cLow}}})
	}
	h := 9 + float64(len(cb))*7.5 + 8
	if d.GetY()+h > pageH-marginB {
		d.AddPage()
	}
	y = d.GetY()
	title = "Findings by problem category"
	if len(a.Cats) > 10 {
		title += fmt.Sprintf(" (top 10 of %d)", len(a.Cats))
	}
	d.chartTitle(marginL, y, contW, title)
	d.hbars(marginL, y+9, contW, cb, 62, 6, true)
	d.SetY(y + h - 6)
	d.legend(marginL+62, d.GetY(), []slice{{"Critical", 0, cCritical}, {"High", 0, cHigh}, {"Low", 0, cLow}})
	d.Ln(8)
}

func glance(in Input, a analysis) []string {
	n := a.Sev.total()
	if n == 0 && in.Runtime != nil {
		return []string{
			"Nothing production shows on this service needs a code change right now.",
			"Rules version " + firstNonEmpty(in.Rules, "-") + ". The engine keeps watching: when a signal fires, its cause is traced to code and appears here.",
		}
	}
	if n == 0 {
		return []string{
			"No reliability problems were found in this branch by the pattern detectors that ran.",
			"Rules version " + firstNonEmpty(in.Rules, "-") + ". New detectors are added with each rules update; scan again after updating.",
		}
	}
	out := []string{fmt.Sprintf("%s in %s, across %s, from %s.",
		plural(n, "finding"), plural(len(a.Files), "file"), plural(len(a.Cats), "problem category"), plural(len(a.Dets), "pattern detector"))}
	if len(a.Cats) > 0 {
		c := a.Cats[0]
		out = append(out, fmt.Sprintf("The most common problem is %s (%d of %d).", catLabel(c.ID, c.Name), c.Sev.total(), n))
	}
	if a.Sev.Critical > 0 {
		when := "before merging"
		if in.Runtime != nil {
			when = "first"
		}
		out = append(out, fmt.Sprintf("%s critical: fix %s %s.", plural(a.Sev.Critical, "finding is", "findings are"), pick(a.Sev.Critical == 1, "it", "them"), when))
	}
	var fix []string
	if k := a.Routes[finding.RouteRuleFix]; k > 0 {
		fix = append(fix, fmt.Sprintf("%d with a drop-in fix ready to accept", k))
	}
	if k := a.Routes[finding.RouteModelFix] + modelFoundWithFix(in.Findings); k > 0 {
		fix = append(fix, fmt.Sprintf("%d with a fix drafted by %s", k, in.Agent))
	}
	if k := a.Routes[finding.RouteGuidance]; k > 0 {
		fix = append(fix, fmt.Sprintf("%d with written guidance", k))
	}
	if len(fix) > 0 {
		out = append(out, upperFirst(strings.Join(fix, ", "))+".")
	}
	if a.ThirdParty > 0 {
		out = append(out, fmt.Sprintf("%s in vendored or generated code the repository does not own.", plural(a.ThirdParty, "finding is", "findings are")))
	}
	return out
}

func modelFoundWithFix(fs []finding.Finding) int {
	n := 0
	for _, f := range fs {
		if f.AISuggested() && f.Fix != nil && f.Fix.Kind == finding.FixAIDraft {
			n++
		}
	}
	return n
}

// ---- section 2: problem categories -------------------------------------

func (d *doc) categories(a analysis) {
	if len(a.Cats) == 0 {
		return
	}
	d.section(70)
	d.h2(d.num(), "Problem categories", "Every finding belongs to one reliability category. The same category ids are used for production signals, so a problem found here can later be matched with what happens in production.")
	cols := []col{{"Category", 74, "L"}, {"Findings", 18, "R"}, {"Critical", 18, "R"}, {"High", 16, "R"}, {"Low", 16, "R"}, {"Detectors", 36, "R"}}
	d.tableHead(cols)
	for _, c := range a.Cats {
		d.rowBreak(cols, 6.5)
		y := d.GetY()
		d.fill(sevColor(c.Sev.top()))
		d.Rect(marginL, y+1.5, 1.2, 3.5, "F")
		d.SetX(marginL + 2.5)
		d.font("", 8.5, cInk)
		d.CellFormat(cols[0].w-2.5, 6.5, d.tr(fit(d, catLabel(c.ID, c.Name), cols[0].w-3)), "", 0, "L", false, 0, "")
		d.font("B", 8.5, cInk)
		d.CellFormat(cols[1].w, 6.5, fmt.Sprint(c.Sev.total()), "", 0, "R", false, 0, "")
		d.font("", 8.5, cInk2)
		d.CellFormat(cols[2].w, 6.5, dash(c.Sev.Critical), "", 0, "R", false, 0, "")
		d.CellFormat(cols[3].w, 6.5, dash(c.Sev.High), "", 0, "R", false, 0, "")
		d.CellFormat(cols[4].w, 6.5, dash(c.Sev.Low), "", 0, "R", false, 0, "")
		d.CellFormat(cols[5].w, 6.5, fmt.Sprint(len(c.Detectors)), "", 1, "R", false, 0, "")
		d.hair(marginL, d.GetY(), pageW-marginR, d.GetY())
	}
	d.Ln(6)

	// Where they are.
	type fc struct {
		f string
		n int
	}
	var files []fc
	for f, n := range a.Files {
		files = append(files, fc{f, n})
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].n != files[j].n {
			return files[i].n > files[j].n
		}
		return files[i].f < files[j].f
	})
	if len(files) == 0 {
		return
	}
	if len(files) > 8 {
		files = files[:8]
	}
	h := 9 + float64(len(files))*7.5
	if d.GetY()+h > pageH-marginB {
		d.AddPage()
	}
	y := d.GetY()
	title := "Where the problems are"
	if len(a.Files) > 8 {
		title += fmt.Sprintf(" (top 8 of %d files)", len(a.Files))
	}
	d.chartTitle(marginL, y, contW, title)
	var bs []bar
	for _, f := range files {
		bs = append(bs, bar{Label: f.f, Segs: []seg{{float64(f.n), cAccent}}})
	}
	d.hbars(marginL, y+9, contW, bs, 78, 6, false)
	d.SetY(y + h + 2)
}

// lineCount is how many lines s wraps to at width w. It measures the
// font-encoded bytes with SplitLines: SplitText reads its input as UTF-8,
// so given translated text it sees any character outside ASCII (a dash, an
// arrow, an accent) as U+FFFD and indexes past the 256-entry width table.
func (d *doc) lineCount(s string, w float64) int {
	return len(d.SplitLines([]byte(d.tr(s)), w))
}

// ---- section 3: pattern detectors ---------------------------------------

func (d *doc) detectors(a analysis) {
	if len(a.Dets) == 0 {
		return
	}
	d.section(80)
	d.h2(d.num(), "Pattern detectors that fired", "Each detector looks for one reliability weakness in the indexed code. Below: what it looks for, what kind of detector it is, what it prevents and where it matched.")
	for _, g := range a.Dets {
		d.detector(g)
	}
}

func (d *doc) detector(g *detGroup) {
	in := d.in
	risk := firstNonEmpty(g.Rule.Risk, g.Example.Risk)
	prevents := firstNonEmpty(g.Rule.Prevents, g.Example.Reasoning.WhyItMatters)
	lines := 4
	if risk != "" {
		lines += d.lineCount(risk, contW-34)
	}
	if prevents != "" {
		lines += d.lineCount(prevents, contW-34)
	}
	need := float64(lines)*4.4 + 16
	if d.GetY()+need > pageH-marginB {
		d.AddPage()
	}
	y := d.GetY()
	sev := g.Sev.top()

	// Heading: severity chip, name, count.
	d.chip(marginL, y, sev, sevColor(sev))
	d.SetXY(marginL+19, y)
	d.font("B", 10.5, cInk)
	d.CellFormat(contW-48, 5.5, d.tr(fit(d, g.Name, contW-50)), "", 0, "L", false, 0, "")
	d.font("", 8.5, cInk2)
	d.CellFormat(29, 5.5, d.tr(plural(g.Sev.total(), "place")), "", 1, "R", false, 0, "")
	d.SetX(marginL + 19)
	d.font("", 7.5, cMuted)
	meta := []string{g.CheckID}
	if g.Version > 0 && !g.Agent {
		meta = append(meta, fmt.Sprintf("v%d", g.Version))
	}
	meta = append(meta, catLabel(g.Category, in.Categories[g.Category]))
	if g.Rule.Pro {
		meta = append(meta, "Pro")
	}
	d.CellFormat(contW-19, 4.5, d.tr(fit(d, strings.Join(meta, "  ·  "), contW-20)), "", 1, "L", false, 0, "")
	d.Ln(1.5)

	d.kv("Looks for", risk)
	d.kv("Detector", d.how(g))
	d.kv("Prevents", prevents)
	if !g.Rule.Pro {
		if w := g.Example.Reasoning.WhatMatched; len(w) > 0 && !g.Agent {
			loc := g.Example.Location.File
			if g.Example.Location.StartLine > 0 {
				loc += fmt.Sprintf(":%d", g.Example.Location.StartLine)
			}
			d.kv("Example match", w[0]+" ("+loc+")")
		}
	}
	d.kv("Fix", fixSummary(g, in.Agent))
	if v := verdictSummary(g.Verdicts, in.Agent); v != "" {
		d.kv("Checked by", v)
	}
	d.Ln(2)
	d.hair(marginL, d.GetY(), pageW-marginR, d.GetY())
	d.Ln(4)
}

func (d *doc) how(g *detGroup) string {
	agent := d.in.Agent
	switch {
	case g.Agent:
		return "No rule matched: " + agent + " named the pattern, and the engine confirmed it against the indexed code."
	case g.Rule.Pro:
		return "Pro pattern detector; its detection logic is protected and not shown."
	case strings.HasPrefix(g.Rule.Analyzer, "go:"):
		return "Code analysis that follows the code's paths (" + strings.TrimPrefix(g.Rule.Analyzer, "go:") + "); deterministic."
	}
	return "Pattern rule: a fixed condition over the code facts; deterministic."
}

func fixSummary(g *detGroup, agent string) string {
	var parts []string
	for _, k := range []string{finding.RouteRuleFix, finding.RouteModelFix, finding.RouteModelFound, finding.RouteGuidance} {
		if n := g.Routes[k]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s (%d)", routeLabel(k, agent), n))
		}
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, "; ") + "."
}

func verdictSummary(v map[string]int, agent string) string {
	if len(v) == 0 {
		return ""
	}
	var parts []string
	for _, k := range []string{"confirmed", "doubtful", "fix-unsuitable"} {
		if n := v[k]; n > 0 {
			label := map[string]string{"confirmed": "confirmed", "doubtful": "doubted", "fix-unsuitable": "fix judged unsuitable"}[k]
			parts = append(parts, fmt.Sprintf("%s %d", label, n))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return agent + ": " + strings.Join(parts, ", ") + "."
}

// ---- section 4: how the rules decide ------------------------------------

func (d *doc) howItDecides(a analysis) {
	in := d.in
	d.AddPage()
	d.h2("Appendix", "How the rules decide", "Detection is deterministic: the rules decide what a finding is, and the same code always gives the same result. A pattern rule is a fixed condition over facts the indexer extracts (calls, clients, loops, error handlers, arguments); a code analysis follows the code's paths where one condition is not enough. Models are optional and only check findings or draft fixes.")
	steps := []struct{ t, s string }{
		{"Read", "the branch is downloaded and deleted after the scan"},
		{"Index", "functions, calls, clients, loops and error handlers become facts"},
		{"Detect", "each rule's condition is tested against the facts"},
		{"Rank", "severity from the rule's weight and where it was seen"},
		{"Fix", "a drop-in change, checked before it is offered"},
	}
	if in.Runtime != nil {
		steps = []struct{ t, s string }{
			{"Observe", "traces, metrics and logs from your Collector, kept as redacted summaries"},
			{"Link", "spans, stack traces and logs are linked to code at the running commit"},
			{"Detect", "runtime signals fire over time windows"},
			{"Investigate", "evidence, changes and the call graph rank the likely causes"},
			{"Fix", "the cause goes through the same rules and fix routes as pre-merge"},
		}
	}
	n := float64(len(steps))
	gap := 6.0
	bw := (contW - gap*(n-1)) / n
	y := d.GetY() + 1
	for i, s := range steps {
		x := marginL + float64(i)*(bw+gap)
		d.fill(cPanel)
		d.RoundedRect(x, y, bw, 24, 2, "1234", "F")
		d.fill(cAccent)
		d.Circle(x+5, y+5.5, 2.6, "F")
		d.SetXY(x+2.4, y+3.9)
		d.font("B", 7.5, cWhite)
		d.CellFormat(5.2, 3.2, fmt.Sprint(i+1), "", 0, "C", false, 0, "")
		d.SetXY(x+9, y+3.2)
		d.font("B", 9, cInk)
		d.CellFormat(bw-10, 4.6, d.tr(s.t), "", 1, "L", false, 0, "")
		d.SetXY(x+2.5, y+10)
		d.font("", 7, cInk2)
		d.MultiCell(bw-5, 3.4, d.tr(s.s), "", "L", false)
		if i < len(steps)-1 {
			ax := x + bw + 1
			d.draw(cMuted)
			d.SetLineWidth(0.4)
			d.Line(ax, y+12, ax+gap-2, y+12)
			d.Polygon([]fpdf.PointType{{X: ax + gap - 2, Y: y + 10.8}, {X: ax + gap - 0.6, Y: y + 12}, {X: ax + gap - 2, Y: y + 13.2}}, "F")
		}
	}
	d.SetY(y + 30)

	d.h3("Severity")
	d.bullet("Critical: the rule is among the riskiest (weight 0.9 or more), or the problem is also seen in production on risky code.")
	d.bullet("High: weight 0.75 or more, or seen in production. Low: everything else.")
	if in.Runtime != nil {
		d.bullet("Every finding here is seen in production: Pre-merge + Runtime when a rule matched the code production points at, Runtime when none did.")
	} else {
		d.bullet("A pre-merge scan never uses production data, so every finding here is labelled Pre-merge review.")
	}
	d.Ln(2)
	d.h3("Fixes")
	d.bullet("A drop-in fix only adds code: it still parses with its imports, keeps function signatures, and the detector no longer matches it.")
	if in.Runtime != nil {
		d.bullet("Nothing is applied by itself. Accept opens a pull request into the repository's default branch, which your own checks must pass.")
	} else {
		d.bullet("Nothing is applied by itself. Accept opens a pull request into this branch, which your own checks must pass.")
	}
	if in.Model != "" {
		d.bullet(in.Agent + " checked rule findings and drafted fixes where a rule has none; its drafts pass the same checks. It never decides what a rule finding is.")
	} else {
		d.bullet(in.Agent + " was not used here: every finding and fix comes from the rules alone.")
	}
	d.Ln(2)
	if rt := in.Runtime; rt != nil {
		d.h3("This report")
		d.bullet(fmt.Sprintf("Rules %s; production over %s.", firstNonEmpty(in.Rules, "-"), firstNonEmpty(rt.Window, "the recent window")))
		d.bullet("Evidence is redacted: templates and counts, never raw log lines, payloads or personal data.")
	} else {
		d.h3("This scan")
		d.bullet(fmt.Sprintf("Rules %s, %s, %s.", firstNonEmpty(in.Rules, "-"), plural(in.Files, "file"), firstNonEmpty(langList(in.Languages), "no languages recorded")))
		d.bullet("Only findings and counts are kept; the code itself was deleted when the scan ended.")
	}
	if hasPro(a) {
		d.bullet("Pro detectors are named with their risk and fix; their detection logic is never shown.")
	}
}

func hasPro(a analysis) bool {
	for _, g := range a.Dets {
		if g.Rule.Pro {
			return true
		}
	}
	return false
}

// ---- section 5: the findings --------------------------------------------

func (d *doc) findingsList() {
	fs := d.in.Findings
	if len(fs) == 0 {
		return
	}
	d.section(70)
	sub := "Most urgent first. Open the console's Findings page for each fix and its full reasoning."
	if len(fs) > maxListed {
		sub = fmt.Sprintf("The %d most urgent of %d, most urgent first. The console's Findings page has them all, with each fix and its reasoning.", maxListed, len(fs))
	}
	d.h2(d.num(), "Findings", sub)
	cols := []col{{"Severity", 18, "L"}, {"Detector", 62, "L"}, {"Where", 58, "L"}, {"Fix", 40, "L"}}
	d.tableHead(cols)
	for i, f := range fs {
		if i == maxListed {
			break
		}
		d.rowBreak(cols, 9.5)
		y := d.GetY()
		sev := finding.SeverityOf(f)
		d.chip(marginL, y+2, sev, sevColor(sev))
		name := finding.FallbackName(f)
		if r, ok := d.in.Detectors[f.CheckID]; ok && r.Name != "" {
			name = r.Name
		}
		x := marginL + cols[0].w
		d.SetXY(x, y+1)
		d.font("", 8, cInk)
		d.CellFormat(cols[1].w-2, 4, d.tr(fit(d, name, cols[1].w-3)), "", 2, "L", false, 0, "")
		d.SetX(x)
		d.font("", 6.8, cMuted)
		d.CellFormat(cols[1].w-2, 3.6, d.tr(fit(d, catLabel(f.Category, d.in.Categories[f.Category]), cols[1].w-3)), "", 0, "L", false, 0, "")
		x += cols[1].w
		d.SetXY(x, y+1)
		loc := f.Location.File
		if f.Location.StartLine > 0 {
			loc += fmt.Sprintf(":%d", f.Location.StartLine)
		}
		d.font("", 8, cInk)
		d.CellFormat(cols[2].w-2, 4, d.tr(fitLeft(d, loc, cols[2].w-3)), "", 2, "L", false, 0, "")
		d.SetX(x)
		d.font("", 6.8, cMuted)
		sym := f.Location.Symbol
		if f.ThirdParty != "" {
			sym = strings.TrimSpace(sym + " (" + f.ThirdParty + ")")
		}
		if sym != "" {
			sym = "in " + sym
		}
		d.CellFormat(cols[2].w-2, 3.6, d.tr(fit(d, sym, cols[2].w-3)), "", 0, "L", false, 0, "")
		x += cols[2].w
		d.SetXY(x, y+1)
		d.font("", 8, cInk2)
		for _, line := range wrap2(d, routeLabel(finding.RouteOf(f).Key, d.in.Agent), cols[3].w-1) {
			d.SetX(x)
			d.CellFormat(cols[3].w, 3.6, d.tr(line), "", 2, "L", false, 0, "")
		}
		d.SetY(y + 9.5)
		d.hair(marginL, d.GetY(), pageW-marginR, d.GetY())
	}
}

// ---- section 4: recommended fixes -----------------------------------------

// fixRoutes are the four ways a fix is made, in the order the section shows
// them.
var fixRoutes = []string{finding.RouteRuleFix, finding.RouteModelFix, finding.RouteGuidance, finding.RouteModelFound}

const (
	maxFixGroups = 12 // detectors shown per route; the rest are counted
	maxWhere     = 6  // places listed per detector
	maxDiffLines = 26 // lines of an example change
)

type fixGroup struct {
	key  string
	name string
	fs   []finding.Finding
}

func (d *doc) routeIntro(key string) string {
	agent := d.in.Agent
	switch key {
	case finding.RouteRuleFix:
		into := "the branch"
		if d.in.Runtime != nil {
			into = "the repository's default branch"
		}
		return "A drop-in change from the rule's own template. It only adds code, keeps function signatures, and is checked before it is offered. Accept opens a pull request into " + into + "."
	case finding.RouteModelFix:
		return "The rule has no ready-made fix, so " + agent + " drafted one. It passed the same checks as a rule's fix; review it before you accept."
	case finding.RouteGuidance:
		return "No safe drop-in change exists for these, usually because the fix changes how the code behaves. What to do, in words."
	case finding.RouteModelFound:
		return "No rule matched. " + agent + " named the pattern, the engine confirmed it against the indexed code, and a fix was drafted where one passed the checks."
	}
	return ""
}

// recommendedFixes lists the fixes by how each was made. Findings from one
// detector share a fix, so each detector is shown once: one worked example
// of the change, and the other places it applies.
func (d *doc) recommendedFixes() {
	fs := d.in.Findings
	if len(fs) == 0 {
		return
	}
	byRoute := map[string][]*fixGroup{}
	index := map[string]*fixGroup{}
	for _, f := range fs { // already most urgent first
		r := finding.RouteOf(f).Key
		k := r + "|" + f.CheckID
		if f.AISuggested() {
			k += "|" + f.Title
		}
		g := index[k]
		if g == nil {
			g = &fixGroup{key: r, name: d.detectorName(f)}
			index[k] = g
			byRoute[r] = append(byRoute[r], g)
		}
		g.fs = append(g.fs, f)
	}
	d.AddPage()
	d.h2(d.num(), "Recommended fixes", "What to change, grouped by how each fix was made. Each detector is shown once, with one example of the change and the other places it applies; the console's Findings page has every fix and Accept.")
	// The four routes at a glance.
	d.routeTiles(byRoute)
	for _, r := range fixRoutes {
		gs := byRoute[r]
		if len(gs) == 0 {
			continue
		}
		n := 0
		for _, g := range gs {
			n += len(g.fs)
		}
		if d.GetY()+40 > pageH-marginB {
			d.AddPage()
		} else {
			d.Ln(3)
		}
		y := d.GetY()
		d.fill(routeColor(r))
		d.Rect(marginL, y+0.8, 2.2, 5, "F")
		d.SetXY(marginL+4.5, y)
		d.font("B", 12, cInk)
		d.CellFormat(contW-30, 6.5, d.tr(routeLabel(r, d.in.Agent)), "", 0, "L", false, 0, "")
		d.font("", 8.5, cInk2)
		d.CellFormat(25.5, 6.5, d.tr(plural(n, "finding")), "", 1, "R", false, 0, "")
		d.SetX(marginL + 4.5)
		d.font("", 8.5, cInk2)
		d.MultiCell(contW-4.5, 4.3, d.tr(d.routeIntro(r)), "", "L", false)
		d.Ln(3)
		for i, g := range gs {
			if i == maxFixGroups {
				rest := 0
				for _, h := range gs[i:] {
					rest += len(h.fs)
				}
				d.font("I", 8.5, cInk2)
				d.MultiCell(contW, 4.4, d.tr(fmt.Sprintf("%s from %s more %s: see the console's Findings page.", plural(rest, "more finding"), plural(len(gs)-i, "detector"), pick(len(gs)-i == 1, "is", "are"))), "", "L", false)
				break
			}
			d.fixGroup(g)
		}
	}
}

func (d *doc) detectorName(f finding.Finding) string {
	if r, ok := d.in.Detectors[f.CheckID]; ok && r.Name != "" {
		return r.Name
	}
	return finding.FallbackName(f)
}

// routeTiles shows the count of each route, in its colour.
func (d *doc) routeTiles(byRoute map[string][]*fixGroup) {
	gap := 3.0
	tw := (contW - gap*3) / 4
	y := d.GetY()
	for i, r := range fixRoutes {
		n := 0
		for _, g := range byRoute[r] {
			n += len(g.fs)
		}
		x := marginL + float64(i)*(tw+gap)
		d.fill(cPanel)
		d.RoundedRect(x, y, tw, 19, 2, "1234", "F")
		d.fill(routeColor(r))
		d.Rect(x, y+3, 1.2, 13, "F")
		d.SetXY(x+3, y+2)
		d.font("B", 14, cInk)
		d.CellFormat(tw-4, 7, fmt.Sprint(n), "", 2, "L", false, 0, "")
		// The group names are long ("New rule discovered by Tomosu
		// Agent"), so a name wraps onto a second line rather than being cut.
		d.font("", 7.5, cInk2)
		for _, line := range wrap2(d, routeLabel(r, d.in.Agent), tw-5) {
			d.SetX(x + 3)
			d.CellFormat(tw-4, 3.6, d.tr(line), "", 2, "L", false, 0, "")
		}
	}
	d.SetY(y + 24)
}

// wrap2 splits s into at most two lines of width w, shortening the second
// when it still does not fit.
func wrap2(d *doc, s string, w float64) []string {
	s = plain.Replace(s)
	if d.GetStringWidth(d.tr(s)) <= w {
		return []string{s}
	}
	words := strings.Fields(s)
	first := ""
	for i, word := range words {
		next := strings.TrimSpace(first + " " + word)
		if first != "" && d.GetStringWidth(d.tr(next)) > w {
			return []string{first, fit(d, strings.Join(words[i:], " "), w)}
		}
		first = next
	}
	return []string{fit(d, first, w)}
}

func (d *doc) fixGroup(g *fixGroup) {
	lead := g.fs[0]
	diff := diffLines(lead.Fix)
	text := ""
	if lead.Fix != nil {
		text = firstNonEmpty(lead.Fix.Guidance, lead.Reasoning.WhyThisFix)
		if g.key == finding.RouteGuidance && lead.Fix.NoDropIn != "" {
			text = strings.TrimSpace(text + " (No drop-in change: " + lead.Fix.NoDropIn + ")")
		}
	} else {
		text = lead.Reasoning.WhyThisFix
	}
	if g.key == finding.RouteModelFound && lead.Risk != "" && len(diff) == 0 {
		text = strings.TrimSpace(lead.Risk + " " + text)
	}
	// Room needed: heading, places, text, and the example change.
	need := 16.0 + float64(d.lineCount(text, contW-4))*4.3
	if len(diff) > 0 {
		need += float64(len(diff))*3.3 + 10
	}
	if need > pageH-marginT-marginB {
		need = 60
	}
	if d.GetY()+need > pageH-marginB {
		d.AddPage()
	}
	y := d.GetY()
	sev := g.top()
	d.chip(marginL, y, sev, sevColor(sev))
	d.SetXY(marginL+19, y)
	d.font("B", 10, cInk)
	d.CellFormat(contW-48, 5.5, d.tr(fit(d, g.name, contW-50)), "", 0, "L", false, 0, "")
	d.font("", 8.5, cInk2)
	d.CellFormat(29, 5.5, d.tr(plural(len(g.fs), "place")), "", 1, "R", false, 0, "")
	// Where it applies.
	var where []string
	for i, f := range g.fs {
		if i == maxWhere {
			where = append(where, fmt.Sprintf("+%d more", len(g.fs)-maxWhere))
			break
		}
		where = append(where, locOf(f))
	}
	d.SetX(marginL + 19)
	d.font("", 7.5, cMuted)
	d.MultiCell(contW-19, 3.8, d.tr(strings.Join(where, "   ")), "", "L", false)
	d.Ln(1.5)
	if text != "" {
		d.SetX(marginL + 2)
		d.font("", 8.5, cInk)
		d.MultiCell(contW-2, 4.3, d.tr(text), "", "L", false)
		d.Ln(1)
	}
	if len(diff) > 0 {
		label := "Example: " + locOf(lead)
		if !lead.Fix.HasChange() {
			label = "The code at " + locOf(lead)
		}
		if lead.Fix != nil && lead.Fix.Kind == finding.FixAIDraft {
			label += " · drafted by " + d.in.Agent + ", checked"
		}
		d.font("", 7, cMuted)
		d.SetX(marginL + 2)
		d.CellFormat(contW-2, 4, d.tr(fitLeft(d, label, contW-3)), "", 1, "L", false, 0, "")
		d.codeBox(diff)
	}
	if lead.Fix != nil && lead.Fix.BehaviorNote != "" {
		d.SetX(marginL + 2)
		d.font("I", 8, cInk2)
		d.MultiCell(contW-2, 4, d.tr("Note: "+lead.Fix.BehaviorNote), "", "L", false)
	}
	d.Ln(2)
	d.hair(marginL, d.GetY(), pageW-marginR, d.GetY())
	d.Ln(4)
}

func (g *fixGroup) top() string {
	var s sevCount
	for _, f := range g.fs {
		s.add(finding.SeverityOf(f))
	}
	return s.top()
}

func locOf(f finding.Finding) string {
	l := f.Location.File
	if f.Location.StartLine > 0 {
		l += fmt.Sprintf(":%d", f.Location.StartLine)
	}
	return l
}

// diffLines is the change to show: the fix's unified diff without its file
// headers, or else its before and after, at most maxDiffLines lines.
func diffLines(fx *finding.Fix) []string {
	if fx == nil {
		return nil
	}
	var out []string
	if fx.Patch != "" {
		for _, l := range strings.Split(strings.TrimRight(fx.Patch, "\n"), "\n") {
			if strings.HasPrefix(l, "--- ") || strings.HasPrefix(l, "+++ ") || strings.HasPrefix(l, "diff ") || strings.HasPrefix(l, "index ") {
				continue
			}
			out = append(out, l)
		}
	} else if strings.TrimSpace(fx.After) != "" {
		for _, l := range strings.Split(strings.TrimRight(fx.Before, "\n"), "\n") {
			out = append(out, "-"+l)
		}
		for _, l := range strings.Split(strings.TrimRight(fx.After, "\n"), "\n") {
			out = append(out, "+"+l)
		}
	} else if strings.TrimSpace(fx.Before) != "" {
		// No change to show (guidance): the code itself, unmarked.
		for _, l := range strings.Split(strings.TrimRight(fx.Before, "\n"), "\n") {
			out = append(out, " "+l)
		}
	}
	if len(out) > maxDiffLines {
		out = append(out[:maxDiffLines], "@@ … @@")
	}
	return out
}

// codeBox draws a diff: added lines on a green tint, removed lines on a red
// tint, the rest plain, in a monospaced font.
func (d *doc) codeBox(lines []string) {
	lh := 3.3
	x, w := marginL+2, contW-2
	d.SetFont("Courier", "", 7)
	for _, l := range lines {
		if d.GetY()+lh > pageH-marginB {
			d.AddPage()
			d.SetFont("Courier", "", 7)
		}
		y := d.GetY()
		bg, ink := cCode, cInk2
		switch {
		case strings.HasPrefix(l, "@@"):
			bg, ink, l = cCode, cMuted, "···"
		case strings.HasPrefix(l, "+"):
			bg, ink = cAdded, cInk
		case strings.HasPrefix(l, "-"):
			bg, ink = cRemoved, cInk
		}
		d.fill(bg)
		d.Rect(x, y, w, lh, "F")
		d.SetTextColor(ink.r, ink.g, ink.b)
		d.SetXY(x+1.2, y)
		d.CellFormat(w-2, lh, d.tr(fit(d, strings.ReplaceAll(l, "\t", "    "), w-3)), "", 1, "L", false, 0, "")
	}
	d.Ln(1.5)
}

// ---- drawing helpers ------------------------------------------------------

// section starts a section on the current page when at least need mm are
// left, otherwise on a new page.
func (d *doc) section(need float64) {
	if d.GetY()+need > pageH-marginB {
		d.AddPage()
		return
	}
	d.Ln(8)
}

type col struct {
	h     string
	w     float64
	align string
}

func (d *doc) tableHead(cols []col) {
	d.font("B", 7.5, cMuted)
	for i, c := range cols {
		ln := 0
		if i == len(cols)-1 {
			ln = 1
		}
		d.CellFormat(c.w, 6, d.tr(strings.ToUpper(c.h)), "", ln, c.align, false, 0, "")
	}
	d.draw(cInk2)
	d.SetLineWidth(0.3)
	d.Line(marginL, d.GetY(), pageW-marginR, d.GetY())
}

// rowBreak starts a new page, with the table head again, when the next row
// would not fit.
func (d *doc) rowBreak(cols []col, h float64) {
	if d.GetY()+h > pageH-marginB {
		d.AddPage()
		d.tableHead(cols)
	}
}

// num is the next section's number.
func (d *doc) num() string {
	d.n++
	return fmt.Sprint(d.n)
}

func (d *doc) h2(num, title, sub string) {
	d.font("B", 9, cAccent)
	d.CellFormat(contW, 5, num, "", 1, "L", false, 0, "")
	d.font("B", 15, cInk)
	d.CellFormat(contW, 8, d.tr(title), "", 1, "L", false, 0, "")
	if sub != "" {
		d.font("", 9, cInk2)
		d.MultiCell(contW, 4.6, d.tr(sub), "", "L", false)
	}
	d.Ln(4)
}

func (d *doc) h3(title string) {
	d.font("B", 10, cInk)
	d.CellFormat(contW, 6, d.tr(title), "", 1, "L", false, 0, "")
}

func (d *doc) bullet(s string) {
	y := d.GetY()
	d.fill(cMuted)
	d.Circle(marginL+1.6, y+2.3, 0.7, "F")
	d.SetX(marginL + 5)
	d.font("", 9, cInk)
	d.MultiCell(contW-5, 4.6, d.tr(s), "", "L", false)
	d.Ln(0.6)
}

func (d *doc) kv(k, v string) {
	if v == "" {
		return
	}
	d.SetX(marginL + 19)
	d.font("", 7.5, cMuted)
	y := d.GetY()
	d.CellFormat(28, 4.4, d.tr(k), "", 0, "L", false, 0, "")
	d.SetXY(marginL+47, y)
	d.font("", 8.5, cInk)
	d.MultiCell(contW-47, 4.4, d.tr(v), "", "L", false)
	d.Ln(0.4)
}

func (d *doc) chip(x, y float64, label string, c rgb) {
	d.fill(c)
	d.RoundedRect(x, y, 16, 5, 1.2, "1234", "F")
	d.SetXY(x, y)
	d.font("B", 7, cWhite)
	d.CellFormat(16, 5, d.tr(label), "", 0, "C", false, 0, "")
}

func (d *doc) chartTitle(x, y, w float64, t string) {
	d.SetXY(x, y)
	d.font("B", 9.5, cInk)
	d.CellFormat(w, 6, d.tr(t), "", 0, "L", false, 0, "")
}

type seg struct {
	v float64
	c rgb
}

type bar struct {
	Label string
	Segs  []seg
}

// hbars draws horizontal bars, stacked when a bar has several segments, with
// the label on the left and the total at the end of each bar. Bars share one
// scale, starting at zero.
func (d *doc) hbars(x, y, w float64, bars []bar, labelW, rowH float64, leftTrim bool) {
	max := 0.0
	for _, b := range bars {
		t := 0.0
		for _, s := range b.Segs {
			t += s.v
		}
		max = math.Max(max, t)
	}
	if max == 0 {
		return
	}
	plotW := w - labelW - 12
	barH := rowH * 0.62
	for i, b := range bars {
		by := y + float64(i)*(rowH+1.5)
		d.SetXY(x, by)
		d.font("", 8, cInk2)
		lbl := fit(d, b.Label, labelW-3)
		if !leftTrim {
			lbl = fitLeft(d, b.Label, labelW-3)
		}
		d.CellFormat(labelW-2, rowH, d.tr(lbl), "", 0, "R", false, 0, "")
		bx := x + labelW
		total := 0.0
		for _, s := range b.Segs {
			if s.v <= 0 {
				continue
			}
			sw := s.v / max * plotW
			d.fill(s.c)
			d.Rect(bx, by+(rowH-barH)/2, sw, barH, "F")
			bx += sw
			total += s.v
			// a thin surface gap between stacked segments
			d.fill(cWhite)
			d.Rect(bx-0.25, by+(rowH-barH)/2, 0.5, barH, "F")
		}
		d.SetXY(bx+1.2, by)
		d.font("B", 8, cInk)
		d.CellFormat(10, rowH, fmt.Sprint(int(total)), "", 0, "L", false, 0, "")
	}
	// baseline
	d.draw(cGrid)
	d.SetLineWidth(0.3)
	d.Line(x+labelW, y-1, x+labelW, y+float64(len(bars))*(rowH+1.5))
}

type slice struct {
	Label string
	V     float64
	C     rgb
}

func (d *doc) donut(cx, cy, r float64, ss []slice, centre, sub string) {
	total := 0.0
	for _, s := range ss {
		total += s.V
	}
	if total == 0 {
		return
	}
	a0 := -math.Pi / 2
	for _, s := range ss {
		if s.V <= 0 {
			continue
		}
		a1 := a0 + s.V/total*2*math.Pi
		pts := []fpdf.PointType{{X: cx, Y: cy}}
		steps := int(math.Max(4, (a1-a0)/(2*math.Pi)*90))
		for i := 0; i <= steps; i++ {
			a := a0 + (a1-a0)*float64(i)/float64(steps)
			pts = append(pts, fpdf.PointType{X: cx + r*math.Cos(a), Y: cy + r*math.Sin(a)})
		}
		d.fill(s.C)
		d.Polygon(pts, "F")
		if s.V < total {
			d.draw(cWhite)
			d.SetLineWidth(0.6)
			d.Line(cx, cy, cx+r*math.Cos(a0), cy+r*math.Sin(a0))
			d.Line(cx, cy, cx+r*math.Cos(a1), cy+r*math.Sin(a1))
		}
		a0 = a1
	}
	d.fill(cWhite)
	d.Circle(cx, cy, r*0.6, "F")
	d.SetXY(cx-r, cy-5)
	d.font("B", 15, cInk)
	d.CellFormat(2*r, 6.5, centre, "", 2, "C", false, 0, "")
	d.SetX(cx - r)
	d.font("", 7, cInk2)
	d.CellFormat(2*r, 3.5, d.tr(sub), "", 0, "C", false, 0, "")
	// legend with values, beside the donut
	lx, ly := cx+r+6, cy-float64(len(ss))*7/2+1
	for i, s := range ss {
		yy := ly + float64(i)*7
		d.fill(s.C)
		d.Rect(lx, yy+1, 3, 3, "F")
		d.SetXY(lx+4.5, yy)
		d.font("", 8.5, cInk2)
		d.CellFormat(16, 5, d.tr(s.Label), "", 0, "L", false, 0, "")
		d.font("B", 8.5, cInk)
		pct := ""
		if s.V > 0 {
			pct = fmt.Sprintf("  %d%%", int(math.Round(s.V/total*100)))
		}
		d.CellFormat(16, 5, fmt.Sprint(int(s.V))+pct, "", 0, "L", false, 0, "")
	}
}

func (d *doc) legend(x, y float64, ss []slice) {
	for _, s := range ss {
		d.fill(s.C)
		d.Rect(x, y+1, 3, 3, "F")
		d.SetXY(x+4.5, y)
		d.font("", 8, cInk2)
		w := d.GetStringWidth(s.Label) + 2
		d.CellFormat(w, 5, d.tr(s.Label), "", 0, "L", false, 0, "")
		x += w + 8
	}
}

func (d *doc) hair(x1, y1, x2, y2 float64) {
	d.draw(cGrid)
	d.SetLineWidth(0.2)
	d.Line(x1, y1, x2, y2)
}

func (d *doc) font(style string, size float64, c rgb) {
	d.SetFont("Helvetica", style, size)
	d.SetTextColor(c.r, c.g, c.b)
}
func (d *doc) fill(c rgb) { d.SetFillColor(c.r, c.g, c.b) }
func (d *doc) draw(c rgb) { d.SetDrawColor(c.r, c.g, c.b); d.SetFillColor(c.r, c.g, c.b) }

// ---- text helpers --------------------------------------------------------

// plain swaps characters the built-in PDF fonts lack for plain ones.
var plain = strings.NewReplacer("→", "->", "←", "<-", "≥", ">=", "≤", "<=", "✓", "ok", "✗", "x", "\t", "    ")

// fit shortens s with an ellipsis so it fits in w at the current font.
func fit(d *doc, s string, w float64) string {
	s = plain.Replace(s)
	if d.GetStringWidth(d.tr(s)) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 1 && d.GetStringWidth(d.tr(string(r)+"…")) > w {
		r = r[:len(r)-1]
	}
	return string(r) + "…"
}

// fitLeft shortens s from the left, keeping the end (file names).
func fitLeft(d *doc, s string, w float64) string {
	s = plain.Replace(s)
	if d.GetStringWidth(d.tr(s)) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 1 && d.GetStringWidth(d.tr("…"+string(r))) > w {
		r = r[1:]
	}
	return "…" + string(r)
}

func sevColor(s string) rgb {
	switch s {
	case finding.SeverityCritical:
		return cCritical
	case finding.SeverityHigh:
		return cHigh
	}
	return cLow
}

// routeColor is each route's colour, in the categorical order, so a route
// looks the same in every chart and section.
func routeColor(key string) rgb {
	for i, k := range finding.RouteOrder {
		if k == key {
			return series[i%len(series)]
		}
	}
	return cMuted
}

func routeLabel(key, agent string) string {
	switch key {
	case finding.RouteRuleFix:
		return "Rule Passed with Code Fix"
	case finding.RouteModelFix:
		return "Rule updated by " + agent
	case finding.RouteGuidance:
		return "Rule Passed with Guidance"
	case finding.RouteModelFound:
		return "New rule discovered by " + agent
	case finding.RouteRuntimeOnly:
		return "Runtime"
	}
	return key
}

func visibilityLabel(v string) string {
	switch v {
	case "public":
		return "Public on GitHub"
	case "private":
		return "Private on GitHub"
	}
	return "-"
}

func runningLabel(rt *Runtime) string {
	v := strings.Join(rt.Versions, ", ")
	if v == "" {
		v = "no version reported"
	}
	return v + " · " + plural(rt.Instances, "instance")
}

func codeRead(in Input) string {
	s := plural(in.Files, "file")
	if in.Lines > 0 {
		s += fmt.Sprintf(", %s lines", thousands(in.Lines))
	}
	if l := langList(in.Languages); l != "" {
		s += " · " + l
	}
	return s
}

func langList(ls []string) string {
	var out []string
	for _, l := range ls {
		if l != "" {
			out = append(out, upperFirst(l))
		}
	}
	return strings.Join(out, ", ")
}

func thousands(n int) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func short(c string) string {
	if c == "" {
		return "-"
	}
	if len(c) > 12 {
		return c[:12]
	}
	return c
}

func suffix(sep, s string) string {
	if s == "" {
		return ""
	}
	return sep + s
}

func dash(n int) string {
	if n == 0 {
		return "-"
	}
	return fmt.Sprint(n)
}

// plural writes "1 finding" / "3 findings", or uses the given forms.
func plural(n int, forms ...string) string {
	one, many := forms[0], forms[0]+"s"
	if len(forms) > 1 {
		many = forms[1]
	} else if strings.HasSuffix(one, "y") && !strings.HasSuffix(one, "ey") {
		many = strings.TrimSuffix(one, "y") + "ies"
	}
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func pick(c bool, a, b string) string {
	if c {
		return a
	}
	return b
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}
