// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package ctxgraph is the free, local Production Context Graph:
// one graph of how a customer's code and
// production connect, built inside the engine from what it already holds —
// the code indexes, the services and endpoints production reports with
// their code links, the findings and the fix pull requests. Nothing here
// needs a network or an external database.
//
// The free graph covers code and production only, for up to FreeRepos
// repositories. Infrastructure, history, community knowledge and what
// other customers learned are layers of the paid graph in Tomosu cloud and
// are listed as locked.
package ctxgraph

import (
	"fmt"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexer"
)

// FreeRepos is how many repositories the free graph shows. Scanning, findings and
// production linking stay unlimited; only this view is limited.
const FreeRepos = 5

// Node types.
const (
	Repo       = "repository"
	File       = "file"
	Function   = "function"
	Service    = "service"
	Endpoint   = "endpoint"
	Dependency = "dependency"
	Finding    = "finding"
	Fix        = "fix"
)

// Edge types.
const (
	Contains  = "CONTAINS"   // repository → file → function
	Calls     = "CALLS"      // function → function, service → dependency or service
	Runs      = "RUNS"       // service → repository (at a commit)
	Serves    = "SERVES"     // service → endpoint
	HandledBy = "HANDLED_BY" // endpoint → function
	FoundIn   = "FOUND_IN"   // finding → function or file
	FiredOn   = "FIRED_ON"   // finding → service (runtime evidence)
	FixedBy   = "FIXED_BY"   // finding → fix
)

// LockedLayers are the paid graph's layers, shown locked in the free one.
var LockedLayers = []string{"Infrastructure", "History", "Community", "Learning Signals"}

// Node is one thing in the graph.
type Node struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Label string `json:"label"`
	// Sub is a second line: a file for a function, a commit for a repository.
	Sub  string `json:"sub,omitempty"`
	Repo string `json:"repo,omitempty"`
	// Hot marks a node with open findings or a firing runtime signal.
	Hot bool `json:"hot,omitempty"`
	// Severity is the worst open finding's severity on the node.
	Severity string         `json:"severity,omitempty"`
	Props    map[string]any `json:"props,omitempty"`
}

// Edge connects two nodes.
type Edge struct {
	From  string         `json:"from"`
	To    string         `json:"to"`
	Type  string         `json:"type"`
	Props map[string]any `json:"props,omitempty"`
}

// Graph is the whole graph or a part of it.
type Graph struct {
	Nodes []Node `json:"nodes"`
	Edges []Edge `json:"edges"`
	// Repos are the repositories shown; MoreRepos those left out of the
	// free graph (they are in the paid one).
	Repos     []string `json:"repos"`
	MoreRepos []string `json:"more_repos,omitempty"`
	// Locked are the paid layers.
	Locked []string `json:"locked_layers"`
	// More counts neighbours not shown per node, in a focused view.
	More map[string]int `json:"more,omitempty"`

	byID      map[string]int
	overrides Overrides
}

// Stats summarise a graph.
type Stats struct {
	Nodes           int            `json:"nodes"`
	Edges           int            `json:"edges"`
	ByType          map[string]int `json:"by_type"`
	Services        int            `json:"services"`
	ServicesLinked  int            `json:"services_linked_to_code"`
	Endpoints       int            `json:"endpoints"`
	EndpointsLinked int            `json:"endpoints_linked_to_functions"`
}

// Input is what the graph is built from. Any part may be empty.
type Input struct {
	Indexes  []*indexer.Index
	Services []graph.ServiceSummary
	// Detail returns a service's endpoints and dependencies.
	Detail   func(id int64) *graph.ServiceDetail
	Findings []finding.Finding
	PRs      []fixpr.Record
	// Limit overrides FreeRepos (0 means FreeRepos; negative means none).
	Limit int
	// Areas renames and groups business areas (an areas file).
	Areas Overrides
}

func norm(s string) string { return strings.ToLower(strings.Trim(s, "/ ")) }

