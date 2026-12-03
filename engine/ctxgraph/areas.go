// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ctxgraph

// Business areas: the graph starts from what the system
// does — Checkout, Orders, Payments — instead of every file and function.
// Areas are worked out deterministically from what the engine already has:
// endpoint paths, folder and module names, and who calls what. A team can
// rename, merge or split them with an areas file (Input.Areas).

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

// Area kinds.
const (
	Core       = "core"       // the work the system exists for
	Supporting = "supporting" // sign-in, accounts, admin, notifications
	Platform   = "platform"   // health, metrics, docs, shared utilities
)

// More node types for the system and area views.
const (
	AreaNode = "area"
	DepKind  = "dependency kind" // a kind of dependency seen in code: databases, caches…
)

// Edge types of the system and area views.
const (
	ServedBy = "SERVED_BY" // area → service
	Uses     = "USES"      // area or function → dependency (kind)
)

// AreaID is an area's node id.
func AreaID(name string) string { return "area:" + strings.ToLower(name) }

// Area is one business area.
type Area struct {
	Name      string         `json:"name"`
	Kind      string         `json:"kind"`
	Endpoints []string       `json:"endpoints"`
	Functions []string       `json:"functions"`
	Services  []string       `json:"services"`
	Requests  int64          `json:"requests"`
	Errors    float64        `json:"errors"` // error requests
	Findings  map[string]int `json:"findings"`
	// Uses are the kinds of dependency its code reaches (databases, caches…).
	Uses []string `json:"uses,omitempty"`
}

// ErrorRate is the share of its requests that failed.
func (a *Area) ErrorRate() float64 {
	if a.Requests == 0 {
		return 0
	}
	return a.Errors / float64(a.Requests)
}

// FindingCount is its open findings.
func (a *Area) FindingCount() int {
	n := 0
	for _, c := range a.Findings {
		n += c
	}
	return n
}

var skipSegment = map[string]bool{"api": true, "v1": true, "v2": true, "v3": true, "v4": true, "internal": true, "public": true, "rest": true, "graphql": true}
var skipDir = map[string]bool{"src": true, "app": true, "apps": true, "lib": true, "libs": true, "pkg": true, "internal": true, "cmd": true, "server": true,
	"services": true, "service": true, "api": true, "core": true, "main": true, "backend": true, "python": true, "code": true}
var platformWords = map[string]bool{"health": true, "healthz": true, "ready": true, "readyz": true, "live": true, "livez": true, "metrics": true, "status": true,
	"docs": true, "openapi": true, "swagger": true, "ping": true, "version": true, "utils": true, "util": true, "helpers": true, "helper": true, "common": true,
	"config": true, "settings": true, "logging": true, "log": true, "telemetry": true, "observability": true, "middleware": true, "db": true, "database": true,
	"models": true, "schemas": true, "types": true, "constants": true, "shared": true, "base": true, "init": true}
var supportingWords = map[string]bool{"auth": true, "login": true, "logout": true, "signin": true, "signup": true, "session": true, "sessions": true,
	"user": true, "users": true, "account": true, "accounts": true, "profile": true, "admin": true, "notify": true, "notification": true,
	"notifications": true, "email": true, "emails": true, "webhook": true, "webhooks": true, "settings_page": true}

// generic file names that say nothing about the business.
var genericFile = map[string]bool{"app": true, "main": true, "server": true, "index": true, "__init__": true, "wsgi": true, "asgi": true,
	"manage": true, "run": true, "handlers": true, "views": true, "routes": true, "api": true, "lib": true, "mod": true}

func title(s string) string {
	s = strings.NewReplacer("-", " ", "_", " ").Replace(strings.ToLower(s))
	parts := strings.Fields(s)
	for i, p := range parts {
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, " ")
}

// fromRoute is the area word of an endpoint path: "/api/v1/orders/{id}" →
// "orders". Empty for "/".
func fromRoute(route string) string {
	if i := strings.IndexByte(route, ' '); i >= 0 {
		route = route[i+1:] // "POST /checkout"
	}
	for _, seg := range strings.Split(route, "/") {
		seg = strings.ToLower(strings.TrimSpace(seg))
		if seg == "" || skipSegment[seg] || strings.HasPrefix(seg, "{") || strings.HasPrefix(seg, ":") || strings.HasPrefix(seg, "<") {
			continue
		}
		return seg
	}
	return ""
}

