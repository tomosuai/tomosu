// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/prorules"
)

// ProRules is the engine's Pro rules, as the console sees them: their status
// and what may be shown about each (never how it detects).
type ProRules interface {
	Status() prorules.Status
	Refresh(ctx context.Context) error
	// Readable says unencrypted Pro rules are accepted (development only).
	Readable() bool
}

// proCovers is what the Pro rules add, in words.
var proCovers = []string{
	"Concurrency and resource lifecycle: locks, connections and files released on every path",
	"Retries and partial failure: retry safety, idempotency, timers and backoff",
	"Caching resilience: stampedes, stale data, cache outages",
	"Error-handling semantics and failure-path signals",
	"Production signals for databases, queues, caches and downstream services",
	"gRPC, Redis and AI provider error codes",
	"Production-learned pairings and sharper versions of community rules, updated as soon as they are proven",
}

type proRow struct {
	prorules.RuleInfo
	CategoryName string
	Findings     int
}

func (s *server) proRulesRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /prorules", s.proRulesPage)
	mux.HandleFunc("GET /api/prorules", s.apiProRules)
	mux.HandleFunc("POST /prorules/refresh", jsonAnswers(s.proRulesRefresh))
}

func (s *server) proRulesData(r *http.Request) map[string]any {
	q := r.URL.Query()
	data := map[string]any{"Product": brand.DisplayName, "Covers": proCovers, "Done": q.Get("done"), "Problem": q.Get("problem"), "Plan": cloudclient.PlanCommunity}
	if s.cfg.PRI != nil {
		st := s.cfg.PRI.Status()
		data["Cloud"], data["SignedIn"] = st.Open, st.SignedIn
		if st.SignedIn {
			data["Plan"], data["Email"] = st.Plan, st.Email
		}
	}
	if s.cfg.ProRules == nil {
		return data
	}
	st := s.cfg.ProRules.Status()
	data["St"], data["Readable"] = st, s.cfg.ProRules.Readable()
	if st.Active {
		now := time.Now()
		data["Updated"], data["ExpiresIn"] = daysAgo(st.CreatedAt, now), daysLeft(st.ExpiresAt, now)
	}
	if st.Source == cloudclient.ProSourceLicense && st.Entitled {
		data["Plan"] = cloudclient.PlanPro // an engine with a license key and no sign-in
	}
	counts := map[string]int{}
	if s.cfg.Recs != nil && st.Active {
		items, _ := s.cfg.Recs.List(r.Context(), book.Filter{View: "open"})
		for _, it := range items {
			counts[it.CheckID]++
		}
	}
	var cats map[string]string
	if s.cfg.Names != nil {
		cats, _ = s.cfg.Names()
	}
	var all []proRow
	catSeen := map[string]string{}
	for _, ri := range st.Rules {
		row := proRow{RuleInfo: ri, CategoryName: cats[ri.Category], Findings: counts[ri.ID]}
		all = append(all, row)
		catSeen[ri.Category] = row.Category1()
	}
	// Search, filter, sort and pages; all in the
	// address, so a view can be shared.
	f := proFilter{Q: strings.TrimSpace(q.Get("q")), Cat: q.Get("cat"), Open: q.Get("open") == "1", Sort: q.Get("sort")}
	switch f.Sort {
	case "name", "category":
	default:
		f.Sort = "findings"
	}
	var rows []proRow
	for _, row := range all {
		if f.match(row) {
			rows = append(rows, row)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		switch f.Sort {
		case "name":
			if na, nb := strings.ToLower(a.Label()), strings.ToLower(b.Label()); na != nb {
				return na < nb
			}
		case "category":
			if ca, cb := strings.ToLower(a.Category1()), strings.ToLower(b.Category1()); ca != cb {
				return ca < cb
			}
		default:
			if a.Findings != b.Findings {
				return a.Findings > b.Findings
			}
		}
		return a.ID < b.ID
	})
	var catList []proCat
	for id, name := range catSeen {
		catList = append(catList, proCat{ID: id, Name: name})
	}
	sort.Slice(catList, func(i, j int) bool { return strings.ToLower(catList[i].Name) < strings.ToLower(catList[j].Name) })
	pg := paginate(q, "page", len(rows), 20)
	data["Rows"], data["Pager"], data["F"], data["Cats"] = pageOf(rows, pg), pg, f, catList
	data["Total"], data["Matching"] = len(all), len(rows)
	return data
}

// proFilter is the Pro rules page's search, filters and sort.
type proFilter struct {
	Q, Cat, Sort string
	Open         bool
}