// RepoID, FileID, FuncID, ServiceID, EndpointID and FindingID build the node
// ids of the graph from names the engine already holds, so the same thing
// always gets the same id.
func RepoID(repo string) string             { return "repo:" + norm(repo) }
func FileID(repo, file string) string       { return "file:" + norm(repo) + ":" + file }
func FuncID(repo, file, q string) string    { return "fn:" + norm(repo) + ":" + file + ":" + q }
func ServiceID(id int64) string             { return fmt.Sprintf("svc:%d", id) }
func EndpointID(svc int64, n string) string { return fmt.Sprintf("ep:%d:%s", svc, n) }
func FindingID(id string) string            { return "find:" + id }

func (g *Graph) add(n Node) *Node {
	if g.byID == nil {
		g.byID = map[string]int{}
	}
	if i, ok := g.byID[n.ID]; ok {
		return &g.Nodes[i]
	}
	g.byID[n.ID] = len(g.Nodes)
	g.Nodes = append(g.Nodes, n)
	return &g.Nodes[len(g.Nodes)-1]
}

// Node returns a node by id, or nil.
func (g *Graph) Node(id string) *Node {
	if g == nil {
		return nil
	}
	if g.byID == nil {
		g.reindex()
	}
	if i, ok := g.byID[id]; ok {
		return &g.Nodes[i]
	}
	return nil
}

func (g *Graph) reindex() {
	g.byID = make(map[string]int, len(g.Nodes))
	for i, n := range g.Nodes {
		g.byID[n.ID] = i
	}
}

func (g *Graph) link(from, to, typ string, props map[string]any) {
	if from == "" || to == "" || from == to || g.Node(from) == nil || g.Node(to) == nil {
		return
	}
	g.Edges = append(g.Edges, Edge{From: from, To: to, Type: typ, Props: props})
}

func str(v any) string { s, _ := v.(string); return s }

var sevRank = map[string]int{"Critical": 3, "High": 2, "Low": 1}

func hot(n *Node, sev string) {
	n.Hot = true
	if sevRank[sev] > sevRank[n.Severity] {
		n.Severity = sev
	}
}