// fromPath is the area word of a file: "src/payments/stripe.py" → "payments";
// "billing.py" → "billing"; "app.py" → "".
func fromPath(file string) string {
	dir := path.Dir(file)
	for _, seg := range strings.Split(dir, "/") {
		seg = strings.ToLower(seg)
		if seg == "." || seg == "" || skipDir[seg] {
			continue
		}
		return seg
	}
	base := strings.ToLower(strings.TrimSuffix(path.Base(file), path.Ext(file)))
	if genericFile[base] {
		return ""
	}
	return base
}

func kindOf(word string) string {
	w := strings.ToLower(strings.ReplaceAll(word, " ", "_"))
	switch {
	case platformWords[w]:
		return Platform
	case supportingWords[w]:
		return Supporting
	}
	return Core
}

// Overrides rename and group areas: area name → patterns. A pattern matches
// an endpoint path prefix ("/payments"), a file path prefix ("billing/") or
// a word of the automatic area ("checkout").
type Overrides map[string][]string

func (o Overrides) match(route, file, auto string) string {
	names := make([]string, 0, len(o))
	for n := range o {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		for _, p := range o[n] {
			p = strings.TrimSpace(p)
			switch {
			case p == "":
			case strings.HasPrefix(p, "/") && route != "" && strings.HasPrefix(strings.ToLower(routePath(route)), strings.ToLower(p)):
				return n
			case strings.HasSuffix(p, "/") && file != "" && strings.HasPrefix(file, p):
				return n
			case auto != "" && strings.EqualFold(p, auto):
				return n
			}
		}
	}
	return ""
}

func routePath(r string) string {
	if i := strings.IndexByte(r, ' '); i >= 0 {
		return r[i+1:]
	}
	return r
}

const sharedArea = "Shared code"

