// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// The Production Context Graph page (/graph):
// the free local graph of how code and production connect, for up to five
// repositories. The paid layers (infrastructure, history, community,
// other customers) are shown locked, like the PRI card, and lead to
// /graph/unlock.

import (
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/ctxgraph"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// ContextGraph builds the current free graph.
type ContextGraph interface {
	Graph() *ctxgraph.Graph
}

func (s *server) graphRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /graph/unlock", s.graphUnlockPage)
	if s.cfg.Graph == nil {
		return
	}
	mux.HandleFunc("GET /graph", s.graphPage)
	mux.HandleFunc("GET /api/graph", s.apiGraph)
	mux.HandleFunc("GET /api/graph/actions", s.apiGraphActions)
}

// apiGraphActions lists what needs a person, ranked, optionally for one
// business area.
func (s *server) apiGraphActions(w http.ResponseWriter, r *http.Request) {
	set := s.actions(r.Context(), s.cfg.Graph.Graph()).forView(r.URL.Query().Get("area"))
	counts := map[string]int{}
	for _, l := range laneOrder {
		counts[l] = set.Counts[l]
	}
	acts := set.All
	if acts == nil {
		acts = []Action{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": len(acts), "lanes": counts, "actions": acts})
}

func graphDepth(r *http.Request) int {
	d, _ := strconv.Atoi(r.URL.Query().Get("depth"))
	if d < 1 || d > 4 {
		d = 3
	}
	return d
}

func (s *server) apiGraph(w http.ResponseWriter, r *http.Request) {
	g := s.cfg.Graph.Graph()
	q := r.URL.Query()
	if rp := q.Get("repo"); rp != "" { // optional: one repository
		if !strings.HasPrefix(rp, "repo:") {
			rp = ctxgraph.RepoID(rp)
		}
		if g.Node(rp) == nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "no repository " + q.Get("repo")})
			return
		}
		g = g.RepoScope(rp)
	}
	out := g
	switch q.Get("view") {
	case "system":
		out = g.SystemMap()
	case "area":
		if out = g.AreaView(q.Get("area")); out == nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "no area " + q.Get("area")})
			return
		}
	}
	if f := q.Get("focus"); f != "" {
		if out = g.Focus(f, graphDepth(r), 1<<20); out == nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "no node " + f})
			return
		}
	}
	format := q.Get("format")
	switch format {
	case "graphml":
		w.Header().Set("Content-Type", "application/graphml+xml")
		w.Header().Set("Content-Disposition", `attachment; filename="production-context.graphml"`)
	case "cypher":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="production-context.cypher"`)
	case "", "json":
		w.Header().Set("Content-Type", "application/json")
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "format must be json, graphml or cypher"})
		return
	}
	_ = out.Export(w, format)
}

// gNode is a node placed on the drawing.
type gNode struct {
	ctxgraph.Node
	X, Y     int
	Focus    bool
	Href     string
	Short    string
	ShortS   string
	More     int
	Findings int
	// MoreBox marks the "+N more" box at the end of a column.
	MoreBox bool
}

// gEdge is an edge on the drawing.
type gEdge struct {
	D, Type, Tip string
	Hot          bool
}

// colSpec is one column of a drawing: its title and the node types in it.
type colSpec struct {
	Title string
	Types []string
	// More is the key in Graph.More counting what the column left out.
	More string
}

var (
	codeCols = []colSpec{{"Code", []string{ctxgraph.Repo, ctxgraph.File}, ""}, {"Functions", []string{ctxgraph.Function}, ""},
		{"Endpoints", []string{ctxgraph.Endpoint}, ""}, {"Services", []string{ctxgraph.Service}, ""},
		{"Dependencies", []string{ctxgraph.Dependency}, ""}, {"Findings and fixes", []string{ctxgraph.Finding, ctxgraph.Fix}, ""}}
	systemCols = []colSpec{{"Business areas", []string{ctxgraph.AreaNode}, "areas"}, {"Services", []string{ctxgraph.Service}, ""},
		{"Depends on", []string{ctxgraph.Dependency, ctxgraph.DepKind}, ""}}
	areaCols = []colSpec{{"Endpoints", []string{ctxgraph.Endpoint}, "endpoints"}, {"Functions", []string{ctxgraph.Function}, "functions"},
		{"Depends on", []string{ctxgraph.DepKind, ctxgraph.Dependency}, ""}}
)

const (
	gW, gH, gColW, gRowH, gTop = 150, 38, 172, 50, 30
	// system and area views use larger boxes, further apart.
	sW, sH, sColW, sRowH = 190, 46, 248, 62
)

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

type colTitle struct {
	X int
	T string
}

// drawing is a laid-out graph.
type drawing struct {
	Nodes  []gNode
	Edges  []gEdge
	Titles []colTitle
	W, H   int
	BoxW   int
	BoxH   int
	// The "Needs you" column: action cards and their lines; DX moves the
	// rest of the drawing right to make room.
	DX       int
	Acts     []gAct
	ActEdges []gActEdge
	ActTitle string
}

// layout places a graph in columns. keepOrder keeps each column in the
// graph's own order (the system and area views are ranked already).
func layout(g *ctxgraph.Graph, cols []colSpec, focus string, keepOrder, big bool, href func(ctxgraph.Node) string) drawing {
	bw, bh, cw, rh := gW, gH, gColW, gRowH
	if big {
		bw, bh, cw, rh = sW, sH, sColW, sRowH
	}
	colOf := map[string]int{}
	for i, c := range cols {
		for _, t := range c.Types {
			colOf[t] = i
		}
	}
	per := make([][]ctxgraph.Node, len(cols))
	for _, n := range g.Nodes {
		if c, ok := colOf[n.Type]; ok {
			per[c] = append(per[c], n)
		}
	}
	if !keepOrder {
		for _, c := range per {
			sort.SliceStable(c, func(i, j int) bool {
				if c[i].Type != c[j].Type {
					return c[i].Type == ctxgraph.Repo || c[i].Type == ctxgraph.Finding
				}
				if c[i].Hot != c[j].Hot {
					return c[i].Hot
				}
				return c[i].Label < c[j].Label
			})
		}
	}
	d := drawing{BoxW: bw, BoxH: bh}
	pos := map[string][2]int{}
	rows, used := 0, 0
	lab, sub := 24, 28
	if big {
		lab, sub = 30, 34
	}
	for ci, c := range per {
		more := 0
		if k := cols[ci].More; k != "" {
			more = g.More[k]
		}
		if len(c) == 0 && more == 0 {
			continue
		}
		x := 10 + used*cw
		used++
		d.Titles = append(d.Titles, colTitle{x, cols[ci].Title})
		n := len(c)
		for ri, nd := range c {
			y := gTop + ri*rh
			pos[nd.ID] = [2]int{x, y}
			f := 0
			if v, ok := nd.Props["findings"]; ok {
				f = int(num(v))
			}
			d.Nodes = append(d.Nodes, gNode{Node: nd, X: x, Y: y, Focus: nd.ID == focus, More: g.More[nd.ID], Short: trunc(nd.Label, lab), ShortS: trunc(nd.Sub, sub), Href: href(nd), Findings: f})
		}
		if more > 0 {
			d.Nodes = append(d.Nodes, gNode{Node: ctxgraph.Node{ID: "more:" + cols[ci].Title, Label: fmt.Sprintf("+%d more", more), Sub: "see the cards below"}, X: x, Y: gTop + n*rh, MoreBox: true,
				Short: fmt.Sprintf("+%d more", more), ShortS: "see the cards below"})
			n++
		}
		if n > rows {
			rows = n
		}
	}
	for _, e := range g.Edges {
		a, okA := pos[e.From]
		b, okB := pos[e.To]
		if !okA || !okB {
			continue
		}
		x1, y1, x2, y2 := a[0]+bw, a[1]+bh/2, b[0], b[1]+bh/2
		if b[0] < a[0] {
			x1, x2 = a[0], b[0]+bw
		} else if b[0] == a[0] {
			x1, x2 = a[0]+bw, b[0]+bw
		}
		mx := (x1 + x2) / 2
		if x1 == x2 {
			mx = x1 + 28
		}
		tip := e.Type
		if c := num(e.Props["calls"]); c > 0 {
			er, _ := rate(e.Props["error_rate"])
			tip = fmt.Sprintf("%s calls, %s errors", count(e.Props["calls"]), er)
		}
		hotEdge := e.Type == ctxgraph.FoundIn || e.Type == ctxgraph.FiredOn || num(e.Props["error_rate"]) >= 0.05
		d.Edges = append(d.Edges, gEdge{D: fmt.Sprintf("M%d %d C%d %d, %d %d, %d %d", x1, y1, mx, y1, mx, y2, x2, y2), Type: e.Type, Tip: tip, Hot: hotEdge})
	}
	d.W, d.H = 10+used*cw, gTop+rows*rh+10
	return d
}

type focusOpt struct{ ID, Label string }

// crumb is one step of the trail at the top of the graph.
type crumb struct{ Label, Href string }

func graphHref(v url.Values) string { return "/graph?" + v.Encode() }

// repoQ adds the repository a view is scoped to.
func repoQ(rp string, v url.Values) url.Values {
	if rp != "" {
		v.Set("repo", strings.TrimPrefix(rp, "repo:"))
	}
	return v
}

func (s *server) graphPage(w http.ResponseWriter, r *http.Request) {
	whole := s.cfg.Graph.Graph()
	q := r.URL.Query()
	depth := graphDepth(r)
	focus, area := q.Get("focus"), q.Get("area")
	if strings.HasPrefix(focus, "area:") { // an older Jump to link
		area, focus = strings.TrimPrefix(focus, "area:"), ""
	}
	if focus != "" && whole.Node(focus) == nil {
		focus = ""
	}
	// The graph is drawn one repository at a time. A repository picked from
	// the list (or an older link that focused one) scopes it; a link to a
	// node scopes it to that node's repository; otherwise the first.
	var repos []focusOpt
	for _, n := range whole.Nodes {
		if n.Type == ctxgraph.Repo {
			repos = append(repos, focusOpt{n.ID, n.Label})
		}
	}
	rp := q.Get("repo")
	if rp != "" && !strings.HasPrefix(rp, "repo:") {
		rp = ctxgraph.RepoID(rp)
	}
	if strings.HasPrefix(focus, "repo:") {
		rp, focus = focus, ""
	}
	if whole.Node(rp) == nil {
		rp = ""
	}
	if rp == "" && focus != "" {
		rp = whole.RepoOf(focus)
	}
	if rp == "" && len(repos) > 0 {
		rp = repos[0].ID
	}
	full := whole.RepoScope(rp)
	if focus != "" && full.Node(focus) == nil {
		if q.Get("repo") != "" && whole.RepoOf(focus) != "" {
			focus = "" // another repository was picked: open its system map
		} else {
			full = whole // a node no repository holds (a service without code)
		}
	}
	href := func(v url.Values) string {
		if rp != "" {
			v.Set("repo", strings.TrimPrefix(rp, "repo:"))
		}
		return graphHref(v)
	}
	data0 := map[string]any{"Repo": rp, "RepoQ": strings.TrimPrefix(rp, "repo:")}
	areas, areaOf := full.Areas()
	sorted := ctxgraph.SortedAreas(areas)
	data := map[string]any{"Updated": time.Now().Local().Format("15:04:05"), "Product": brand.DisplayName, "Depth": depth, "Focus": focus, "Stats": full.Stats(), "Full": full,
		"Locked": ctxgraph.LockedLayers, "Free": ctxgraph.FreeRepos, "Depths": []int{1, 2, 3, 4}, "AreaCount": len(areas), "WholeStats": whole.Stats(), "Whole": whole}
	for k, v := range data0 {
		data[k] = v
	}
	var areaOpts, svcs []focusOpt
	for _, a := range sorted {
		if a.Kind != ctxgraph.Platform {
			areaOpts = append(areaOpts, focusOpt{"area:" + a.Name, a.Name})
		}
	}
	for _, n := range full.Nodes {
		switch n.Type {
		case ctxgraph.Service:
			l := n.Label
			if n.Sub != "" {
				l += " (" + n.Sub + ")"
			}
			svcs = append(svcs, focusOpt{n.ID, l})
		}
	}
	var repoOpts []focusOpt
	for _, o := range repos {
		repoOpts = append(repoOpts, focusOpt{strings.TrimPrefix(o.ID, "repo:"), o.Label})
	}
	data["AreaOpts"], data["Services"], data["Repos"] = areaOpts, svcs, repoOpts
	trail := []crumb{{"System", href(url.Values{})}}
	var g *ctxgraph.Graph
	var dr drawing
	switch {
	case focus != "": // code level
		data["Level"] = "code"
		g = full.Focus(focus, depth, 12)
		dr = layout(g, codeCols, focus, false, false, func(n ctxgraph.Node) string {
			return href(url.Values{"focus": {n.ID}, "depth": {strconv.Itoa(depth)}})
		})
		sel := *full.Node(focus)
		if a := areaOf[focus]; a != "" {
			trail = append(trail, crumb{a, href(url.Values{"area": {a}})})
		}
		trail = append(trail, crumb{sel.Label, ""})
		data["Sel"], data["SelLink"] = sel, nodeLink(sel)
		var props []focusOpt
		for k, v := range sel.Props {
			if v == nil || fmt.Sprint(v) == "" || fmt.Sprint(v) == "[]" {
				continue
			}
			props = append(props, focusOpt{strings.ReplaceAll(k, "_", " "), propText(v)})
		}
		sort.Slice(props, func(i, j int) bool { return props[i].ID < props[j].ID })
		data["Props"] = props
		data["Export"] = url.Values{"focus": {focus}, "depth": {strconv.Itoa(depth)}}.Encode()
		data["Cards"] = graphCards(g)
	case area != "": // one business area
		g = full.AreaView(area)
		if g == nil {
			http.Redirect(w, r, href(url.Values{}), http.StatusSeeOther)
			return
		}
		data["Level"] = "area"
		var ar *ctxgraph.Area
		for _, a := range sorted {
			if strings.EqualFold(a.Name, area) {
				ar = a
			}
		}
		if ar == nil && strings.EqualFold(area, "Platform") {
			ar = &ctxgraph.Area{Name: "Platform", Kind: ctxgraph.Platform, Findings: map[string]int{}}
		}
		data["Area"] = ar
		trail = append(trail, crumb{ar.Name, ""})
		dr = layout(g, areaCols, "", true, true, func(n ctxgraph.Node) string {
			if n.Type == ctxgraph.DepKind {
				return ""
			}
			return href(url.Values{"focus": {n.ID}})
		})
		data["Export"] = repoQ(rp, url.Values{"view": {"area"}, "area": {ar.Name}}).Encode()
		data["Cards"] = graphCards(g)
		data["AreaFns"] = areaFunctions(g, href)
	default: // the system map
		data["Level"] = "system"
		g = full.SystemMap()
		dr = layout(g, systemCols, "", true, true, func(n ctxgraph.Node) string {
			switch n.Type {
			case ctxgraph.AreaNode:
				return href(url.Values{"area": {n.Label}})
			case ctxgraph.Service:
				return href(url.Values{"focus": {n.ID}})
			}
			return ""
		})
		data["Export"] = repoQ(rp, url.Values{"view": {"system"}}).Encode()
		data["Cards"] = graphCards(g)
		data["AreaRows"] = areaRows(sorted, href)
	}
	data["Trail"] = trail
	if lvl := data["Level"]; lvl != "code" && len(dr.Nodes) > 0 && q.Get("actions") != "off" {
		all := q.Get("actions") == "all"
		v := url.Values{"actions": {"all"}}
		if area != "" {
			v.Set("area", area)
		}
		set := s.actions(r.Context(), full).forRepo(rp).forView(map[bool]string{true: area}[lvl == "area"])
		dr = withActions(dr, set, all, href(v))
		data["ActCounts"] = set.Counts
		for _, a := range set.All {
			if a.Area != "" && lvl == "system" {
				data["TopAct"] = a
				break
			}
		}
		data["HasActs"] = len(set.All) > 0
	}
	if len(dr.Nodes) > 0 {
		data["Draw"] = dr
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pageTmpl.ExecuteTemplate(w, "ctxgraph", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// areaRow is one row of the Business areas card.
type areaRow struct {
	Name, Kind, Href, Requests, Errors string
	Bad                                bool
	Endpoints, Functions, Findings     int
	Sev                                string
	Uses                               string
}

func areaRows(areas []*ctxgraph.Area, href func(url.Values) string) []areaRow {
	var out []areaRow
	for _, a := range areas {
		er, bad := rate(a.ErrorRate())
		sev := ""
		for _, s := range []string{"Critical", "High", "Low"} {
			if a.Findings[s] > 0 {
				sev = s
				break
			}
		}
		out = append(out, areaRow{Name: a.Name, Kind: a.Kind, Href: href(url.Values{"area": {a.Name}}), Requests: count(a.Requests), Errors: er, Bad: bad,
			Endpoints: len(a.Endpoints), Functions: len(a.Functions), Findings: a.FindingCount(), Sev: sev, Uses: strings.Join(a.Uses, ", ")})
	}
	return out
}

// areaFunctions are the functions of an area view with open findings.
func areaFunctions(g *ctxgraph.Graph, href func(url.Values) string) []gRow {
	var out []gRow
	for _, n := range g.Nodes {
		if n.Type != ctxgraph.Function || num(n.Props["findings"]) == 0 {
			continue
		}
		out = append(out, gRow{Name: n.Label, Sub: n.Sub, Href: href(url.Values{"focus": {n.ID}}), Sev: n.Severity, Requests: count(n.Props["findings"])})
	}
	return out
}

func propText(v any) string {
	switch x := v.(type) {
	case float64:
		if x < 1 && x > 0 {
			return fmt.Sprintf("%.1f%%", x*100)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case []any:
		var p []string
		for _, e := range x {
			p = append(p, fmt.Sprint(e))
		}
		return strings.Join(p, ", ")
	case []string:
		return strings.Join(x, ", ")
	}
	return fmt.Sprint(v)
}

// nodeLink is the console page for a node, when it has one.
func nodeLink(n ctxgraph.Node) string {
	switch n.Type {
	case ctxgraph.Finding:
		return "/findings/" + url.PathEscape(strings.TrimPrefix(n.ID, "find:"))
	case ctxgraph.Service:
		return "/services/" + strings.TrimPrefix(n.ID, "svc:")
	case ctxgraph.Repo:
		return "/findings?" + url.Values{"repo": {n.Repo}}.Encode()
	case ctxgraph.Fix:
		if u, _ := n.Props["url"].(string); u != "" {
			return u
		}
	}
	return ""
}

// connects is the finding page's "How this connects" chain.
type connectsView struct {
	Chain []ctxgraph.Node
	Href  string
}

func (s *server) connects(findingID string) *connectsView {
	if s.cfg.Graph == nil {
		return nil
	}
	g := s.cfg.Graph.Graph()
	chain := g.Path(findingID)
	if len(chain) < 2 {
		return nil
	}
	return &connectsView{Chain: chain, Href: "/graph?" + url.Values{"focus": {ctxgraph.FindingID(findingID)}}.Encode()}
}

func (s *server) graphUnlockPage(w http.ResponseWriter, r *http.Request) {
	data := map[string]any{"Product": brand.DisplayName, "Back": safeNext(r.URL.Query().Get("back")), "Live": s.cfg.PRI != nil, "Open": false,
		"St": cloudclient.Status{}, "Free": ctxgraph.FreeRepos}
	if p := s.cfg.PRI; p != nil {
		st := p.Status()
		data["Open"], data["St"] = st.Open, st
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.ExecuteTemplate(w, "graphunlock", data)
}

var graphTypeColor = map[string]string{ctxgraph.Repo: "#64748b", ctxgraph.File: "#3b82f6", ctxgraph.Function: "#0f766e", ctxgraph.Endpoint: "#16a34a",
	ctxgraph.Service: "#6366f1", ctxgraph.Dependency: "#0891b2", ctxgraph.Finding: "#dc2626", ctxgraph.Fix: "#ea580c",
	ctxgraph.AreaNode: "#b45309", ctxgraph.DepKind: "#0891b2"}

func gColor(t string) template.CSS { return template.CSS(graphTypeColor[t]) }

const ctxGraphHTML = `{{define "graphlock"}}<a class="glayer locked" href="/graph/unlock?back={{.}}" title="Part of the paid graph: unlock it with {{product}} cloud">{{template "lockicon"}}</a>{{end}}
{{define "connects"}}<div class="card gconn"><div class="sthead"><h3>How this connects</h3><a class="muted" href="{{.Href}}">Open in Production Context Graph →</a></div><div class="gchain">{{range $i, $n := .Chain}}{{if $i}}<span class="garrow">→</span>{{end}}<span class="gpill" style="--gc:{{gcolor $n.Type}}"><b>{{$n.Label}}</b><small>{{$n.Type}}{{with $n.Sub}} · {{.}}{{end}}</small></span>{{end}}</div>
<a class="glocked" href="/graph/unlock?back=/findings">{{template "lockicon"}} Learning signals and the infrastructure behind it · Unlock to get this feature</a></div>{{end}}
{{define "ctxgraph"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Production Context Graph · {{.Product}}</title>{{template "style"}}</head><body data-autorefresh="15"><main class="wide">
{{template "nav" "graph"}}
<div class="pagehead"><div><h1>Production Context Graph</h1><div class="sub">Your business areas, the services behind them and what they depend on.</div></div><div class="gupd" title="The graph updates by itself every 15 seconds, like Runtime">Live · updated {{.Updated}}</div></div>
<form class="gbar" method="get" action="/graph">
<nav class="gtrail" aria-label="Where you are">{{range $i, $c := .Trail}}{{if $i}}<span class="gsep">›</span>{{end}}{{if $c.Href}}<a href="{{$c.Href}}">{{$c.Label}}</a>{{else}}<strong>{{$c.Label}}</strong>{{end}}{{end}}</nav>
{{with .Repos}}<label>Repository <select name="repo" data-autosubmit>{{range .}}<option value="{{.ID}}"{{if eq .ID $.RepoQ}} selected{{end}}>{{.Label}}</option>{{end}}</select></label>{{end}}
{{if eq .Level "code"}}<input type="hidden" name="focus" value="{{.Focus}}"><label>Depth <select name="depth" data-autosubmit>{{range $d := .Depths}}<option value="{{$d}}"{{if eq $d $.Depth}} selected{{end}}>{{$d}} step{{if gt $d 1}}s{{end}}</option>{{end}}</select></label>{{end}}
<noscript><button class="secondary compact" type="submit">Show</button></noscript>
<div class="glayers"><span class="glayer on">Code</span><span class="glayer on">Production</span>{{if .Locked}}<a class="glayer locked gpro" href="/graph/unlock?back=/graph" title="Pro adds {{range $i, $l := .Locked}}{{if $i}}, {{end}}{{$l}}{{end}} to this graph">{{template "lockicon"}} Unlock Pro: see the blast radius of every deploy, package and version upgrade, plus 20+ more signals</a>{{end}}</div>
</form>
{{with .Full.MoreRepos}}<div class="banner">Showing {{$.Free}} of {{add (len .) $.Free}} repositories: the ones production runs first. The other {{len .}} are in the paid graph. <a href="/graph/unlock?back=/graph">Unlock to get this feature</a></div>{{end}}
<div class="tiles gstats">
<div class="tile"><b>{{.AreaCount}}</b><span>business areas</span></div>
<div class="tile"><b>{{.Stats.ServicesLinked}} / {{.Stats.Services}}</b><span>services linked to code</span></div>
<div class="tile"><b>{{.Stats.EndpointsLinked}} / {{.Stats.Endpoints}}</b><span>endpoints linked to functions</span></div>
<div class="tile"><b>{{index .Stats.ByType "finding"}}</b><span>findings placed on the graph</span></div>
</div>
{{if not .Draw}}<div class="card muted">Nothing to draw yet. The graph fills in as code indexes arrive and production sends data: see <a href="/health">Setup health</a>.</div>{{else}}{{with .Draw}}
<div class="gwrap">
<div class="card gcanvas" data-graph>
<div class="gview">
<div class="gtools" role="toolbar" aria-label="Graph view"><button type="button" class="ib" data-graph-zoom="out" title="Zoom out" aria-label="Zoom out"><svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="11" cy="11" r="6.5"/><path d="M8 11h6M16 16l4 4"/></svg></button><button type="button" class="ib" data-graph-zoom="fit" title="Fit to the window" aria-label="Fit to the window"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M9 4H4v5M15 4h5v5M9 20H4v-5M15 20h5v-5"/><rect x="8.5" y="8.5" width="7" height="7" rx="1.5"/></svg></button><button type="button" class="ib" data-graph-zoom="in" title="Zoom in" aria-label="Zoom in"><svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="11" cy="11" r="6.5"/><path d="M8 11h6M11 8v6M16 16l4 4"/></svg></button><button type="button" class="ib gfs" data-graph-full title="Full screen (Esc to close)" aria-label="Full screen"><svg class="gfs-open" viewBox="0 0 24 24" aria-hidden="true"><path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5"/></svg><svg class="gfs-close" viewBox="0 0 24 24" aria-hidden="true"><path d="M9 4v5H4M15 4v5h5M9 20v-5H4M15 20v-5h5"/></svg></button></div>
<div class="gscroll"><svg viewBox="0 0 {{.W}} {{.H}}" width="{{.W}}" height="{{.H}}" data-w="{{.W}}" data-h="{{.H}}" role="img" aria-label="Production Context Graph">
{{with .ActTitle}}<text class="gct" x="10" y="14">{{.}}</text>{{end}}{{range .ActEdges}}<path class="gae" d="{{.D}}" style="stroke:{{.Color}}"><title>{{.Tip}}</title></path>{{end}}
{{range .Acts}}<a href="{{.Href}}"{{if .External}} target="_blank" rel="noopener"{{end}}><g class="gn gact{{if .MoreBox}} gmore{{end}}" transform="translate(10,{{.Y}})"><title>{{.Title}}{{with .Why}} — first because: {{.}}{{end}}</title>{{if .MoreBox}}<rect class="gbox" width="300" height="40" rx="9"/><text x="13" y="17" class="gl">{{.Short}}</text><text x="13" y="32" class="gs">{{.ShortD}}</text>{{else}}<rect class="gbox" width="300" height="56" rx="9"/><rect class="gtag" width="4" height="56" rx="2" style="fill:{{.Color}}"/><text x="13" y="16" class="glane" style="fill:{{.Color}}">{{.LaneUp}}</text><text x="13" y="35" class="gl">{{.Short}}</text><text x="13" y="50" class="gs">{{.ShortD}}</text><rect class="gbtn" x="{{.BtnX}}" y="5" width="{{.BtnW}}" height="16" rx="5"/><text class="gbtnt" x="{{.BtnTX}}" y="16.5" text-anchor="middle">{{.Button}}</text>{{end}}</g></a>{{end}}
<g transform="translate({{.DX}},0)">{{range .Titles}}<text class="gct" x="{{.X}}" y="14">{{.T}}</text>{{end}}
{{range .Edges}}<path class="ge{{if .Hot}} hot{{end}}" d="{{.D}}"><title>{{.Tip}}</title></path>{{end}}
{{$bw := .BoxW}}{{$bh := .BoxH}}{{range .Nodes}}{{if .Href}}<a href="{{.Href}}">{{end}}<g class="gn{{if .Focus}} focus{{end}}{{if .Hot}} hot sev-{{lower .Severity}}{{end}}{{if .MoreBox}} gmore{{end}}{{if eq .Type "area"}} garea k-{{index .Props "kind"}}{{end}}" transform="translate({{.X}},{{.Y}})"><title>{{.Label}}{{with .Sub}} — {{.}}{{end}}</title><rect class="gbox" width="{{$bw}}" height="{{$bh}}" rx="9"/>{{if not .MoreBox}}<rect class="gtag" width="4" height="{{$bh}}" rx="2" style="fill:{{gcolor .Type}}"/>{{end}}<text x="13" y="{{if gt $bh 40}}20{{else}}16{{end}}" class="gl">{{.Short}}</text><text x="13" y="{{if gt $bh 40}}36{{else}}30{{end}}" class="gs">{{if or (eq .Type "area") .MoreBox}}{{.ShortS}}{{else}}{{.Type}}{{with .ShortS}} · {{.}}{{end}}{{end}}</text>{{if .Findings}}<g class="gbadge sev-{{lower .Severity}}" transform="translate({{add $bw -14}},{{if gt $bh 40}}14{{else}}12{{end}})"><circle r="9"/><text text-anchor="middle" y="3.5">{{.Findings}}</text></g>{{end}}{{if .More}}<text x="{{add $bw -4}}" y="{{add $bh -6}}" text-anchor="end" class="gm">+{{.More}}</text>{{end}}</g>{{if .Href}}</a>{{end}}{{end}}
</g></svg></div></div></div>
{{end}}
<div class="card gside">{{if eq .Level "system"}}<div class="lab" style="color:{{gcolor "area"}}">System map</div><h3 style="margin:4px 0 6px">{{.AreaCount}} business area{{if ne .AreaCount 1}}s{{end}}</h3>
{{with .TopAct}}<p style="margin:0 0 8px"><strong style="color:{{.Color}}">{{.Area}}</strong> needs you most: {{.Title}}.</p>{{end}}{{if .HasActs}}<p class="muted" style="margin:0 0 8px">Highest impact first. Hover a card to see why.</p>{{end}}
<p class="muted" style="margin:0">Rename, merge or split them with <span class="code">areas.yaml</span> in the engine's data folder.</p>
{{else if eq .Level "area"}}{{with .Area}}<div class="lab" style="color:{{gcolor "area"}}">Business area · {{.Kind}}</div><h3 style="margin:4px 0 6px">{{.Name}}</h3>
<table class="gprops"><tr><td>endpoints</td><td>{{len .Endpoints}}</td></tr><tr><td>functions</td><td>{{len .Functions}}</td></tr><tr><td>requests</td><td>{{.Requests}}</td></tr><tr><td>open findings</td><td>{{.FindingCount}}</td></tr>{{with .Uses}}<tr><td>reaches</td><td>{{range $i, $u := .}}{{if $i}}, {{end}}{{$u}}{{end}}</td></tr>{{end}}</table>{{end}}
{{else}}{{with .Sel}}<div class="lab" style="color:{{gcolor .Type}}">{{.Type}}</div><h3 style="margin:4px 0 2px;word-break:break-word">{{.Label}}</h3>{{with .Sub}}<div class="muted code" style="word-break:break-all">{{.}}</div>{{end}}
{{if .Hot}}<div class="pill bad" style="margin-top:8px">{{if .Severity}}{{.Severity}}: {{end}}open findings here</div>{{end}}{{end}}
{{with .Props}}<table class="gprops">{{range .}}<tr><td>{{.ID}}</td><td>{{.Label}}</td></tr>{{end}}</table>{{end}}
{{with .SelLink}}<p><a href="{{.}}">Open this {{$.Sel.Type}} →</a></p>{{end}}{{end}}
<h3 class="gh">Export</h3><p class="muted" style="margin:0 0 6px">This view, for your own tools:</p>
<div class="gexp"><a class="btn secondary compact" href="/api/graph?{{.Export}}&format=json">JSON</a><a class="btn secondary compact" href="/api/graph?{{.Export}}&format=graphml">GraphML</a><a class="btn secondary compact" href="/api/graph?{{.Export}}&format=cypher">Cypher (Neo4j)</a></div>
<a class="glocked" href="/graph/unlock?back=/graph">{{template "lockicon"}} Infrastructure, history, community knowledge and learning signals · Unlock to get this feature</a>
</div></div>
<h2>In this view <span class="muted" style="font-weight:400;font-size:13px">· as of {{.Updated}}</span></h2>
<div class="gcards">
{{with .AreaRows}}<div class="card gcard gwide"><div class="gch"><span class="gdot" style="background:{{gcolor "area"}}"></span><h3>Business areas</h3><span class="muted">{{len .}}</span></div><table class="gt"><tr><th>Area</th><th>Kind</th><th class="num">Endpoints</th><th class="num">Requests</th><th class="num">Errors</th><th class="num">Findings</th><th>Reaches</th></tr>{{range .}}<tr><td><a href="{{.Href}}">{{.Name}}</a></td><td><span class="chip">{{.Kind}}</span></td><td class="num">{{.Endpoints}}</td><td class="num">{{.Requests}}</td><td class="num{{if .Bad}} bad{{end}}">{{.Errors}}</td><td class="num">{{if .Findings}}<span class="sev {{lower .Sev}}">{{.Findings}}</span>{{else}}0{{end}}</td><td class="muted">{{.Uses}}</td></tr>{{end}}</table></div>{{end}}
{{with .AreaFns}}<div class="card gcard"><div class="gch"><span class="gdot" style="background:{{gcolor "finding"}}"></span><h3>Functions with open findings</h3><span class="muted">{{len .}}</span></div><table class="gt"><tr><th></th><th>Function</th><th class="num">Findings</th></tr>{{range .}}<tr><td>{{with .Sev}}<span class="sev {{lower .}}">{{.}}</span>{{end}}</td><td><a href="{{.Href}}">{{.Name}}</a><div class="muted">{{.Sub}}</div></td><td class="num">{{.Requests}}</td></tr>{{end}}</table></div>{{end}}
{{with .Cards}}
{{with .Services}}<div class="card gcard"><div class="gch"><span class="gdot" style="background:{{gcolor "service"}}"></span><h3>Services</h3><span class="muted">{{len .}}</span></div><table class="gt"><tr><th>Service</th><th class="num">Requests</th><th class="num">Errors</th><th class="num">p95</th><th>Runs</th></tr>{{range .}}<tr><td><a href="{{.Href}}">{{.Name}}</a>{{with .Sub}}<div class="muted">{{.}}</div>{{end}}</td><td class="num">{{.Requests}}</td><td class="num{{if .Bad}} bad{{end}}">{{.Errors}}</td><td class="num">{{.P95}}</td><td>{{with .Runs}}<span class="code">{{.}}</span>{{else}}<span class="muted">no code index</span>{{end}}</td></tr>{{end}}</table></div>{{end}}
{{with .Endpoints}}<div class="card gcard"><div class="gch"><span class="gdot" style="background:{{gcolor "endpoint"}}"></span><h3>Endpoints</h3><span class="muted">{{len .}}</span></div><table class="gt"><tr><th>Endpoint</th><th class="num">Requests</th><th class="num">Errors</th><th class="num">p95</th><th>Handled by</th></tr>{{range .}}<tr><td>{{.Name}}</td><td class="num">{{.Requests}}</td><td class="num{{if .Bad}} bad{{end}}">{{.Errors}}</td><td class="num">{{.P95}}</td><td>{{with .Runs}}<span class="code">{{.}}</span>{{else}}<span class="muted">not linked</span>{{end}}</td></tr>{{end}}</table></div>{{end}}
{{with .Deps}}<div class="card gcard"><div class="gch"><span class="gdot" style="background:{{gcolor "dependency"}}"></span><h3>Dependencies called</h3><span class="muted">{{len .}}</span></div><table class="gt"><tr><th>From → to</th><th class="num">Calls</th><th class="num">Errors</th><th class="num">p95</th></tr>{{range .}}<tr><td>{{.Name}}{{with .Sub}}<div class="muted">{{.}}</div>{{end}}</td><td class="num">{{.Requests}}</td><td class="num{{if .Bad}} bad{{end}}">{{.Errors}}</td><td class="num">{{.P95}}</td></tr>{{end}}</table></div>{{end}}
{{with .Findings}}<div class="card gcard"><div class="gch"><span class="gdot" style="background:{{gcolor "finding"}}"></span><h3>Open findings</h3><span class="muted">{{len .}}</span></div><table class="gt"><tr><th></th><th>Finding</th><th>Where</th><th>Fix</th></tr>{{range .}}<tr><td>{{with .Sev}}<span class="sev {{lower .}}">{{.}}</span>{{end}}</td><td><a href="{{.Href}}">{{.Name}}</a><div class="muted">{{.Sub}}</div></td><td>{{with .Runs}}<span class="code">{{.}}</span>{{end}}</td><td>{{with .Fix}}{{.}}{{else}}<span class="muted">—</span>{{end}}</td></tr>{{end}}</table></div>{{end}}
{{with .Code}}<div class="card gcard"><div class="gch"><span class="gdot" style="background:{{gcolor "repository"}}"></span><h3>Code</h3><span class="muted">{{len .}}</span></div><table class="gt"><tr><th>Repository</th><th>Commit</th><th class="num">Functions in view</th><th>Fixes marked</th></tr>{{range .}}<tr><td><a href="{{.Href}}">{{.Name}}</a></td><td><span class="code">{{.Sub}}</span></td><td class="num">{{.Requests}}</td><td>{{with .Fix}}{{.}}{{else}}<span class="muted">none</span>{{end}}</td></tr>{{end}}</table></div>{{end}}
{{end}}
</div>{{end}}
</main></body></html>{{end}}
{{define "graphunlock"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Production Context Graph · {{.Product}}</title>{{template "style"}}</head><body><main>
{{template "nav" "graph"}}
{{with .Back}}<p><a href="{{.}}">← Back</a></p>{{end}}
<div class="pagehead"><div><h1>The enterprise context graph</h1><div class="sub">Everything your production runs on, in one graph that people and coding agents can ask.</div></div></div>
<div class="prigrid"><div class="card"><h2 style="margin-top:0">Free</h2><ul class="wticks">
<li>Code and production connected, inside this engine: repositories, functions, endpoints, services, dependencies, findings and fixes</li>
<li>Up to {{.Free}} repositories, the ones production runs first</li>
<li>Export as JSON, GraphML or Cypher for your own Neo4j</li></ul></div>
<div class="card"><h2 style="margin-top:0">{{template "lockicon"}} Unlock to get this feature</h2><ul class="wticks">
<li><strong>Every repository</strong> and months of <strong>history</strong>: every deploy, version and fix over time</li>
<li><strong>Infrastructure:</strong> Kubernetes, AWS and Terraform, read by this engine with your own read-only access</li>
<li><strong>Community knowledge:</strong> checks, error codes and public post-mortems linked to your code</li>
<li><strong>Learning signals:</strong> which fixes for the same pattern held at other organisations, anonymous and aggregated</li>
<li><strong>Ask it:</strong> questions in plain words, and tools coding agents call (blast radius, similar incidents, owners)</li></ul>
{{if and .Live .St.SignedIn}}<div class="banner">Signed in to {{product}} cloud as <strong>{{.St.Email}}</strong>. The enterprise graph turns on here when it is added to your account.</div>
{{else}}<p>Sign up for {{product}} cloud with your Google or GitHub account:</p>
<div class="prisign">{{if and .Live .Open}}<form method="post" action="/pri/start"><input type="hidden" name="format" value="html"><input type="hidden" name="back" value="/graph/unlock">
<button class="btn prigo google" type="submit" name="provider" value="google">Continue with Google</button><button class="btn prigo github" type="submit" name="provider" value="github">Continue with GitHub</button></form>{{else}}<span class="btn prigo google" aria-disabled="true">Continue with Google</span><span class="btn prigo github" aria-disabled="true">Continue with GitHub</span>{{end}}</div>
{{if not (and .Live .Open)}}<p class="muted">{{product}} cloud sign-up is not open yet in this build. When it opens, these buttons take you there.</p>{{end}}{{end}}
<p class="muted">No source code is shared.</p></div></div>
</main></body></html>{{end}}`

const ctxGraphCSS = `.gae{fill:none;stroke-width:1.6;opacity:.55}.gact:hover .gbox{stroke:var(--fg)}.glane{font-size:9.5px;font-weight:700;letter-spacing:.06em}.gbtn{fill:var(--fg)}.gbtnt{fill:var(--card);font-size:10px;font-weight:600}

.gtrail{display:flex;align-items:center;gap:6px;font-size:13.5px;margin-right:6px}.gtrail .gsep{color:var(--muted)}
.gbadge circle{fill:var(--sev-high,#d97706)}.gbadge.sev-critical circle{fill:var(--sev-critical,#dc2626)}.gbadge.sev-low circle{fill:var(--muted)}.gbadge text{fill:#fff;font-size:10.5px;font-weight:800}
.gn.gmore .gbox{fill:transparent;stroke-dasharray:4 3}.gn.gmore .gl{fill:var(--muted)}
.gn.garea .gl{font-size:14px}.gn.garea.k-platform .gbox{fill:color-mix(in srgb,var(--muted) 6%,var(--card))}
.gcard.gwide{grid-column:1/-1}
.gupd{font-size:12px;color:var(--ok);font-weight:600;white-space:nowrap;align-self:flex-start;padding:4px 10px;border:1px solid color-mix(in srgb,var(--ok) 35%,var(--line));border-radius:999px}
.gcards{display:grid;grid-template-columns:repeat(auto-fit,minmax(380px,1fr));gap:12px}
.gcard{padding:14px 16px}.gch{display:flex;align-items:center;gap:8px;margin-bottom:6px}.gch h3{margin:0;font-size:14px}.gdot{width:9px;height:9px;border-radius:50%}
.gt{width:100%;font-size:12.5px;border-collapse:collapse}.gt th{text-align:left;font-size:11px;color:var(--muted);font-weight:600;padding:4px 6px 4px 0}.gt td{padding:5px 6px 5px 0;border-top:1px solid var(--line);vertical-align:top}.gt .num{text-align:right}.gt td.bad{color:var(--bad);font-weight:600}.gt .muted{font-size:11.5px}
.gbar{display:flex;flex-wrap:wrap;gap:12px;align-items:end;margin:4px 0 12px}.gbar label{font-size:12.5px}
.glayers{display:flex;flex-wrap:wrap;gap:6px;margin-left:auto}
.glayer{display:inline-flex;align-items:center;gap:5px;font-size:12px;font-weight:620;padding:4px 10px;border-radius:999px;border:1px solid var(--line);color:var(--muted);text-decoration:none}
.glayer.on{color:var(--ok);border-color:color-mix(in srgb,var(--ok) 40%,var(--line));background:color-mix(in srgb,var(--ok) 7%,var(--card))}
.glayer.locked{border-style:dashed;color:var(--accent)}.glayer.gpro{white-space:normal;line-height:1.35;max-width:100%}a.glayer.locked:hover{text-decoration:none;border-style:solid}
.gstats{margin:0 0 12px}
.gwrap{display:grid;grid-template-columns:minmax(0,1fr) 270px;gap:12px;align-items:start}
@media (max-width:1100px){.gwrap{grid-template-columns:1fr}}
.gcanvas{padding:8px 10px;min-width:0}
.gview{position:relative}.gtools{position:absolute;top:8px;right:10px;z-index:3;display:flex;gap:4px;padding:3px;border-radius:10px;background:color-mix(in srgb,var(--card) 88%,transparent);border:1px solid var(--line);box-shadow:0 1px 3px rgba(0,0,0,.06)}
.gtools .ib{width:30px;height:30px;padding:0;border:0;border-radius:7px;background:transparent;color:var(--fg);cursor:pointer;display:inline-grid;place-items:center;flex:none}
.gtools .ib svg{width:17px;height:17px;fill:none;stroke:currentColor;stroke-width:1.9;stroke-linecap:round;stroke-linejoin:round}.gtools .ib:hover{background:color-mix(in srgb,var(--accent) 10%,transparent);color:var(--accent)}
.gtools .gfs-close{display:none}.gfullscreen .gtools .gfs-open{display:none}.gfullscreen .gtools .gfs-close{display:block}
.gscroll{height:auto;max-height:580px;padding-top:44px;overflow:auto;border:1px solid var(--line);border-radius:10px;background:color-mix(in srgb,var(--bg) 60%,var(--card));cursor:grab;overscroll-behavior:contain}
.gscroll.dragging{cursor:grabbing;user-select:none}.gscroll svg{display:block;max-width:none}
.gfullscreen{position:fixed!important;inset:0;z-index:2000;margin:0!important;border-radius:0!important;padding:12px 16px!important;background:var(--card)}
.gfullscreen .gscroll{height:calc(100vh - 32px);max-height:none}
body.gfs-on{overflow:hidden}.gct{font-size:10px;font-weight:700;letter-spacing:.06em;text-transform:uppercase;fill:var(--muted)}
.gcols{display:flex;gap:28px;font-size:11px;font-weight:700;letter-spacing:.06em;text-transform:uppercase;color:var(--muted);padding:0 4px 4px}.gcols span{width:150px;flex:none}
.ge{fill:none;stroke:color-mix(in srgb,var(--muted) 45%,transparent);stroke-width:1.2}.ge.hot{stroke:color-mix(in srgb,var(--bad) 60%,transparent);stroke-dasharray:4 3}
.gn .gbox{fill:var(--card);stroke:var(--line);stroke-width:1}.gn:hover .gbox{stroke:var(--accent)}
.gn.focus .gbox{stroke:var(--accent);stroke-width:2.2;fill:color-mix(in srgb,var(--accent) 7%,var(--card))}
.gn.hot .gbox{stroke:var(--sev-high,#d97706)}.gn.hot.sev-critical .gbox{stroke:var(--sev-critical,#dc2626)}
.gn .gl{font-size:12.5px;font-weight:650;fill:var(--fg)}.gn .gs{font-size:10.5px;fill:var(--muted)}.gn .gm{font-size:10px;fill:var(--accent);font-weight:700}
.gside{padding:14px 16px}.gside .lab{font-size:11px;font-weight:700;letter-spacing:.08em;text-transform:uppercase}
.gprops{width:100%;font-size:12px;margin-top:10px;border-collapse:collapse}.gprops td{padding:3px 0;border-top:1px solid var(--line);vertical-align:top}.gprops td:first-child{color:var(--muted);width:42%}
.gh{font-size:13px;margin:14px 0 4px}.gexp{display:flex;flex-wrap:wrap;gap:6px}
a.glocked{display:flex;gap:8px;align-items:center;margin-top:12px;font-size:12px;padding:9px 11px;border:1px dashed color-mix(in srgb,var(--accent) 45%,var(--line));border-radius:10px;color:var(--accent);text-decoration:none;font-weight:600}
.gconn{padding:14px 18px;margin:12px 0}.gchain{display:flex;flex-wrap:wrap;align-items:center;gap:6px;margin-top:10px}
.gpill{display:inline-flex;flex-direction:column;padding:6px 10px;border-radius:9px;border:1px solid var(--line);border-left:4px solid var(--gc);background:var(--card)}
.gpill b{font-size:12.5px}.gpill small{font-size:11px;color:var(--muted)}.garrow{color:var(--muted)}
`

// gRow is one row of a card below the graph.
type gRow struct {
	Name, Sub, Href, Runs, Fix, Sev string
	Requests                        string
	Errors, P95                     string
	Bad                             bool
}

// viewCards are the cards below the graph: what is in view, in numbers.
type viewCards struct {
	Services, Endpoints, Deps, Findings, Code []gRow
}

func num(v any) float64 {
	switch x := v.(type) {
	case int64:
		return float64(x)
	case int:
		return float64(x)
	case float64:
		return x
	}
	return 0
}

func count(v any) string {
	n := num(v)
	switch {
	case n >= 1e6:
		return strconv.FormatFloat(n/1e6, 'f', 1, 64) + "M"
	case n >= 1e4:
		return strconv.FormatFloat(n/1e3, 'f', 0, 64) + "k"
	}
	return strconv.FormatFloat(n, 'f', 0, 64)
}

func rate(v any) (string, bool) {
	r := num(v)
	if r == 0 {
		return "0%", false
	}
	return strconv.FormatFloat(r*100, 'f', 1, 64) + "%", r >= 0.01
}

func millis(v any) string {
	m := num(v)
	if m == 0 {
		return "—"
	}
	if m >= 1000 {
		return strconv.FormatFloat(m/1000, 'f', 2, 64) + " s"
	}
	return strconv.FormatFloat(m, 'f', 0, 64) + " ms"
}

// graphCards summarises the nodes in view, busiest and worst first.
func graphCards(g *ctxgraph.Graph) *viewCards {
	if g == nil {
		return nil
	}
	c := &viewCards{}
	label := func(id string) string {
		if n := g.Node(id); n != nil {
			return n.Label
		}
		return ""
	}
	runs, handled, fixes, found, fnCount := map[string]string{}, map[string]string{}, map[string]string{}, map[string]string{}, map[string]int{}
	var deps []gRow
	for _, e := range g.Edges {
		switch e.Type {
		case ctxgraph.Runs:
			runs[e.From] = label(e.To)
			if cm, _ := e.Props["commit"].(string); cm != "" {
				runs[e.From] += "@" + shortSHA(cm)
			}
		case ctxgraph.HandledBy:
			h := label(e.To)
			if cf := num(e.Props["confidence"]); cf > 0 {
				h += " (" + strconv.Itoa(int(cf*100)) + "%)"
			}
			handled[e.From] = h
		case ctxgraph.FixedBy:
			if n := g.Node(e.To); n != nil {
				fixes[e.From] = n.Label + " · " + n.Sub
			}
		case ctxgraph.FoundIn:
			if n := g.Node(e.To); n != nil {
				found[e.From] = n.Label
			}
		case ctxgraph.Calls:
			from, to := g.Node(e.From), g.Node(e.To)
			if from == nil || to == nil || from.Type != ctxgraph.Service {
				continue
			}
			er, bad := rate(e.Props["error_rate"])
			op, _ := e.Props["operation"].(string)
			deps = append(deps, gRow{Name: from.Label + " → " + to.Label, Sub: strings.TrimSpace(to.Sub + " " + op), Requests: count(e.Props["calls"]), Errors: er, Bad: bad, P95: millis(e.Props["p95_ms"])})
		case ctxgraph.Contains:
			if n := g.Node(e.To); n != nil && n.Type == ctxgraph.Function {
				fnCount[n.Repo]++
			}
		}
	}
	for _, n := range g.Nodes {
		switch n.Type {
		case ctxgraph.Service:
			er, bad := rate(n.Props["error_rate"])
			c.Services = append(c.Services, gRow{Name: n.Label, Sub: n.Sub, Href: nodeLink(n), Requests: count(n.Props["requests"]), Errors: er, Bad: bad, P95: millis(n.Props["p95_ms"]), Runs: runs[n.ID]})
		case ctxgraph.Endpoint:
			er, bad := rate(n.Props["error_rate"])
			c.Endpoints = append(c.Endpoints, gRow{Name: n.Label, Sub: n.Sub, Requests: count(n.Props["requests"]), Errors: er, Bad: bad, P95: millis(n.Props["p95_ms"]), Runs: handled[n.ID]})
		case ctxgraph.Finding:
			c.Findings = append(c.Findings, gRow{Name: n.Label, Sub: originLabel(n.Sub), Href: nodeLink(n), Sev: n.Severity, Runs: found[n.ID], Fix: fixes[n.ID]})
		case ctxgraph.Repo:
			c.Code = append(c.Code, gRow{Name: n.Label, Sub: n.Sub, Href: nodeLink(n), Requests: strconv.Itoa(fnCount[n.Repo])})
		}
	}
	// Fix markers per repository, from files in view.
	marks := map[string]int{}
	for _, n := range g.Nodes {
		if n.Type == ctxgraph.File {
			if fm, ok := n.Props["fix_markers"].([]string); ok {
				marks[n.Repo] += len(fm)
			}
		}
	}
	for i := range c.Code {
		if m := marks[c.Code[i].Name]; m > 0 {
			c.Code[i].Fix = strconv.Itoa(m) + " in files in view"
		}
	}
	byReq := func(rows []gRow) {
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].Bad != rows[j].Bad {
				return rows[i].Bad
			}
			return parseCount(rows[i].Requests) > parseCount(rows[j].Requests)
		})
	}
	byReq(c.Services)
	byReq(c.Endpoints)
	byReq(deps)
	c.Deps = deps
	sevRank := map[string]int{"Critical": 0, "High": 1, "Low": 2, "": 3}
	sort.SliceStable(c.Findings, func(i, j int) bool { return sevRank[c.Findings[i].Sev] < sevRank[c.Findings[j].Sev] })
	cap := func(r []gRow) []gRow {
		if len(r) > 8 {
			return r[:8]
		}
		return r
	}
	c.Services, c.Endpoints, c.Deps, c.Findings, c.Code = cap(c.Services), cap(c.Endpoints), cap(c.Deps), cap(c.Findings), cap(c.Code)
	if len(c.Services)+len(c.Endpoints)+len(c.Deps)+len(c.Findings)+len(c.Code) == 0 {
		return nil
	}
	return c
}

func parseCount(s string) float64 {
	mul := 1.0
	switch {
	case strings.HasSuffix(s, "M"):
		mul, s = 1e6, strings.TrimSuffix(s, "M")
	case strings.HasSuffix(s, "k"):
		mul, s = 1e3, strings.TrimSuffix(s, "k")
	}
	f, _ := strconv.ParseFloat(s, 64)
	return f * mul
}

func shortSHA(c string) string {
	if len(c) > 7 {
		return c[:7]
	}
	return c
}

func originLabel(o string) string {
	switch o {
	case "pre-merge":
		return "Pre-merge review"
	case "runtime":
		return "Runtime"
	case "pre-merge+runtime":
		return "Pre-merge + Runtime"
	}
	return o
}
