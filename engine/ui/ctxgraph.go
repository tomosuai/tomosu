package ui

// The Production Context Graph page (/graph, the design notes):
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
	out := g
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
	X, Y   int
	Focus  bool
	Href   string
	Short  string
	ShortS string
	More   int
}

// gEdge is an edge on the drawing.
type gEdge struct {
	D, Type string
	Hot     bool
}

// columns place node types left to right: code, endpoints, services,
// dependencies, findings and fixes.
var graphCols = map[string]int{ctxgraph.Repo: 0, ctxgraph.File: 0, ctxgraph.Function: 1, ctxgraph.Endpoint: 2, ctxgraph.Service: 3,
	ctxgraph.Dependency: 4, ctxgraph.Finding: 5, ctxgraph.Fix: 5}

var graphColNames = []string{"Code", "Functions", "Endpoints", "Services", "Dependencies", "Findings and fixes"}

const (
	gW, gH, gColW, gRowH, gTop = 150, 38, 172, 50, 30
)

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// layout places a focused graph in columns, ordered so connected nodes
// sit near each other.
type colTitle struct {
	X int
	T string
}

func layout(g *ctxgraph.Graph, focus string, depth int) ([]gNode, []gEdge, []colTitle, int, int) {
	cols := make([][]ctxgraph.Node, len(graphColNames))
	for _, n := range g.Nodes {
		c := graphCols[n.Type]
		cols[c] = append(cols[c], n)
	}
	for _, c := range cols {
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
	pos := map[string][2]int{}
	var nodes []gNode
	var titles []colTitle
	rows := 0
	used := 0
	for ci, c := range cols {
		if len(c) == 0 {
			continue
		}
		x := 10 + used*gColW
		used++
		titles = append(titles, colTitle{x, graphColNames[ci]})
		if len(c) > rows {
			rows = len(c)
		}
		for ri, n := range c {
			y := gTop + ri*gRowH
			pos[n.ID] = [2]int{x, y}
			nodes = append(nodes, gNode{Node: n, X: x, Y: y, Focus: n.ID == focus, More: g.More[n.ID], Short: trunc(n.Label, 24), ShortS: trunc(n.Sub, 28),
				Href: "/graph?" + url.Values{"focus": {n.ID}, "depth": {strconv.Itoa(depth)}}.Encode()})
		}
	}
	var edges []gEdge
	for _, e := range g.Edges {
		a, okA := pos[e.From]
		b, okB := pos[e.To]
		if !okA || !okB {
			continue
		}
		x1, y1, x2, y2 := a[0]+gW, a[1]+gH/2, b[0], b[1]+gH/2
		if b[0] < a[0] {
			x1, x2 = a[0], b[0]+gW
		} else if b[0] == a[0] {
			x1, x2 = a[0]+gW, b[0]+gW
		}
		mx := (x1 + x2) / 2
		if x1 == x2 {
			mx = x1 + 28
		}
		hotEdge := e.Type == ctxgraph.FoundIn || e.Type == ctxgraph.FiredOn
		edges = append(edges, gEdge{D: fmt.Sprintf("M%d %d C%d %d, %d %d, %d %d", x1, y1, mx, y1, mx, y2, x2, y2), Type: e.Type, Hot: hotEdge})
	}
	return nodes, edges, titles, 10 + used*gColW, gTop + rows*gRowH + 10
}

type focusOpt struct{ ID, Label string }

func (s *server) graphPage(w http.ResponseWriter, r *http.Request) {
	full := s.cfg.Graph.Graph()
	depth := graphDepth(r)
	focus := r.URL.Query().Get("focus")
	if full.Node(focus) == nil {
		focus = full.DefaultFocus()
	}
	data := map[string]any{"Updated": time.Now().Local().Format("15:04:05"), "Product": brand.DisplayName, "Depth": depth, "Focus": focus, "Stats": full.Stats(), "Full": full,
		"Locked": ctxgraph.LockedLayers, "Free": ctxgraph.FreeRepos, "Depths": []int{1, 2, 3, 4}}
	var svcs, repos []focusOpt
	for _, n := range full.Nodes {
		switch n.Type {
		case ctxgraph.Service:
			l := n.Label
			if n.Sub != "" {
				l += " (" + n.Sub + ")"
			}
			svcs = append(svcs, focusOpt{n.ID, l})
		case ctxgraph.Repo:
			repos = append(repos, focusOpt{n.ID, n.Label})
		}
	}
	data["Services"], data["Repos"] = svcs, repos
	if focus != "" {
		g := full.Focus(focus, depth, 12)
		nodes, edges, titles, wd, ht := layout(g, focus, depth)
		data["Nodes"], data["Edges"], data["W"], data["H"], data["ColTitles"] = nodes, edges, wd, ht, titles
		sel := *full.Node(focus)
		data["Sel"] = sel
		data["SelLink"] = nodeLink(sel)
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
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pageTmpl.ExecuteTemplate(w, "ctxgraph", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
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
	ctxgraph.Service: "#6366f1", ctxgraph.Dependency: "#0891b2", ctxgraph.Finding: "#dc2626", ctxgraph.Fix: "#ea580c"}

func gColor(t string) template.CSS { return template.CSS(graphTypeColor[t]) }

const ctxGraphHTML = `{{define "graphlock"}}<a class="glayer locked" href="/graph/unlock?back={{.}}" title="Part of the paid graph: unlock it with {{product}} cloud">{{template "lockicon"}}</a>{{end}}
{{define "connects"}}<div class="card gconn"><div class="sthead"><h3>How this connects</h3><a class="muted" href="{{.Href}}">Open in Context graph →</a></div><div class="gchain">{{range $i, $n := .Chain}}{{if $i}}<span class="garrow">→</span>{{end}}<span class="gpill" style="--gc:{{gcolor $n.Type}}"><b>{{$n.Label}}</b><small>{{$n.Type}}{{with $n.Sub}} · {{.}}{{end}}</small></span>{{end}}</div>
<a class="glocked" href="/graph/unlock?back=/findings">{{template "lockicon"}} Seen at other customers, and the infrastructure behind it · Unlock to get this feature</a></div>{{end}}
{{define "ctxgraph"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Context graph · {{.Product}}</title>{{template "style"}}</head><body data-autorefresh="15"><main class="wide">
{{template "nav" "graph"}}
<div class="pagehead"><div><h1>Context graph</h1><div class="sub">How your code and production connect: repositories, functions, the endpoints that run them, the services and dependencies they call, and the findings on them.</div></div><div class="gupd" title="The graph updates by itself every 15 seconds, like Runtime">Live · updated {{.Updated}}</div></div>
<form class="gbar" method="get" action="/graph">
<label>Start from <select name="focus" data-autosubmit>{{with .Services}}<optgroup label="Services">{{range .}}<option value="{{.ID}}"{{if eq .ID $.Focus}} selected{{end}}>{{.Label}}</option>{{end}}</optgroup>{{end}}{{with .Repos}}<optgroup label="Repositories">{{range .}}<option value="{{.ID}}"{{if eq .ID $.Focus}} selected{{end}}>{{.Label}}</option>{{end}}</optgroup>{{end}}{{if and (ne .Focus "") (not (hasprefix .Focus "svc:")) (not (hasprefix .Focus "repo:"))}}<option value="{{.Focus}}" selected>{{with .Sel}}{{.Label}}{{end}}</option>{{end}}</select></label>
<label>Depth <select name="depth" data-autosubmit>{{range $d := .Depths}}<option value="{{$d}}"{{if eq $d $.Depth}} selected{{end}}>{{$d}} step{{if gt $d 1}}s{{end}}</option>{{end}}</select></label>
<button class="secondary compact" type="submit">Show</button>
<div class="glayers"><span class="glayer on">Code</span><span class="glayer on">Production</span>{{range .Locked}}<a class="glayer locked" href="/graph/unlock?back=/graph" title="Part of the paid graph: unlock it with {{product}} cloud">{{template "lockicon"}} {{.}}</a>{{end}}</div>
</form>
{{with .Full.MoreRepos}}<div class="banner">Showing {{$.Free}} of {{add (len .) $.Free}} repositories: the ones production runs first. The other {{len .}} are in the paid graph. <a href="/graph/unlock?back=/graph">Unlock to get this feature</a></div>{{end}}
<div class="tiles gstats">
<div class="tile"><b>{{.Stats.Nodes}}</b><span>nodes, {{.Stats.Edges}} connections</span></div>
<div class="tile"><b>{{.Stats.ServicesLinked}} / {{.Stats.Services}}</b><span>services linked to code</span></div>
<div class="tile"><b>{{.Stats.EndpointsLinked}} / {{.Stats.Endpoints}}</b><span>endpoints linked to functions</span></div>
<div class="tile"><b>{{index .Stats.ByType "finding"}}</b><span>findings placed on the graph</span></div>
</div>
{{if not .Focus}}<div class="card muted">Nothing to draw yet. The graph fills in as code indexes arrive and production sends data: see <a href="/health">Setup health</a>.</div>{{else}}
<div class="gwrap">
<div class="card gcanvas" data-graph>
<div class="gtools"><span class="muted">Drag to move · {{len .Nodes}} nodes</span><span class="gtbtns"><button type="button" class="ib" data-graph-zoom="out" title="Zoom out" aria-label="Zoom out">−</button><button type="button" class="ib" data-graph-zoom="fit" title="Fit to the window" aria-label="Fit">Fit</button><button type="button" class="ib" data-graph-zoom="in" title="Zoom in" aria-label="Zoom in">+</button><button type="button" class="ib gfs" data-graph-full title="Full screen (Esc to close)" aria-label="Full screen"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5"/></svg><span class="gfs-open">Full screen</span><span class="gfs-close">Close</span></button></span></div>
<div class="gscroll"><svg viewBox="0 0 {{.W}} {{.H}}" width="{{.W}}" height="{{.H}}" data-w="{{.W}}" data-h="{{.H}}" role="img" aria-label="Context graph around the selected node">
{{range .ColTitles}}<text class="gct" x="{{.X}}" y="14">{{.T}}</text>{{end}}
{{range .Edges}}<path class="ge{{if .Hot}} hot{{end}}" d="{{.D}}"><title>{{.Type}}</title></path>{{end}}
{{range .Nodes}}<a href="{{.Href}}"><g class="gn{{if .Focus}} focus{{end}}{{if .Hot}} hot sev-{{lower .Severity}}{{end}}" transform="translate({{.X}},{{.Y}})"><title>{{.Type}}: {{.Label}}{{with .Sub}} ({{.}}){{end}}</title><rect class="gbox" width="150" height="38" rx="8"/><rect class="gtag" width="4" height="38" rx="2" style="fill:{{gcolor .Type}}"/><text x="12" y="16" class="gl">{{.Short}}</text><text x="12" y="30" class="gs">{{.Type}}{{with .ShortS}} · {{.}}{{end}}</text>{{if .More}}<text x="146" y="30" text-anchor="end" class="gm">+{{.More}}</text>{{end}}</g></a>{{end}}
</svg></div></div>
<div class="card gside">{{with .Sel}}<div class="lab" style="color:{{gcolor .Type}}">{{.Type}}</div><h3 style="margin:4px 0 2px;word-break:break-word">{{.Label}}</h3>{{with .Sub}}<div class="muted code" style="word-break:break-all">{{.}}</div>{{end}}
{{if .Hot}}<div class="pill bad" style="margin-top:8px">{{if .Severity}}{{.Severity}}: {{end}}open findings here</div>{{end}}{{end}}
{{with .Props}}<table class="gprops">{{range .}}<tr><td>{{.ID}}</td><td>{{.Label}}</td></tr>{{end}}</table>{{end}}
{{with .SelLink}}<p><a href="{{.}}">Open this {{$.Sel.Type}} →</a></p>{{end}}
<h3 class="gh">Export</h3><p class="muted" style="margin:0 0 6px">This view, for your own tools:</p>
<div class="gexp"><a class="btn secondary compact" href="/api/graph?{{.Export}}&format=json">JSON</a><a class="btn secondary compact" href="/api/graph?{{.Export}}&format=graphml">GraphML</a><a class="btn secondary compact" href="/api/graph?{{.Export}}&format=cypher">Cypher (Neo4j)</a></div>
<a class="glocked" href="/graph/unlock?back=/graph">{{template "lockicon"}} Infrastructure, history, community knowledge and learning signals · Unlock to get this feature</a>
</div></div>
{{with .Cards}}<h2>In this view <span class="muted" style="font-weight:400;font-size:13px">· as of {{$.Updated}}</span></h2>
<div class="gcards">
{{with .Services}}<div class="card gcard"><div class="gch"><span class="gdot" style="background:{{gcolor "service"}}"></span><h3>Services</h3><span class="muted">{{len .}}</span></div><table class="gt"><tr><th>Service</th><th class="num">Requests</th><th class="num">Errors</th><th class="num">p95</th><th>Runs</th></tr>{{range .}}<tr><td><a href="{{.Href}}">{{.Name}}</a>{{with .Sub}}<div class="muted">{{.}}</div>{{end}}</td><td class="num">{{.Requests}}</td><td class="num{{if .Bad}} bad{{end}}">{{.Errors}}</td><td class="num">{{.P95}}</td><td>{{with .Runs}}<span class="code">{{.}}</span>{{else}}<span class="muted">no code index</span>{{end}}</td></tr>{{end}}</table></div>{{end}}
{{with .Endpoints}}<div class="card gcard"><div class="gch"><span class="gdot" style="background:{{gcolor "endpoint"}}"></span><h3>Endpoints</h3><span class="muted">{{len .}}</span></div><table class="gt"><tr><th>Endpoint</th><th class="num">Requests</th><th class="num">Errors</th><th class="num">p95</th><th>Handled by</th></tr>{{range .}}<tr><td>{{.Name}}</td><td class="num">{{.Requests}}</td><td class="num{{if .Bad}} bad{{end}}">{{.Errors}}</td><td class="num">{{.P95}}</td><td>{{with .Runs}}<span class="code">{{.}}</span>{{else}}<span class="muted">not linked</span>{{end}}</td></tr>{{end}}</table></div>{{end}}
{{with .Deps}}<div class="card gcard"><div class="gch"><span class="gdot" style="background:{{gcolor "dependency"}}"></span><h3>Dependencies called</h3><span class="muted">{{len .}}</span></div><table class="gt"><tr><th>From → to</th><th class="num">Calls</th><th class="num">Errors</th><th class="num">p95</th></tr>{{range .}}<tr><td>{{.Name}}{{with .Sub}}<div class="muted">{{.}}</div>{{end}}</td><td class="num">{{.Requests}}</td><td class="num{{if .Bad}} bad{{end}}">{{.Errors}}</td><td class="num">{{.P95}}</td></tr>{{end}}</table></div>{{end}}
{{with .Findings}}<div class="card gcard"><div class="gch"><span class="gdot" style="background:{{gcolor "finding"}}"></span><h3>Open findings</h3><span class="muted">{{len .}}</span></div><table class="gt"><tr><th></th><th>Finding</th><th>Where</th><th>Fix</th></tr>{{range .}}<tr><td>{{with .Sev}}<span class="sev {{lower .}}">{{.}}</span>{{end}}</td><td><a href="{{.Href}}">{{.Name}}</a><div class="muted">{{.Sub}}</div></td><td>{{with .Runs}}<span class="code">{{.}}</span>{{end}}</td><td>{{with .Fix}}{{.}}{{else}}<span class="muted">—</span>{{end}}</td></tr>{{end}}</table></div>{{end}}
{{with .Code}}<div class="card gcard"><div class="gch"><span class="gdot" style="background:{{gcolor "repository"}}"></span><h3>Code</h3><span class="muted">{{len .}}</span></div><table class="gt"><tr><th>Repository</th><th>Commit</th><th class="num">Functions in view</th><th>Fixes marked</th></tr>{{range .}}<tr><td><a href="{{.Href}}">{{.Name}}</a></td><td><span class="code">{{.Sub}}</span></td><td class="num">{{.Requests}}</td><td>{{with .Fix}}{{.}}{{else}}<span class="muted">none</span>{{end}}</td></tr>{{end}}</table></div>{{end}}
</div>{{end}}{{end}}
</main></body></html>{{end}}
{{define "graphunlock"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Context graph · {{.Product}}</title>{{template "style"}}</head><body><main>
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
<h3>What is sent</h3><p class="muted">Names and metadata of repositories, services, functions and resources, and redacted evidence. <strong>Never source code.</strong> {{product}} cloud never reaches into your systems: this engine reads them with your access and sends the result.</p></div></div>
</main></body></html>{{end}}`

const ctxGraphCSS = `
.gupd{font-size:12px;color:var(--ok);font-weight:600;white-space:nowrap;align-self:flex-start;padding:4px 10px;border:1px solid color-mix(in srgb,var(--ok) 35%,var(--line));border-radius:999px}
.gcards{display:grid;grid-template-columns:repeat(auto-fit,minmax(380px,1fr));gap:12px}
.gcard{padding:14px 16px}.gch{display:flex;align-items:center;gap:8px;margin-bottom:6px}.gch h3{margin:0;font-size:14px}.gdot{width:9px;height:9px;border-radius:50%}
.gt{width:100%;font-size:12.5px;border-collapse:collapse}.gt th{text-align:left;font-size:11px;color:var(--muted);font-weight:600;padding:4px 6px 4px 0}.gt td{padding:5px 6px 5px 0;border-top:1px solid var(--line);vertical-align:top}.gt .num{text-align:right}.gt td.bad{color:var(--bad);font-weight:600}.gt .muted{font-size:11.5px}
.gbar{display:flex;flex-wrap:wrap;gap:12px;align-items:end;margin:4px 0 12px}.gbar label{font-size:12.5px}
.glayers{display:flex;flex-wrap:wrap;gap:6px;margin-left:auto}
.glayer{display:inline-flex;align-items:center;gap:5px;font-size:12px;font-weight:620;padding:4px 10px;border-radius:999px;border:1px solid var(--line);color:var(--muted);text-decoration:none}
.glayer.on{color:var(--ok);border-color:color-mix(in srgb,var(--ok) 40%,var(--line));background:color-mix(in srgb,var(--ok) 7%,var(--card))}
.glayer.locked{border-style:dashed;color:var(--accent)}a.glayer.locked:hover{text-decoration:none;border-style:solid}
.gstats{margin:0 0 12px}
.gwrap{display:grid;grid-template-columns:minmax(0,1fr) 270px;gap:12px;align-items:start}
@media (max-width:1100px){.gwrap{grid-template-columns:1fr}}
.gcanvas{padding:8px 10px;min-width:0}
.gtools{display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:6px;font-size:12px}
.gtbtns{display:flex;gap:4px}.gtbtns .ib{min-width:30px;height:28px;padding:0 8px;border:1px solid var(--line);border-radius:8px;background:var(--card);color:var(--fg);font-weight:700;cursor:pointer;display:inline-flex;align-items:center;gap:5px}
.gtbtns .ib svg{width:15px;height:15px;fill:none;stroke:currentColor;stroke-width:2}.gtbtns .ib:hover{border-color:var(--accent);color:var(--accent)}
.gfs-close{display:none}.gfullscreen .gfs-open{display:none}.gfullscreen .gfs-close{display:inline}
.gscroll{height:520px;overflow:auto;border:1px solid var(--line);border-radius:10px;background:color-mix(in srgb,var(--bg) 60%,var(--card));cursor:grab;overscroll-behavior:contain}
.gscroll.dragging{cursor:grabbing;user-select:none}.gscroll svg{display:block;max-width:none}
.gfullscreen{position:fixed!important;inset:0;z-index:2000;margin:0!important;border-radius:0!important;padding:12px 16px!important;background:var(--card)}
.gfullscreen .gscroll{height:calc(100vh - 64px)}.gfullscreen .gtools{padding-right:6px}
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