// Build makes the free graph.
func Build(in Input) *Graph {
	g := &Graph{Locked: LockedLayers, overrides: in.Areas}
	limit := in.Limit
	if limit == 0 {
		limit = FreeRepos
	}

	// Repositories: those production runs first, then the rest by name.
	running := map[string]bool{}
	for _, s := range in.Services {
		if s.Code.Repo != "" {
			running[norm(s.Code.Repo)] = true
		}
	}
	idx := map[string]*indexer.Index{}
	var names []string
	for _, ix := range in.Indexes {
		if ix == nil || ix.Repo == "" {
			continue
		}
		k := norm(ix.Repo)
		if _, ok := idx[k]; !ok {
			names = append(names, ix.Repo)
		}
		idx[k] = ix
	}
	sort.SliceStable(names, func(i, j int) bool {
		ri, rj := running[norm(names[i])], running[norm(names[j])]
		if ri != rj {
			return ri
		}
		return norm(names[i]) < norm(names[j])
	})
	shown := map[string]bool{}
	for i, r := range names {
		if limit > 0 && i >= limit {
			g.MoreRepos = append(g.MoreRepos, r)
			continue
		}
		shown[norm(r)] = true
		g.Repos = append(g.Repos, r)
	}

	// Code: repository → file → function, and local calls.
	funcs := map[string]string{} // repo|file|qualname and repo|qualname → node id
	for _, r := range g.Repos {
		ix := idx[norm(r)]
		g.add(Node{ID: RepoID(r), Type: Repo, Label: r, Sub: short(ix.Commit), Repo: r, Props: map[string]any{"commit": ix.Commit, "files": len(ix.Files)}})
		for _, f := range ix.Files {
			if indexer.IsTestPath(f.Path) {
				continue
			}
			var fns []indexer.Site
			for _, s := range f.Sites {
				if s.Kind == indexer.SiteFunction {
					fns = append(fns, s)
				}
			}
			if len(fns) == 0 {
				continue
			}
			props := map[string]any{"lines": f.Lines, "language": f.Language}
			if len(f.FixMarkers) > 0 {
				props["fix_markers"] = f.FixMarkers
			}
			g.add(Node{ID: FileID(r, f.Path), Type: File, Label: f.Path, Repo: r, Props: props})
			g.link(RepoID(r), FileID(r, f.Path), Contains, nil)
			for _, s := range fns {
				q := qual(s)
				if q == "" {
					continue
				}
				id := FuncID(r, f.Path, q)
				p := map[string]any{"line": s.Line}
				if rt, ok := s.Facts["route"].(map[string]any); ok && rt != nil {
					p["route"] = strings.TrimSpace(str(rt["method"]) + " " + str(rt["path"]))
				}
				switch e := s.Facts["effects"].(type) {
				case []any:
					if len(e) > 0 {
						p["effects"] = e
					}
				case []string:
					if len(e) > 0 {
						p["effects"] = e
					}
				}
				g.add(Node{ID: id, Type: Function, Label: q, Sub: fmt.Sprintf("%s:%d", f.Path, s.Line), Repo: r, Props: p})
				g.link(FileID(r, f.Path), id, Contains, nil)
				funcs[norm(r)+"|"+f.Path+"|"+q] = id
				if _, dup := funcs[norm(r)+"|"+q]; !dup {
					funcs[norm(r)+"|"+q] = id
				}
			}
		}
		for _, f := range ix.Files {
			for _, s := range f.Sites {
				if s.Kind != indexer.SiteFunction {
					continue
				}
				from := funcs[norm(r)+"|"+f.Path+"|"+qual(s)]
				calls, _ := s.Facts["calls_local"].([]any)
				for _, c := range calls {
					path, q, ok := strings.Cut(str(c), ":")
					if !ok {
						continue
					}
					g.link(from, funcs[norm(r)+"|"+path+"|"+q], Calls, nil)
				}
			}
		}
	}
	findFunc := func(repo, file, sym string) string {
		if !shown[norm(repo)] || sym == "" {
			return ""
		}
		if id := funcs[norm(repo)+"|"+file+"|"+sym]; id != "" {
			return id
		}
		return funcs[norm(repo)+"|"+sym]
	}

	// Production: services, endpoints, dependencies.
	byName := map[string]string{}
	for _, s := range in.Services {
		id := ServiceID(s.ID)
		label := s.Name
		sub := strings.Trim(s.Env+" / "+s.Cluster, " /")
		p := map[string]any{"requests": s.Requests, "error_rate": s.ErrorRate, "p95_ms": s.P95Ms, "versions": s.Versions, "instances": s.Instances}
		if s.Code.ThirdParty != "" {
			p["third_party"] = s.Code.ThirdParty
		}
		g.add(Node{ID: id, Type: Service, Label: label, Sub: sub, Props: p})
		byName[norm(s.Name)] = id
		if s.Code.Repo != "" && shown[norm(s.Code.Repo)] {
			g.link(id, RepoID(s.Code.Repo), Runs, map[string]any{"commit": s.Code.Commit, "match": s.Code.Match})
		}
	}
	for _, s := range in.Services {
		if in.Detail == nil {
			break
		}
		d := in.Detail(s.ID)
		if d == nil {
			continue
		}
		sid := ServiceID(s.ID)
		for _, ep := range d.Endpoints {
			eid := EndpointID(s.ID, ep.Name)
			g.add(Node{ID: eid, Type: Endpoint, Label: ep.Name, Sub: s.Name, Props: map[string]any{"requests": ep.Count, "error_rate": ep.ErrorRate, "p95_ms": ep.P95Ms}})
			g.link(sid, eid, Serves, nil)
			if l := ep.Link; l != nil {
				g.link(eid, findFunc(l.Repo, l.File, l.Symbol), HandledBy, map[string]any{"method": l.Method, "confidence": l.Confidence})
			}
		}
		for _, dep := range d.Dependencies {
			target := byName[norm(dep.Peer)]
			if target == "" {
				name := dep.Peer
				if name == "" {
					name = dep.Name
				}
				kind := dep.System
				if kind == "" {
					kind = dep.Kind
				}
				target = "dep:" + norm(kind) + ":" + norm(name)
				g.add(Node{ID: target, Type: Dependency, Label: name, Sub: kind})
			}
			g.link(sid, target, Calls, map[string]any{"operation": dep.Name, "calls": dep.Count, "error_rate": dep.ErrorRate, "p95_ms": dep.P95Ms})
		}
	}

	// Findings and fixes.
	for _, f := range in.Findings {
		if f.Location.Branch != "" {
			continue // branch scans are never joined with production
		}
		at := findFunc(f.Location.Repo, f.Location.File, f.Location.Symbol)
		if at == "" && shown[norm(f.Location.Repo)] && f.Location.File != "" {
			if g.Node(FileID(f.Location.Repo, f.Location.File)) != nil {
				at = FileID(f.Location.Repo, f.Location.File)
			}
		}
		var svcs []string
		for _, e := range f.Evidence {
			if id := byName[norm(serviceName(e.Service))]; id != "" {
				svcs = append(svcs, id)
			}
		}
		if at == "" && len(svcs) == 0 {
			continue
		}
		label := f.CheckID
		if f.Title != "" {
			label = f.Title
		}
		fid := FindingID(f.ID)
		g.add(Node{ID: fid, Type: Finding, Label: label, Sub: string(f.Origin), Repo: f.Location.Repo, Hot: true, Severity: f.Severity,
			Props: map[string]any{"check": f.CheckID, "origin": string(f.Origin), "severity": f.Severity}})
		if at != "" {
			g.link(fid, at, FoundIn, nil)
			hot(g.Node(at), f.Severity)
		}
		for _, s := range svcs {
			g.link(fid, s, FiredOn, nil)
			hot(g.Node(s), f.Severity)
		}
	}
	for _, pr := range in.PRs {
		fid := FindingID(pr.FindingID)
		if g.Node(fid) == nil {
			continue
		}
		xid := "fix:" + pr.FindingID
		label := pr.Repo
		if pr.Number > 0 {
			label = fmt.Sprintf("%s#%d", pr.Repo, pr.Number)
		}
		g.add(Node{ID: xid, Type: Fix, Label: label, Sub: pr.State, Repo: pr.Repo, Props: map[string]any{"state": pr.State, "url": pr.URL}})
		g.link(fid, xid, FixedBy, nil)
	}
	return g
}

