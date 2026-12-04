// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/ctxgraph"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/outcome"
)

// Action lanes, in the order the graph's first column groups them.
const (
	LaneFixNow     = "fix-now"
	LanePrevent    = "prevent"
	LaneInFlight   = "in-flight"
	LaneUnblock    = "unblock"
	LaneRules      = "rules"
	LaneContribute = "contribute"
)

var laneInfo = map[string]struct{ Label, Color string }{
	LaneFixNow:     {"Fix now · runtime", "#dc2626"},
	LanePrevent:    {"Prevent · pre-merge", "#ea580c"},
	LaneInFlight:   {"In flight", "#2563eb"},
	LaneUnblock:    {"Unblock", "#ca8a04"},
	LaneRules:      {"Rules", "#7c3aed"},
	LaneContribute: {"Contribute", "#0d9488"},
}

// laneOrder lists the lanes for counts and the API.
var laneOrder = []string{LaneFixNow, LanePrevent, LaneInFlight, LaneUnblock, LaneRules, LaneContribute}

// Action is one thing that needs a person, drawn as a card in the graph's
// first column. Every field is deterministic: worked out from findings, fix
// pull requests, fix outcomes, rule reactions, contributions and setup health.
// Pro detection logic never appears here: only a check's name.
type Action struct {
	Lane      string `json:"lane"`
	LaneLabel string `json:"lane_label"`
	Title     string `json:"title"`
	Detail    string `json:"detail"`
	Severity  string `json:"severity,omitempty"`
	Button    string `json:"button"`
	Href      string `json:"href"`
	// External marks a link that leaves the console (a pull request).
	External bool `json:"external,omitempty"`
	// Area is the business area it affects; Target the graph node it is drawn
	// to (an area, service or function), when there is one.
	Area   string `json:"area,omitempty"`
	Target string `json:"target,omitempty"`
	// Function is the code node it sits on, for the area view.
	Function string `json:"-"`
	// Repo is the repository it is about, "" when it is about the whole
	// engine (rules, contributions, setup).
	Repo  string  `json:"repo,omitempty"`
	Score float64 `json:"score"`
	Why   string  `json:"why"`
	Color string  `json:"-"`
}

// actionSet is every action, ranked, with counts per lane.
type actionSet struct {
	All    []Action
	Counts map[string]int
}

func lane(a *Action, l string) {
	a.Lane, a.LaneLabel, a.Color = l, laneInfo[l].Label, laneInfo[l].Color
}

// sevBase ranks findings: production first, then severity.
func sevBase(origin finding.Origin, sev string) (float64, string) {
	s := map[string]float64{"Critical": 3, "High": 2, "Low": 1}[sev]
	if s == 0 {
		s = 1
	}
	switch origin {
	case finding.OriginBoth:
		return 900 + 30*s, "seen in production and matched by a rule"
	case finding.OriginRuntime:
		return 850 + 30*s, "production is showing it now"
	}
	return 400 + 60*s, "found in the code before it reaches production"
}

// trafficBonus raises actions in busy, failing business areas.
func trafficBonus(a *ctxgraph.Area) (float64, string) {
	if a == nil || a.Requests == 0 {
		return 0, ""
	}
	b := math.Min(60, math.Log10(float64(a.Requests)+1)*15) + math.Min(60, a.ErrorRate()*400)
	return b, fmt.Sprintf("%s handles %s requests with %s errors", a.Name, count(a.Requests), pctText(a.ErrorRate()))
}

func pctText(r float64) string {
	s, _ := rate(r)
	return s
}

func routeButton(f finding.Finding) string {
	switch finding.RouteOf(f).Key {
	case finding.RouteRuleFix:
		return "Accept fix →"
	case finding.RouteModelFix:
		return "Review draft →"
	case finding.RouteModelFound:
		return "Review →"
	case finding.RouteRuntimeOnly:
		if f.Origin == finding.OriginRuntime {
			return "Investigate →"
		}
	}
	return "Read guidance →"
}