// Areas works out the business areas of the graph: each endpoint and
// function gets one. Handlers take their endpoint's area; other functions
// their folder's or module's, else the area of the functions that call
// them (or Shared code when several areas do).
func (g *Graph) Areas() (map[string]*Area, map[string]string) {
	of := map[string]string{} // node id → area name
	in, out := map[string][]Edge{}, map[string][]Edge{}
	for _, e := range g.Edges {
		in[e.To] = append(in[e.To], e)
		out[e.From] = append(out[e.From], e)
	}
	name := func(route, file string) string {
		auto := ""
		if route != "" {
			auto = fromRoute(route)
		}
		if auto == "" && file != "" {
			auto = fromPath(file)
		}
		if n := g.overrides.match(route, file, auto); n != "" {
			return n
		}
		if auto == "" {
			return ""
		}
		return title(auto)
	}
	fileOf := func(n *Node) string {
		if s := n.Sub; s != "" {
			if i := strings.LastIndexByte(s, ':'); i > 0 {
				return s[:i]
			}
		}
		return ""
	}
	// Endpoints, and the functions that handle them.
	for _, n := range g.Nodes {
		if n.Type != Endpoint {
			continue
		}
		a := name(n.Label, "")
		if a == "" {
			a = sharedArea
		}
		of[n.ID] = a
		for _, e := range out[n.ID] {
			if e.Type == HandledBy {
				if _, ok := of[e.To]; !ok {
					of[e.To] = a
				}
			}
		}
	}
	// Functions with a route in code (no traffic yet) or a telling folder.
	for _, n := range g.Nodes {
		if n.Type != Function {
			continue
		}
		if _, ok := of[n.ID]; ok {
			continue
		}
		rt, _ := n.Props["route"].(string)
		if a := name(rt, fileOf(&n)); a != "" && (rt != "" || fromPath(fileOf(&n)) != "") {
			of[n.ID] = a
		}
	}
	// The rest inherit from their callers, a few rounds.
	for round := 0; round < 6; round++ {
		changed := false
		for _, n := range g.Nodes {
			if n.Type != Function {
				continue
			}
			if _, ok := of[n.ID]; ok {
				continue
			}
			seen := map[string]bool{}
			for _, e := range in[n.ID] {
				if e.Type == Calls {
					if a, ok := of[e.From]; ok {
						seen[a] = true
					}
				}
			}
			switch len(seen) {
			case 0:
				continue
			case 1:
				for a := range seen {
					of[n.ID] = a
				}
			default:
				of[n.ID] = sharedArea
			}
			changed = true
		}
		if !changed {
			break
		}
	}
	for _, n := range g.Nodes {
		if n.Type == Function {
			if _, ok := of[n.ID]; !ok {
				of[n.ID] = sharedArea
			}
		}
	}

	areas := map[string]*Area{}
	get := func(a string) *Area {
		if areas[a] == nil {
			k := kindOf(a)
			if a == sharedArea {
				k = Platform
			}
			areas[a] = &Area{Name: a, Kind: k, Findings: map[string]int{}}
		}
		return areas[a]
	}
	serves := map[string]string{} // endpoint → service
	for _, e := range g.Edges {
		if e.Type == Serves {
			serves[e.To] = e.From
		}
	}
	uses := map[string]map[string]bool{}
	for _, n := range g.Nodes {
		a, ok := of[n.ID]
		if !ok {
			continue
		}
		ar := get(a)
		switch n.Type {
		case Endpoint:
			ar.Endpoints = append(ar.Endpoints, n.ID)
			req := int64(num(n.Props["requests"]))
			ar.Requests += req
			ar.Errors += num(n.Props["error_rate"]) * float64(req)
			if s := serves[n.ID]; s != "" && !contains(ar.Services, s) {
				ar.Services = append(ar.Services, s)
			}
		case Function:
			ar.Functions = append(ar.Functions, n.ID)
			for _, k := range depKinds(n.Props["effects"]) {
				if uses[a] == nil {
					uses[a] = map[string]bool{}
				}
				uses[a][k] = true
			}
		}
	}
	for _, e := range g.Edges {
		if e.Type != FoundIn {
			continue
		}
		f := g.Node(e.From)
		if a, ok := of[e.To]; ok && f != nil {
			get(a).Findings[f.Severity]++
		}
	}
	for a, ks := range uses {
		for k := range ks {
			areas[a].Uses = append(areas[a].Uses, k)
		}
		sort.Strings(areas[a].Uses)
	}
	return areas, of
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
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

// depKinds turns a function's code effects into dependency kinds.
var effectKind = map[string]string{"db": "Databases", "cache": "Caches", "queue": "Queues", "http": "External APIs", "model": "AI providers"}

func depKinds(v any) []string {
	var es []string
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			es = append(es, fmt.Sprint(e))
		}
	case []string:
		es = x
	}
	var out []string
	for _, e := range es {
		if k := effectKind[e]; k != "" && !contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// SortedAreas orders areas: core first, then by findings, traffic and name.
func SortedAreas(areas map[string]*Area) []*Area {
	out := make([]*Area, 0, len(areas))
	for _, a := range areas {
		out = append(out, a)
	}
	rank := map[string]int{Core: 0, Supporting: 1, Platform: 2}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if rank[a.Kind] != rank[b.Kind] {
			return rank[a.Kind] < rank[b.Kind]
		}
		if a.FindingCount() != b.FindingCount() {
			return a.FindingCount() > b.FindingCount()
		}
		if a.Requests != b.Requests {
			return a.Requests > b.Requests
		}
		return a.Name < b.Name
	})
	return out
}

// MaxPerColumn is how many boxes a column of the system and area views
// shows before "+N more".
const MaxPerColumn = 8