// Any says a search or filter narrows the list.
func (f proFilter) Any() bool { return f.Q != "" || f.Cat != "" || f.Open }

func (f proFilter) match(row proRow) bool {
	if f.Cat != "" && row.Category != f.Cat {
		return false
	}
	if f.Open && row.Findings == 0 {
		return false
	}
	if f.Q == "" {
		return true
	}
	q := strings.ToLower(f.Q)
	for _, v := range []string{row.ID, row.Name, row.Category, row.CategoryName, row.Prevents} {
		if strings.Contains(strings.ToLower(v), q) {
			return true
		}
	}
	return false
}

type proCat struct{ ID, Name string }

// Label is the rule's name, or its id when it has none.
func (r proRow) Label() string {
	if r.Name != "" {
		return r.Name
	}
	return r.ID
}

// Category1 is the category's name, or its id when it has none.
func (r proRow) Category1() string {
	if r.CategoryName != "" {
		return r.CategoryName
	}
	return r.Category
}

// daysAgo says when the Pro rules in use were issued: "today", "yesterday" or "N days ago".
func daysAgo(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := int(now.Local().Truncate(24*time.Hour).Sub(t.Local().Truncate(24*time.Hour)).Hours() / 24)
	switch {
	case d <= 0:
		return "today"
	case d == 1:
		return "yesterday"
	}
	return fmt.Sprintf("%d days ago", d)
}

// daysLeft says when the Pro rules in use stop working: "in N days", "tomorrow", "today".
func daysLeft(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	h := t.Sub(now).Hours()
	switch {
	case h <= 0:
		return "now"
	case h < 24:
		return "today"
	case h < 48:
		return "tomorrow"
	}
	return fmt.Sprintf("in %d days", int(h/24))
}

func (s *server) proRulesPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pageTmpl.ExecuteTemplate(w, "prorules", s.proRulesData(r)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *server) apiProRules(w http.ResponseWriter, r *http.Request) {
	if s.cfg.ProRules == nil {
		writeJSON(w, http.StatusOK, prorules.Status{})
		return
	}
	writeJSON(w, http.StatusOK, s.cfg.ProRules.Status())
}