// serviceName takes "prod / cluster / shop" or "shop" and returns "shop".
func serviceName(s string) string {
	if i := strings.LastIndex(s, "/"); i >= 0 {
		return strings.TrimSpace(s[i+1:])
	}
	return strings.TrimSpace(s)
}

func qual(s indexer.Site) string {
	if q := str(s.Facts["qualname"]); q != "" {
		return q
	}
	if q := str(s.Facts["qualified"]); q != "" {
		return q
	}
	if q := str(s.Facts["name"]); q != "" {
		return q
	}
	return s.Symbol
}

func short(c string) string {
	if len(c) > 10 {
		return c[:10]
	}
	return c
}

// Stats summarises the graph.
func (g *Graph) Stats() Stats {
	st := Stats{Nodes: len(g.Nodes), Edges: len(g.Edges), ByType: map[string]int{}}
	runs, handled := map[string]bool{}, map[string]bool{}
	for _, e := range g.Edges {
		switch e.Type {
		case Runs:
			runs[e.From] = true
		case HandledBy:
			handled[e.From] = true
		}
	}
	for _, n := range g.Nodes {
		st.ByType[n.Type]++
		switch n.Type {
		case Service:
			st.Services++
			if runs[n.ID] {
				st.ServicesLinked++
			}
		case Endpoint:
			st.Endpoints++
			if handled[n.ID] {
				st.EndpointsLinked++
			}
		}
	}
	return st
}

// rank orders neighbours: findings and production first, hot nodes first.
var typeRank = map[string]int{Finding: 0, Fix: 1, Service: 2, Endpoint: 3, Function: 4, Dependency: 5, Repo: 6, File: 7}