// SystemMap is the top level: business areas, the services that serve them
// and what they depend on, with one edge per pair.
func (g *Graph) SystemMap() *Graph {
	areas, _ := g.Areas()
	out := &Graph{Repos: g.Repos, MoreRepos: g.MoreRepos, Locked: g.Locked, More: map[string]int{}}
	sorted := SortedAreas(areas)
	shown := 0
	var platform []*Area
	for _, a := range sorted {
		if a.Kind == Platform {
			platform = append(platform, a)
			continue
		}
		if shown == MaxPerColumn {
			out.More["areas"]++
			continue
		}
		shown++
		out.addArea(a)
	}
	// Platform areas fold into one box.
	if len(platform) > 0 {
		p := &Area{Name: "Platform", Kind: Platform, Findings: map[string]int{}}
		for _, a := range platform {
			p.Endpoints = append(p.Endpoints, a.Endpoints...)
			p.Functions = append(p.Functions, a.Functions...)
			p.Requests += a.Requests
			p.Errors += a.Errors
			for k, v := range a.Findings {
				p.Findings[k] += v
			}
			for _, s := range a.Services {
				if !contains(p.Services, s) {
					p.Services = append(p.Services, s)
				}
			}
			for _, u := range a.Uses {
				if !contains(p.Uses, u) {
					p.Uses = append(p.Uses, u)
				}
			}
		}
		out.addArea(p)
	}
	// Services and what they call.
	svcEdges := map[[2]string]Edge{}
	for _, e := range g.Edges {
		if e.Type != Calls {
			continue
		}
		from := g.Node(e.From)
		if from == nil || from.Type != Service {
			continue
		}
		svcEdges[[2]string{e.From, e.To}] = e
	}
	for _, n := range out.Nodes {
		if n.Type != AreaNode {
			continue
		}
		for _, s := range n.Props["services"].([]string) {
			if sn := g.Node(s); sn != nil {
				out.add(*sn)
				out.link(n.ID, s, ServedBy, nil)
			}
		}
	}
	// Which code each service runs (not drawn; read by the cards).
	for _, e := range g.Edges {
		if e.Type == Runs && out.Node(e.From) != nil {
			if rn := g.Node(e.To); rn != nil {
				out.add(*rn)
				out.Edges = append(out.Edges, e)
			}
		}
	}
	for k, e := range svcEdges {
		if out.Node(k[0]) == nil {
			continue
		}
		if to := g.Node(k[1]); to != nil {
			out.add(*to)
			out.link(k[0], k[1], Calls, e.Props)
		}
	}
	// Dependencies seen only in code (no telemetry yet): one box per kind.
	hasRuntimeDeps := false
	for _, n := range out.Nodes {
		if n.Type == Dependency {
			hasRuntimeDeps = true
		}
	}
	for _, n := range out.Nodes {
		if n.Type != AreaNode {
			continue
		}
		if hasRuntimeDeps && len(n.Props["services"].([]string)) > 0 {
			continue
		}
		for _, k := range n.Props["uses"].([]string) {
			id := "kind:" + strings.ToLower(k)
			out.add(Node{ID: id, Type: DepKind, Label: k, Sub: "seen in code"})
			out.link(n.ID, id, Uses, nil)
		}
	}
	return out
}

func (g *Graph) addArea(a *Area) {
	sub := a.Kind
	switch {
	case a.Requests > 0:
		sub = fmt.Sprintf("%s · %s req · %s errors", a.Kind, shortCount(a.Requests), pct(a.ErrorRate()))
	case len(a.Endpoints) > 0:
		sub = fmt.Sprintf("%s · %d endpoint%s", a.Kind, len(a.Endpoints), plural(len(a.Endpoints)))
	case len(a.Functions) > 0:
		sub = fmt.Sprintf("%s · %d function%s", a.Kind, len(a.Functions), plural(len(a.Functions)))
	}
	n := Node{ID: AreaID(a.Name), Type: AreaNode, Label: a.Name, Sub: sub, Props: map[string]any{
		"kind": a.Kind, "endpoints": len(a.Endpoints), "functions": len(a.Functions), "requests": a.Requests, "error_rate": a.ErrorRate(),
		"findings": a.FindingCount(), "services": append([]string(nil), a.Services...), "uses": append([]string(nil), a.Uses...)}}
	for _, s := range []string{"Critical", "High", "Low"} {
		if a.Findings[s] > 0 {
			n.Hot = true
			n.Severity = s
			break
		}
	}
	g.add(n)
}

func shortCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%dk", n/1000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

func pct(r float64) string {
	if r == 0 {
		return "0%"
	}
	if r < 0.001 {
		return "<0.1%"
	}
	return fmt.Sprintf("%.1f%%", r*100)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// AreaView is one area: its endpoints, the functions behind them (findings
// first) and what they depend on. Nil when there is no such area.
func (g *Graph) AreaView(name string) *Graph {
	areas, of := g.Areas()
	var members []*Area
	if strings.EqualFold(name, "Platform") {
		for _, a := range areas {
			if a.Kind == Platform {
				members = append(members, a)
			}
		}
	} else {
		for _, a := range areas {
			if strings.EqualFold(a.Name, name) {
				members = append(members, a)
			}
		}
	}
	if len(members) == 0 {
		return nil
	}
	inArea := map[string]bool{}
	for _, a := range members {
		inArea[a.Name] = true
	}
	member := func(id string) bool { return inArea[of[id]] }
	out := &Graph{Repos: g.Repos, MoreRepos: g.MoreRepos, Locked: g.Locked, More: map[string]int{}}

	findings := map[string]int{}
	worst := map[string]string{}
	for _, e := range g.Edges {
		if e.Type == FoundIn {
			if f := g.Node(e.From); f != nil {
				findings[e.To]++
				if sevRank[f.Severity] > sevRank[worst[e.To]] {
					worst[e.To] = f.Severity
				}
			}
		}
	}
	// Endpoints, busiest and worst first.
	var eps []Node
	for _, n := range g.Nodes {
		if n.Type == Endpoint && member(n.ID) {
			eps = append(eps, n)
		}
	}
	sort.SliceStable(eps, func(i, j int) bool { return num(eps[i].Props["requests"]) > num(eps[j].Props["requests"]) })
	handlers := map[string]bool{}
	for i, n := range eps {
		if i == MaxPerColumn {
			out.More["endpoints"] = len(eps) - MaxPerColumn
			break
		}
		out.add(n)
	}
	for _, e := range g.Edges {
		if e.Type == HandledBy && out.Node(e.From) != nil {
			handlers[e.To] = true
		}
	}
	// Functions: handlers, then those with findings, then those that reach
	// a dependency; at most MaxPerColumn.
	var fns []Node
	for _, n := range g.Nodes {
		if n.Type == Function && member(n.ID) {
			fns = append(fns, n)
		}
	}
	score := func(n Node) int {
		s := 0
		if handlers[n.ID] {
			s += 4
		}
		if findings[n.ID] > 0 {
			s += 2 + sevRank[worst[n.ID]]
		}
		if len(depKinds(n.Props["effects"])) > 0 {
			s++
		}
		return s
	}
	sort.SliceStable(fns, func(i, j int) bool {
		if score(fns[i]) != score(fns[j]) {
			return score(fns[i]) > score(fns[j])
		}
		return fns[i].Label < fns[j].Label
	})
	for i, n := range fns {
		if i == MaxPerColumn {
			out.More["functions"] = len(fns) - MaxPerColumn
			break
		}
		if findings[n.ID] > 0 {
			n.Hot, n.Severity = true, worst[n.ID]
			if n.Props == nil {
				n.Props = map[string]any{}
			} else {
				p := map[string]any{}
				for k, v := range n.Props {
					p[k] = v
				}
				n.Props = p
			}
			n.Props["findings"] = findings[n.ID]
		}
		out.add(n)
	}
	for _, e := range g.Edges {
		switch e.Type {
		case HandledBy, Calls:
			if out.Node(e.From) != nil && out.Node(e.To) != nil {
				out.Edges = append(out.Edges, e)
			}
		}
	}
	// What the area's functions reach.
	for _, n := range out.Nodes {
		if n.Type != Function {
			continue
		}
		for _, k := range depKinds(n.Props["effects"]) {
			id := "kind:" + strings.ToLower(k)
			out.add(Node{ID: id, Type: DepKind, Label: k, Sub: "seen in code"})
			out.link(n.ID, id, Uses, nil)
		}
	}
	return out
}