// graphLinks finds, for each finding in the graph, the code node and the
// service it hangs on.
func graphLinks(g *ctxgraph.Graph) (code, svc map[string]string) {
	code, svc = map[string]string{}, map[string]string{}
	for _, e := range g.Edges {
		switch e.Type {
		case ctxgraph.FoundIn:
			if _, ok := code[e.From]; !ok {
				code[e.From] = e.To
			}
		case ctxgraph.FiredOn:
			if _, ok := svc[e.From]; !ok {
				svc[e.From] = e.To
			}
		}
	}
	return code, svc
}

// actions gathers everything that needs a person. Each source is optional:
// an engine without fix pull requests or contributions simply has fewer lanes.
func (s *server) actions(ctx context.Context, g *ctxgraph.Graph) actionSet {
	areas, areaOf := g.Areas()
	code, svcOf := graphLinks(g)
	areaFor := func(node string) (string, *ctxgraph.Area) {
		name := areaOf[node]
		return name, areas[name]
	}
	var out []Action
	names := map[string]string{} // finding id -> display name
	where := map[string]string{} // finding id -> code node
	if s.cfg.Recs != nil {
		items, _ := s.cfg.Recs.List(ctx, book.Filter{View: "open"})
		for _, it := range items {
			name := firstNonEmptyStr(it.Name, it.Title, it.CheckID)
			names[it.ID] = name
			fid := ctxgraph.FindingID(it.ID)
			node := code[fid]
			if l := it.Location; node == "" && l.Symbol != "" {
				// Findings the graph does not draw still sit on their function.
				if id := ctxgraph.FuncID(l.Repo, l.File, l.Symbol); g.Node(id) != nil {
					node = id
				}
			}
			where[it.ID] = node
			if it.Reaction != nil { // accepted or otherwise decided: followed under In flight
				continue
			}
			a := Action{Title: name, Severity: it.Severity, Button: routeButton(it.Finding), Href: "/findings/" + url.PathEscape(it.ID), Function: node, Repo: it.Location.Repo}
			if it.Origin == finding.OriginPreMerge {
				lane(&a, LanePrevent)
			} else {
				lane(&a, LaneFixNow)
			}
			base, why := sevBase(it.Origin, it.Severity)
			areaName, ar := areaFor(node)
			if node == "" && svcOf[fid] != "" {
				a.Target = svcOf[fid]
			}
			bonus, bwhy := trafficBonus(ar)
			a.Area, a.Score = areaName, base+bonus
			a.Why = joinWhy(severityWhy(it.Severity), why, bwhy)
			var det []string
			if it.Severity != "" {
				det = append(det, it.Severity)
			}
			if areaName != "" {
				det = append(det, areaName)
			}
			if ar != nil && ar.Requests > 0 && it.Origin != finding.OriginPreMerge {
				det = append(det, pctText(ar.ErrorRate())+" errors")
			} else if l := it.Location; l.Symbol != "" || l.File != "" {
				loc := l.Symbol
				if loc != "" && l.File != "" {
					loc += "() "
				}
				if l.File != "" {
					loc += fileBase(l.File)
					if l.StartLine > 0 {
						loc += fmt.Sprintf(":%d", l.StartLine)
					}
				}
				det = append(det, loc)
			}
			a.Detail = strings.Join(det, " · ")
			out = append(out, a)
		}
	}
	// In flight: open fix pull requests, then merged fixes still being watched.
	seenPR := map[string]bool{}
	if s.cfg.FixPRs != nil {
		recs, _ := s.cfg.FixPRs.List()
		for _, p := range fixpr.ByPull(recs) {
			if p.State != fixpr.StateOpen {
				continue
			}
			seenPR[p.URL] = true
			a := Action{Title: fmt.Sprintf("Fix PR #%d waiting", p.Number), Button: "Open PR ↗", Href: p.URL, External: true, Repo: p.Repo}
			lane(&a, LaneInFlight)
			first := ""
			if len(p.Findings) > 0 {
				first = p.Findings[0]
			}
			areaName, _ := areaFor(where[first])
			a.Area, a.Function = areaName, where[first]
			age := time.Since(p.OpenedAt)
			merge := "waiting for checks and review"
			if p.AutoMerge {
				merge = "merges itself when checks pass"
			}
			a.Detail = strings.Join(nonEmpty(areaName, nOf(len(p.Findings), "fix", "fixes"), merge), " · ")
			days := math.Min(10, age.Hours()/24)
			a.Score = 560 + days*10
			a.Why = joinWhy("an accepted fix is not in the code yet", fmt.Sprintf("open for %s", ageText(age)))
			out = append(out, a)
		}
	}
	if s.cfg.Fixes != nil {
		for _, t := range s.cfg.Fixes.All() {
			name := firstNonEmptyStr(names[t.FindingID], t.CheckID)
			areaName, _ := areaFor(where[t.FindingID])
			switch t.Stage {
			case outcome.StageReverted:
				a := Action{Title: "Fix removed after merge: " + name, Button: "Review →", Href: "/findings/" + url.PathEscape(t.FindingID), Area: areaName, Function: where[t.FindingID], Repo: t.Repo}
				lane(&a, LaneFixNow)
				a.Detail = strings.Join(nonEmpty(areaName, prText(t.Number)), " · ")
				a.Score = 930
				a.Why = "a fix that was merged is gone from a later commit, so the problem may be back"
				out = append(out, a)
			case outcome.StageMerged, outcome.StagePresent, outcome.StageDeployed:
				if seenPR[t.URL] {
					continue
				}
				seenPR[t.URL] = true
				a := Action{Title: firstNonEmptyStr(prText(t.Number), "Fix") + " merged · being watched", Button: "View →", Href: "/findings/" + url.PathEscape(t.FindingID), Area: areaName, Function: where[t.FindingID], Repo: t.Repo}
				lane(&a, LaneInFlight)
				a.Detail = strings.Join(nonEmpty(areaName, name, stageText(t.Stage)), " · ")
				a.Score = 240
				a.Why = "nothing to do unless it regresses; shown so you know it is followed"
				out = append(out, a)
			}
		}
	}
	// Unblock: services production reports with no code to link to, and
	// setup problems that leave parts of the graph empty.
	for _, n := range g.Nodes {
		if n.Type != ctxgraph.Service || num(n.Props["requests"]) == 0 || hasRuns(g, n.ID) {
			continue
		}
		if tp, _ := n.Props["third_party"].(string); tp != "" {
			continue // someone else's software (such as the LiteLLM Proxy): no index expected
		}
		a := Action{Title: n.Label + " has no code index", Button: "Fix setup →", Href: "/indexes", Target: n.ID}
		lane(&a, LaneUnblock)
		a.Detail = count(n.Props["requests"]) + " requests can't be linked to code"
		a.Score = 500 + math.Min(80, math.Log10(num(n.Props["requests"])+1)*15)
		a.Why = "without a code index its production problems can't point at code"
		out = append(out, a)
	}
	if s.cfg.Console != nil {
		for _, h := range s.cfg.Console.Health() {
			important := h.Name == "Code indexes" || h.Name == "Telemetry arriving" || h.Name == "Rules loaded"
			if h.Status == "ok" || (h.Status == "warn" && !important) {
				continue
			}
			a := Action{Title: h.Name + ": " + h.Detail, Button: "Fix setup →", Href: "/health"}
			lane(&a, LaneUnblock)
			a.Detail = trunc(h.Fix, 60)
			a.Score = map[string]float64{"bad": 640, "warn": 470}[h.Status]
			a.Why = "setup health reports it; parts of the graph stay empty until it is fixed"
			out = append(out, a)
		}
		// Rules: rules people keep rejecting, and your own rules in shadow.
		shadow := 0
		for _, r := range s.cfg.Console.Rules() {
			if r.Rejected >= 3 && r.Rejected >= 2*r.Accepted {
				a := Action{Title: "Noisy rule: " + firstNonEmptyStr(r.Name, r.ID), Button: "Review rule →", Href: "/rules/catalog/" + url.PathEscape(r.ID)}
				lane(&a, LaneRules)
				a.Detail = fmt.Sprintf("rejected %d of %d times", r.Rejected, max(r.Shown, r.Rejected+r.Accepted))
				a.Score = 380 + math.Min(60, float64(r.Rejected)*5)
				a.Why = "people mostly reject it here; tune it or send a precision report"
				out = append(out, a)
			}
			if (r.Origin == "custom" || r.Origin == "proposed") && r.Status == "shadow" {
				shadow++
			}
		}
		if shadow > 0 {
			a := Action{Title: nOf(shadow, "of your rules is", "of your rules are") + " in shadow", Button: "Review →", Href: "/rules"}
			lane(&a, LaneRules)
			a.Detail = "they run silently until you turn them on"
			a.Score = 200
			a.Why = "rules you created or proposed wait for your decision"
			out = append(out, a)
		}
		// Contribute: rejected findings worth reporting, accepted agent work
		// worth sharing, and proposals waiting for their pull request.
		r := (&http.Request{}).WithContext(ctx)
		if q := s.queue(r); len(q) > 0 {
			a := Action{Title: nOf(len(q), "rejected finding", "rejected findings") + " ready to send", Button: "Send →", Href: "/contributions"}
			lane(&a, LaneContribute)
			a.Detail = "you review it first"
			a.Score = 330
			a.Why = "your rejections make the rules more precise for everyone"
			out = append(out, a)
		}
		if q := s.modelQueue(r); len(q) > 0 {
			a := Action{Title: nOf(len(q), "accepted agent finding", "accepted agent findings") + " to share", Button: "Review →", Href: "/contributions"}
			lane(&a, LaneContribute)
			a.Detail = "can become new rules or fix templates"
			a.Score = 160
			a.Why = "patterns the agent found and you accepted"
			out = append(out, a)
		}
		for _, c := range s.cfg.Console.Contributions() {
			if c.PR == 0 && c.URL != "" && strings.HasPrefix(c.Status, "pull request started") {
				a := Action{Title: "Contribution waiting for its PR", Button: "Create PR ↗", Href: c.URL, External: true}
				lane(&a, LaneContribute)
				a.Detail = trunc(c.Title, 48)
				a.Score = 300
				a.Why = "you started it; GitHub is waiting for you to create the pull request"
				out = append(out, a)
			}
		}
	}
	// Area targets: an action is drawn to its business area on the system map.
	for i := range out {
		if out[i].Target == "" && out[i].Area != "" {
			out[i].Target = ctxgraph.AreaID(out[i].Area)
			if ar := areas[out[i].Area]; ar != nil && ar.Kind == ctxgraph.Platform {
				out[i].Target = ctxgraph.AreaID("Platform")
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Title < out[j].Title
	})
	set := actionSet{All: out, Counts: map[string]int{}}
	for _, a := range out {
		set.Counts[a.Lane]++
	}
	return set
}

func hasRuns(g *ctxgraph.Graph, id string) bool {
	for _, e := range g.Edges {
		if e.Type == ctxgraph.Runs && e.From == id {
			return true
		}
	}
	return false
}

func severityWhy(sev string) string {
	if sev == "" {
		return ""
	}
	return strings.ToLower(sev) + " severity"
}

func joinWhy(parts ...string) string {
	return strings.Join(nonEmpty(parts...), "; ")
}

func nonEmpty(parts ...string) []string {
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func firstNonEmptyStr(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func nOf(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func prText(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("PR #%d", n)
}

func stageText(st string) string {
	switch st {
	case outcome.StageMerged:
		return "merged, not yet in a new index"
	case outcome.StagePresent:
		return "in the code, not yet deployed"
	case outcome.StageDeployed:
		return "running in production"
	}
	return st
}

func ageText(d time.Duration) string {
	switch {
	case d < time.Hour:
		return "under an hour"
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

func fileBase(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// forRepo keeps the actions about one repository (a graph node id such as
// "repo:acme/shop") and those about the whole engine.
func (set actionSet) forRepo(rp string) actionSet {
	if rp == "" {
		return set
	}
	out := actionSet{Counts: map[string]int{}}
	for _, a := range set.All {
		if a.Repo == "" || ctxgraph.RepoID(a.Repo) == rp {
			out.All = append(out.All, a)
			out.Counts[a.Lane]++
		}
	}
	return out
}

// forView keeps the actions that belong to a view: everything on the system
// map, an area's own actions in the area view.
func (set actionSet) forView(area string) actionSet {
	if area == "" {
		return set
	}
	out := actionSet{Counts: map[string]int{}}
	for _, a := range set.All {
		if strings.EqualFold(a.Area, area) {
			out.All = append(out.All, a)
			out.Counts[a.Lane]++
		}
	}
	return out
}

// Action column geometry.
const (
	actW, actH, actRow, actGap, actShown = 300, 56, 66, 40, 8
)

// gAct is an action card placed on the drawing.
type gAct struct {
	Action
	Y                 int
	Short, ShortD     string
	BtnW, BtnX, BtnTX int
	LaneUp            string
	MoreBox           bool
}

// withActions puts the actions in a first column and draws a line from each
// to the node it affects. The rest of the drawing moves right by DX.
func withActions(d drawing, set actionSet, all bool, moreHref string) drawing {
	if len(set.All) == 0 {
		return d
	}
	d.DX = actW + actGap + 10
	shown := set.All
	if !all && len(shown) > actShown {
		shown = shown[:actShown]
	}
	pos := map[string][2]int{}
	for _, n := range d.Nodes {
		pos[n.ID] = [2]int{n.X + d.DX, n.Y}
	}
	for i, a := range shown {
		y := gTop + i*actRow
		bw := len([]rune(a.Button))*6 + 16
		d.Acts = append(d.Acts, gAct{Action: a, Y: y, Short: trunc(a.Title, 38), ShortD: trunc(a.Detail, 46), BtnW: bw, BtnX: actW - 8 - bw, BtnTX: actW - 8 - bw/2, LaneUp: strings.ToUpper(a.LaneLabel)})
		t := a.Target
		if _, ok := pos[a.Function]; ok && a.Function != "" {
			t = a.Function
		}
		p, ok := pos[t]
		if !ok {
			continue
		}
		x1, y1, x2, y2 := 10+actW, y+actH/2, p[0], p[1]+d.BoxH/2
		mx := (x1 + x2) / 2
		d.ActEdges = append(d.ActEdges, gActEdge{D: fmt.Sprintf("M%d %d C%d %d, %d %d, %d %d", x1, y1, mx, y1, mx, y2, x2, y2), Color: a.Color, Tip: a.Title})
	}
	rows := len(shown)
	if left := len(set.All) - len(shown); left > 0 {
		var parts []string
		hidden := map[string]int{}
		for _, a := range set.All[len(shown):] {
			hidden[a.Lane]++
		}
		for _, l := range laneOrder {
			if n := hidden[l]; n > 0 {
				parts = append(parts, fmt.Sprintf("%s %d", strings.SplitN(laneInfo[l].Label, " ·", 2)[0], n))
			}
		}
		d.Acts = append(d.Acts, gAct{Action: Action{Title: fmt.Sprintf("+%d more", left), Href: moreHref}, Y: gTop + rows*actRow, MoreBox: true,
			Short: fmt.Sprintf("+%d more", left), ShortD: trunc(strings.Join(parts, " · "), 46)})
		rows++
	}
	d.ActTitle = fmt.Sprintf("Needs you · %d", len(set.All))
	d.W += d.DX
	if h := gTop + rows*actRow + 10; h > d.H {
		d.H = h
	}
	return d
}

// gActEdge is the line from an action to the node it affects.
type gActEdge struct {
	D, Color, Tip string
}