// Focus returns the part of the graph within depth steps of a node,
// showing at most perNode neighbours of each node (the rest are counted
// in More). Unknown focus returns nil.
func (g *Graph) Focus(id string, depth, perNode int) *Graph {
	if g.Node(id) == nil {
		return nil
	}
	if depth < 1 {
		depth = 1
	}
	if perNode < 1 {
		perNode = 12
	}
	adj := map[string][]string{}
	for _, e := range g.Edges {
		adj[e.From] = append(adj[e.From], e.To)
		adj[e.To] = append(adj[e.To], e.From)
	}
	keep := map[string]bool{id: true}
	more := map[string]int{}
	frontier := []string{id}
	for d := 0; d < depth; d++ {
		var next []string
		for _, n := range frontier {
			var nb []string
			seen := map[string]bool{}
			for _, m := range adj[n] {
				if !keep[m] && !seen[m] {
					seen[m] = true
					nb = append(nb, m)
				}
			}
			sort.SliceStable(nb, func(i, j int) bool {
				a, b := g.Node(nb[i]), g.Node(nb[j])
				if a.Hot != b.Hot {
					return a.Hot
				}
				if typeRank[a.Type] != typeRank[b.Type] {
					return typeRank[a.Type] < typeRank[b.Type]
				}
				return a.Label < b.Label
			})
			if len(nb) > perNode {
				more[n] = len(nb) - perNode
				nb = nb[:perNode]
			}
			for _, m := range nb {
				keep[m] = true
				next = append(next, m)
			}
		}
		frontier = next
	}
	// Findings and their fixes are annotations: show those on any node in
	// view, whatever the depth.
	for _, e := range g.Edges {
		if (e.Type == FoundIn || e.Type == FiredOn) && keep[e.To] {
			keep[e.From] = true
		}
	}
	for _, e := range g.Edges {
		if e.Type == FixedBy && keep[e.From] {
			keep[e.To] = true
		}
	}
	out := &Graph{Repos: g.Repos, MoreRepos: g.MoreRepos, Locked: g.Locked, More: more, overrides: g.overrides}
	for _, n := range g.Nodes {
		if keep[n.ID] {
			out.add(n)
		}
	}
	for _, e := range g.Edges {
		if keep[e.From] && keep[e.To] {
			out.Edges = append(out.Edges, e)
		}
	}
	return out
}

// DefaultFocus picks where to start: the busiest service with code, else
// the first service, else the first repository.
func (g *Graph) DefaultFocus() string {
	best, bestReq := "", int64(-1)
	for _, n := range g.Nodes {
		if n.Type != Service {
			continue
		}
		r, _ := n.Props["requests"].(int64)
		if n.Hot {
			r += 1 << 40
		}
		if r > bestReq {
			best, bestReq = n.ID, r
		}
	}
	if best != "" {
		return best
	}
	for _, n := range g.Nodes {
		if n.Type == Repo {
			return n.ID
		}
	}
	return ""
}

// Path returns a chain from a finding through its code to production:
// finding → function → endpoint → service → dependencies. Used for the
// "How this connects" card.
func (g *Graph) Path(findingID string) []Node {
	start := g.Node(FindingID(findingID))
	if start == nil {
		return nil
	}
	in := map[string][]Edge{}
	outE := map[string][]Edge{}
	for _, e := range g.Edges {
		outE[e.From] = append(outE[e.From], e)
		in[e.To] = append(in[e.To], e)
	}
	chain := []Node{*start}
	var fn, svc string
	for _, e := range outE[start.ID] {
		switch e.Type {
		case FoundIn:
			fn = e.To
		case FiredOn:
			svc = e.To
		}
	}
	if fn != "" {
		chain = append(chain, *g.Node(fn))
		// The endpoint handled by this function, or by one that calls it.
		ep := ""
		for _, e := range in[fn] {
			if e.Type == HandledBy {
				ep = e.From
			}
		}
		if ep == "" {
			for _, c := range in[fn] {
				if c.Type != Calls {
					continue
				}
				for _, e := range in[c.From] {
					if e.Type == HandledBy {
						ep = e.From
					}
				}
			}
		}
		if ep != "" {
			chain = append(chain, *g.Node(ep))
			for _, e := range in[ep] {
				if e.Type == Serves {
					svc = e.From
				}
			}
		}
	}
	if svc != "" {
		chain = append(chain, *g.Node(svc))
		n := 0
		for _, e := range outE[svc] {
			if e.Type == Calls && n < 3 {
				chain = append(chain, *g.Node(e.To))
				n++
			}
		}
	}
	return chain
}