func (s *server) proRulesRefresh(w http.ResponseWriter, r *http.Request) {
	actor, msg, ok := s.allow(r, scopeWrite, "")
	if !ok {
		http.Redirect(w, r, "/prorules?problem="+url.QueryEscape(msg), http.StatusSeeOther)
		return
	}
	if s.cfg.ProRules == nil {
		http.Redirect(w, r, "/prorules?problem="+url.QueryEscape("Pro rules are not available on this engine."), http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if err := s.cfg.ProRules.Refresh(ctx); err != nil {
		http.Redirect(w, r, "/prorules?problem="+url.QueryEscape("Could not update the Pro rules: "+err.Error()), http.StatusSeeOther)
		return
	}
	s.event("rules", actor, "checked Tomosu cloud for newer Pro rules")
	http.Redirect(w, r, "/prorules?done="+url.QueryEscape("Pro rules are up to date."), http.StatusSeeOther)
}

const proRulesHTML = `{{define "prorules"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Pro Rules · {{.Product}}</title>{{template "style"}}</head><body><main>
{{template "nav" "prorules"}}
<div class="pagehead"><div><h1>Pro Rules</h1><div class="sub">More and sharper rules from {{product}} cloud, used in every scan, fix and PRI.</div></div><span class="planbadge plan-{{.Plan}}">{{if eq .Plan "pro"}}Pro{{else}}Community{{end}}</span></div>
{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}{{with .Done}}<div class="banner good">{{.}}</div>{{end}}
{{if .Readable}}<div class="banner warn"><strong>Development mode:</strong> Pro rules are accepted without encryption (<span class="code">cloud.pro_rules.allow_readable</span>). Turn it off before sharing this engine.</div>{{end}}
{{$st := .St}}{{if and $st $st.Entitled}}
<div class="card prostat"><div class="prost">{{if $st.Active}}<span class="dot ok"></span><div><strong>{{$st.Checks}} Pro rule{{if ne $st.Checks 1}}s{{end}} in use</strong><div class="muted">Updated {{.Updated}} · expires {{.ExpiresIn}} ({{stamp $st.ExpiresAt}}), renewed by itself before then{{if $st.Prompts}} · {{$st.Prompts}} Pro prompt{{if ne $st.Prompts 1}}s{{end}} for model calls{{end}}</div><div class="muted">Version {{$st.Version}}{{if not $st.LastCheck.IsZero}} · checked {{stamp $st.LastCheck}}{{end}}{{if eq $st.Source "license key"}} · with this engine's license key{{end}}</div>{{if $st.LastError}}<div class="muted">Last update failed: {{$st.LastError}}</div>{{end}}</div>
{{else}}<span class="dot"></span><div><strong>{{if $st.LastError}}Pro rules are not in use{{else}}Getting your Pro rules…{{end}}</strong><div class="muted">{{if $st.LastError}}{{$st.LastError}}{{else}}They arrive within a minute of signing in{{if eq $st.Source "license key"}} (or of starting with a license key){{end}}.{{end}}</div></div>{{end}}</div>
<form method="post" action="/prorules/refresh" class="inline"><button class="secondary compact" type="submit">Update now</button></form></div>
{{if .Total}}<form class="filters prfilters" method="get" role="search">
<label class="grow">Search<input type="search" name="q" value="{{.F.Q}}" placeholder="Rule, category or what it protects against"></label>
<label>Category<select name="cat" data-autosubmit><option value="">All</option>{{range .Cats}}<option value="{{.ID}}"{{if eq .ID $.F.Cat}} selected{{end}}>{{.Name}}</option>{{end}}</select></label>
<label>Sort by<select name="sort" data-autosubmit><option value="findings"{{if eq .F.Sort "findings"}} selected{{end}}>Open findings</option><option value="name"{{if eq .F.Sort "name"}} selected{{end}}>Name</option><option value="category"{{if eq .F.Sort "category"}} selected{{end}}>Category</option></select></label>
<label class="inlinecheck"><input type="checkbox" name="open" value="1" data-autosubmit{{if .F.Open}} checked{{end}}> Only rules with open findings</label>
<button class="secondary compact" type="submit">Search</button>{{if .F.Any}} <a href="/prorules">Clear</a>{{end}}</form>
<div class="muted prcount">{{if .F.Any}}{{.Matching}} of {{.Total}} Pro rules match{{else}}{{.Total}} Pro rules{{end}}</div>{{end}}
{{with .Rows}}<div class="card table"><table><tr><th>Rule</th><th>Category</th><th>Protects against</th><th class="num">Open findings</th></tr>
{{range .}}<tr><td><a href="/rules/catalog/{{.ID}}">{{.Label}}</a><div class="muted code" style="font-size:12px">{{.ID}}</div></td><td>{{.Category1}}</td><td>{{.Prevents}}</td><td class="num">{{if .Findings}}<a href="/findings">{{.Findings}}</a>{{else}}0{{end}}</td></tr>{{end}}</table></div>{{template "pager" $.Pager}}{{else}}{{if .F.Any}}<div class="card muted">No Pro rule matches. <a href="/prorules">Clear the search</a></div>{{end}}{{end}}
<p class="muted">How each Pro rule detects stays encrypted on this computer. Only its name and what it protects against are shown. They update by themselves and keep working offline until the date above.</p>
{{else}}<div class="profgrid"><section class="card"><h2>What Pro adds</h2><ul class="wticks">{{range .Covers}}<li>{{.}}</li>{{end}}</ul></section>
<section class="card"><h2>{{if and .SignedIn (ne .Plan "pro")}}Your account has no Pro plan{{else}}Get Pro{{end}}</h2>
{{if .SignedIn}}<p>Signed in to {{product}} cloud as <strong>{{.Email}}</strong>.{{if ne .Plan "pro"}} Pro rules come with the Pro plan.{{else}} Your Pro rules are on their way.{{end}}</p>
{{else}}<p>Sign up for {{product}} cloud with your Google or GitHub account. Pro rules then arrive here by themselves, encrypted to this engine, and every scan uses them.</p><a class="btn" href="/pri?back=/prorules">Sign up for Pro</a>{{end}}
<p class="muted">Pro rules come to this engine, and scans run here.</p></section></div>{{end}}
</main></body></html>{{end}}`

const proRulesCSS = `.prfilters{display:flex;flex-wrap:wrap;gap:10px;align-items:end;margin:4px 0 6px}.prfilters .grow{flex:1 1 260px}.prfilters .grow input{width:100%}.prcount{margin:0 0 8px}
.prostat{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;margin-bottom:12px}.prost{display:flex;align-items:center;gap:10px}
.prost .dot{width:10px;height:10px;border-radius:50%;background:var(--muted);flex:none}.prost .dot.ok{background:var(--ok)}
`
