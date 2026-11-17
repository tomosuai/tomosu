package ui

import (
	"context"
	"net/http"
	"net/url"
	"sort"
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

// proCovers is what the Pro rules add, in words (the brief's Pro proposal).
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
	mux.HandleFunc("POST /prorules/refresh", s.proRulesRefresh)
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
	var rows []proRow
	for _, ri := range st.Rules {
		rows = append(rows, proRow{RuleInfo: ri, CategoryName: cats[ri.Category], Findings: counts[ri.ID]})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Findings != rows[j].Findings {
			return rows[i].Findings > rows[j].Findings
		}
		return rows[i].ID < rows[j].ID
	})
	data["Rows"] = rows
	return data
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
<title>Pro rules · {{.Product}}</title>{{template "style"}}</head><body><main>
{{template "nav" "prorules"}}
<div class="pagehead"><div><h1>Pro rules</h1><div class="sub">More and sharper rules from {{product}} cloud, used in every scan, fix and PRI.</div></div><span class="planbadge plan-{{.Plan}}">{{if eq .Plan "pro"}}Pro{{else}}Community{{end}}</span></div>
{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}{{with .Done}}<div class="banner good">{{.}}</div>{{end}}
{{if .Readable}}<div class="banner warn"><strong>Development mode:</strong> Pro rules are accepted without encryption (<span class="code">cloud.pro_rules.allow_readable</span>). Turn it off before sharing this engine.</div>{{end}}
{{$st := .St}}{{if and $st $st.Entitled}}
<div class="card prostat"><div class="prost">{{if $st.Active}}<span class="dot ok"></span><div><strong>{{$st.Checks}} Pro rule{{if ne $st.Checks 1}}s{{end}} in use</strong><div class="muted">Version {{$st.Version}}{{if not $st.LastCheck.IsZero}} · checked {{stamp $st.LastCheck}}{{end}} · works offline until {{stamp $st.ExpiresAt}}</div></div>
{{else}}<span class="dot"></span><div><strong>{{if $st.LastError}}Pro rules are not in use{{else}}Getting your Pro rules…{{end}}</strong><div class="muted">{{if $st.LastError}}{{$st.LastError}}{{else}}They arrive within a minute of signing in.{{end}}</div></div>{{end}}</div>
<form method="post" action="/prorules/refresh" class="inline"><button class="secondary compact" type="submit">Update now</button></form></div>
{{with .Rows}}<div class="card table"><table><tr><th>Rule</th><th>Category</th><th>Protects against</th><th class="num">Open findings</th></tr>
{{range .}}<tr><td><a href="/rules/catalog/{{.ID}}">{{if .Name}}{{.Name}}{{else}}{{.ID}}{{end}}</a><div class="muted code" style="font-size:12px">{{.ID}}</div></td><td>{{if .CategoryName}}{{.CategoryName}}{{else}}{{.Category}}{{end}}</td><td>{{.Prevents}}</td><td class="num">{{if .Findings}}<a href="/findings">{{.Findings}}</a>{{else}}0{{end}}</td></tr>{{end}}</table></div>{{end}}
<p class="muted">How each Pro rule detects stays encrypted on this computer. Only its name and what it protects against are shown. They update by themselves and keep working offline until the date above.</p>
{{else}}<div class="profgrid"><section class="card"><h2>What Pro adds</h2><ul class="wticks">{{range .Covers}}<li>{{.}}</li>{{end}}</ul></section>
<section class="card"><h2>{{if and .SignedIn (ne .Plan "pro")}}Your account has no Pro plan{{else}}Get Pro{{end}}</h2>
{{if .SignedIn}}<p>Signed in to {{product}} cloud as <strong>{{.Email}}</strong>.{{if ne .Plan "pro"}} Pro rules come with the Pro plan.{{else}} Your Pro rules are on their way.{{end}}</p>
{{else}}<p>Sign up for {{product}} cloud with your Google or GitHub account. Pro rules then arrive here by themselves, encrypted to this engine, and every scan uses them.</p><a class="btn" href="/pri?back=/prorules">Sign up for Pro</a>{{end}}
<p class="muted">Your code never leaves this computer. Only the rules come in.</p></section></div>{{end}}
</main></body></html>{{end}}`

const proRulesCSS = `.prostat{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;margin-bottom:12px}.prost{display:flex;align-items:center;gap:10px}
.prost .dot{width:10px;height:10px;border-radius:50%;background:var(--muted);flex:none}.prost .dot.ok{background:var(--ok)}
`
