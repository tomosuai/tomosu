// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"fmt"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/events"
)

// consoleRoutes adds the console pages.
func (s *server) consoleRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /dashboard", s.dashboardPage)
	mux.HandleFunc("GET /api/dashboard", s.apiDashboard)
	mux.HandleFunc("GET /health", s.healthPage)
	mux.HandleFunc("GET /api/health", s.apiHealth)
	mux.HandleFunc("GET /indexes", s.indexesPage)
	mux.HandleFunc("GET /settings", s.settingsPage)
	mux.HandleFunc("GET /api/settings", s.apiSettings)
	mux.HandleFunc("POST /api/settings", s.saveSettings)
	mux.HandleFunc("POST /settings/index-store/test", s.testIndexStore)
	mux.HandleFunc("POST /api/settings/models", s.listModels)
	mux.HandleFunc("GET /rules/catalog", s.catalogPage)
	mux.HandleFunc("GET /api/rules/catalog", s.apiCatalog)
	mux.HandleFunc("GET /rules/catalog/{id}", s.rulePage)
	mux.HandleFunc("POST /api/rules/catalog/{id}/customize", s.customizeRule)
	mux.HandleFunc("POST /api/rules/catalog/{id}/test", s.testRule)
	mux.HandleFunc("POST /api/rules/catalog/{id}/save", s.saveRule)
	mux.HandleFunc("POST /api/rules/catalog/{id}/rollback", s.rollbackRule)
	mux.HandleFunc("GET /integrations", s.integrationsPage)
	mux.HandleFunc("POST /api/integrations/{host}/test", s.testIntegration)
	mux.HandleFunc("GET /contributions", s.contributionsPage)
	mux.HandleFunc("POST /api/contributions/propose", s.proposeRule)
	mux.HandleFunc("POST /api/contributions/auto", s.autoContribute)
	mux.HandleFunc("POST /contribute/plan", s.autoContribute)
	mux.HandleFunc("GET /contribute/plan/{id}", s.autoPlanPage)
	mux.HandleFunc("POST /api/contributions/auto/{id}/apply", s.autoApply)
	mux.HandleFunc("POST /api/contributions/correct", s.correctRule)
	mux.HandleFunc("GET /contributions/{id}/download", s.downloadContribution)
	mux.HandleFunc("GET /contributions/new", s.newContributionPage)
	mux.HandleFunc("POST /api/contributions", s.submitContribution)
	mux.HandleFunc("GET /api/contributions", s.apiContributions)
	mux.HandleFunc("GET /api/contributions/queue", s.apiQueue)
	mux.HandleFunc("GET /api/contributions/draft", s.apiDraft)
}

// dashboardFilter reads the page's filters.
func dashboardFilter(r *http.Request) (events.Filter, time.Time, time.Time, string) {
	q := r.URL.Query()
	rng := firstOr(q.Get("range"), "30d")
	days := map[string]int{"7d": 7, "30d": 30, "90d": 90, "365d": 365}[rng]
	if days == 0 {
		days, rng = 30, "30d"
	}
	until := time.Now()
	since := until.AddDate(0, 0, -days+1).Truncate(24 * time.Hour)
	return events.Filter{Since: since, Until: until, Repo: q.Get("repo"), Service: q.Get("service"), Env: q.Get("env")}, since, until, rng
}

func (s *server) dashboardData(r *http.Request) (map[string]any, error) {
	f, since, until, rng := dashboardFilter(r)
	es, err := s.cfg.Console.Events(f)
	if err != nil {
		return nil, err
	}
	d := events.Build(es, since, until)
	if s.cfg.Names != nil {
		cats, checks := s.cfg.Names()
		for i, b := range d.ByCategory {
			if n := cats[b.Name]; n != "" {
				d.ByCategory[i].Name = b.Name + " · " + n
			}
		}
		for i, b := range d.ByRule {
			if n := checks[b.Name]; n != "" {
				d.ByRule[i].Name = n
			}
		}
	}
	// Fix sources are stored as keys ("template", "ai-drafted"); people see
	// what made the fix.
	labelled := map[string]int{}
	for k, n := range d.FixSources {
		labelled[fixSourceLabel(k)] += n
	}
	d.FixSources = labelled
	recent, _ := s.cfg.Console.Events(events.Filter{Limit: 12, Repo: f.Repo, Service: f.Service, Env: f.Env})
	d.Recent = recent
	repos, services, envs := s.cfg.Console.Facets()
	var prs any
	if s.cfg.FixPRs != nil {
		rs, _ := s.cfg.FixPRs.List()
		var keep []fixpr.Record
		for _, x := range rs {
			if f.Repo == "" || x.Repo == f.Repo || strings.HasSuffix(f.Repo, "/"+x.Repo) {
				keep = append(keep, x)
			}
		}
		st := fixpr.Summarise(keep, since)
		prs = st
	}
	return map[string]any{"Glance": s.dashGlance(r.Context(), f.Repo), "PRICharts": s.dashPRICharts(since, until, f.Repo, f.Service), "PRI": s.priView(), "Flight": s.flight(), "PRs": prs, "GitHubOn": s.app() != nil, "Start": s.recommended(r), "Contrib": s.contribStats(r), "Dashboard": d, "Digest": s.cfg.Console.Digest(until.AddDate(0, 0, -7)), "Range": rng, "Repo": f.Repo, "Service": f.Service, "Env": f.Env,
		"Repos": repos, "Services": services, "Envs": envs}, nil
}

// startStep is one recommended action on the dashboard.
type startStep struct {
	Key, Title, Why, Href, Button string
	Done                          bool
}

// startSteps are the recommended actions and how many are done.
type startSteps struct {
	Steps    []startStep
	Done     int
	ViewOnly bool
}

// recommended lists what makes the console useful, ticking off what is
// already done, so a new install knows what to do next and a finished one
// shows nothing.
func (s *server) recommended(r *http.Request) *startSteps {
	gh := s.app() != nil
	scanned, assist := false, false
	if s.cfg.Branches != nil {
		scanned = len(s.cfg.Branches.Scans()) > 0
		assist = s.cfg.Branches.AssistAvailable()
	}
	otel := false
	if s.cfg.Runtime != nil {
		otel = s.cfg.Runtime.Status().LastReceived != ""
	}
	st := &startSteps{ViewOnly: s.session(r) == nil, Steps: []startStep{
		{Key: "github", Title: "Connect GitHub", Why: "Your team signs in with GitHub, scans private repositories and gets fix pull requests when they accept a finding.", Href: "/integrations#github", Button: "Connect", Done: gh},
		{Key: "scan", Title: "Scan a branch", Why: "Check any branch before it merges, of a public repository or of your own.", Href: "/scan", Button: "Scan a branch", Done: scanned},
		{Key: "otel", Title: "Send production data", Why: "Point your OpenTelemetry Collector here to see which problems happen in production.", Href: "/health#otel", Button: "Set up", Done: otel},
		{Key: "model", Title: "Turn on " + finding.Agent(), Why: "It verifies findings, drafts fixes where a rule has none and finds what no rule matched.", Href: "/settings", Button: "Settings", Done: assist},
	}}
	for _, x := range st.Steps {
		if x.Done {
			st.Done++
		}
	}
	if st.Done == len(st.Steps) {
		return nil
	}
	return st
}

func (s *server) dashboardPage(w http.ResponseWriter, r *http.Request) {
	if s.consoleOff(w, "dashboard", "Dashboard") {
		return
	}
	data, err := s.dashboardData(r)
	if data == nil {
		data = map[string]any{}
	}
	data["Error"] = errString(err)
	data["Done"], data["Problem"] = r.URL.Query().Get("done"), r.URL.Query().Get("problem")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = dashTmpl.ExecuteTemplate(w, "dashboard", data)
}

func (s *server) apiDashboard(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Console == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "the dashboard needs the running engine"})
		return
	}
	data, err := s.dashboardData(r)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *server) healthPage(w http.ResponseWriter, r *http.Request) {
	if s.consoleOff(w, "health", "Setup health") {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	checks := s.cfg.Console.Health()
	if s.restart.needed.Load() {
		checks = append([]HealthCheck{{Name: "Restart", Status: "warn", Detail: "settings were saved that apply only after a restart",
			Fix: "use Restart now in the bar at the top of the page"}}, checks...)
	}
	_ = dashTmpl.ExecuteTemplate(w, "health", map[string]any{"Checks": checks, "Otel": s.otelView(r)})
}

func (s *server) apiHealth(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Console == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "needs the running engine"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"checks": s.cfg.Console.Health()})
}

func (s *server) indexesPage(w http.ResponseWriter, r *http.Request) {
	if s.consoleOff(w, "indexes", "Indexes & storage") {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	v := s.cfg.Console.Indexes()
	// A branch scan indexes the code into a temporary folder and deletes it
	// when the scan ends, so it never becomes a loaded index. The page said
	// nothing about them, which reads as if the scans had not happened.
	data := map[string]any{"V": v, "CanPurge": s.cfg.Purge != nil, "Done": r.URL.Query().Get("done"), "Problem": r.URL.Query().Get("problem")}
	if s.cfg.Branches != nil {
		data["Scans"], data["Running"] = s.visibleScanRows(r.Context()), s.visibleRunning(r.Context())
	}
	_ = dashTmpl.ExecuteTemplate(w, "indexes", data)
}

const chartCSS = `<style>
.viz,.pritrend{--series-1:#2a78d6;--series-2:#eb6834;--series-3:#1baf7a}
@media (prefers-color-scheme:dark){:root:not([data-theme=light]) .viz,:root:not([data-theme=light]) .pritrend{--series-1:#3987e5;--series-2:#d95926;--series-3:#199e70}}:root[data-theme=dark] .viz,:root[data-theme=dark] .pritrend{--series-1:#3987e5;--series-2:#d95926;--series-3:#199e70}
.pridash{margin-bottom:18px}.pritrend{margin-bottom:8px}.chart.wide{grid-column:1/-1}
.prilocked{display:flex;align-items:center;justify-content:space-between;gap:16px;margin-bottom:18px;text-decoration:none;color:inherit}.prilocked div{display:flex;flex-direction:column;gap:4px}.prilocked:hover{border-color:var(--accent,#2563eb)}
.dash{display:grid;grid-template-columns:repeat(auto-fit,minmax(360px,1fr));gap:12px}
.chart{position:relative}.chart h3{font-size:14px;margin:0 0 8px}.chart svg{display:block;overflow:visible}
.chart .grid{stroke:var(--line);stroke-width:1}.chart .axis{fill:var(--muted);font-size:11px}.chart .dlabel{fill:var(--fg);font-size:11px}
.chart .cross{stroke:var(--muted);stroke-width:1}
.legend{display:flex;flex-wrap:wrap;gap:12px;font-size:12px;color:var(--muted);margin-top:6px}.legend i,.tip i{display:inline-block;width:10px;height:10px;border-radius:3px;margin-right:5px;vertical-align:-1px}
.tip{position:absolute;pointer-events:none;background:var(--card);border:1px solid var(--line);border-radius:8px;padding:6px 10px;font-size:12px;box-shadow:0 2px 8px rgba(0,0,0,.12);z-index:5;white-space:nowrap}
.tableview{margin-top:6px;font-size:12px}.tableview summary{cursor:pointer;color:var(--muted)}
.filters{display:flex;flex-wrap:wrap;gap:8px;align-items:end;margin:8px 0 4px}.filters label{font-size:12px}
.ok{color:var(--ok)}.bad{color:var(--bad)}
.sevbar{display:flex;gap:2px;height:4px;margin-top:10px;border-radius:2px;overflow:hidden}.sevbar a{display:block;min-width:4px;flex-basis:0}
.sevbar .sev-critical{background:var(--sev-critical)}.sevbar .sev-high{background:var(--sev-high)}.sevbar .sev-low{background:var(--sev-low)}
</style><script src="{{asset "charts.js"}}"></script>`

var dashTmpl = template.Must(template.Must(pageTmpl.Clone()).Funcs(template.FuncMap{
	"stamp":     func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") },
	"pct0":      fmtPct,
	"fixsource": fixSourceLabel,
	"sevbar":    sevBar,
}).Parse(`{{define "dashboard"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Dashboard</title>{{template "style"}}` + chartCSS + `</head><body><main class="wide viz">
{{template "nav" "dashboard"}}
<div class="pagehead"><div><h1>Dashboard</h1><div class="sub">What this engine and your scans found and did. Nothing here leaves this machine.</div></div></div>
{{with .Start}}<div class="card panel recommend"><div class="panel-head"><span class="picon"><svg viewBox="0 0 24 24"><path d="M5 3v18M5 4h11l-2 4 2 4H5"/></svg></span><div><h2>Get started · recommended actions</h2><div class="muted">What makes {{product}} most useful. Each one ticks off by itself once it is done.</div></div><span class="progress">{{.Done}} of {{len .Steps}} done</span></div>
<div class="actrows">{{range .Steps}}<div class="actrow{{if .Done}} done{{end}}" data-step="{{.Key}}"><span class="picon">{{if .Done}}<svg viewBox="0 0 24 24"><path d="M5 12l5 5L20 7"/></svg>{{else if eq .Key "github"}}<svg viewBox="0 0 24 24"><circle cx="6" cy="6" r="2.5"/><circle cx="6" cy="18" r="2.5"/><circle cx="18" cy="8" r="2.5"/><path d="M6 8.5v7M18 10.5c0 4-6 3-10 6"/></svg>{{else if eq .Key "scan"}}<svg viewBox="0 0 24 24"><circle cx="11" cy="11" r="7"/><path d="M20 20l-4-4"/></svg>{{else if eq .Key "otel"}}<svg viewBox="0 0 24 24"><path d="M3 12h4l3-8 4 16 3-8h4"/></svg>{{else}}<svg viewBox="0 0 24 24"><path d="M12 3l1.8 4.2L18 9l-4.2 1.8L12 15l-1.8-4.2L6 9l4.2-1.8zM19 15l.9 2.1L22 18l-2.1.9L19 21l-.9-2.1L16 18l2.1-.9z"/></svg>{{end}}</span>
<div><strong>{{.Title}}</strong><span class="muted">{{if .Done}}Done.{{else}}{{.Why}}{{end}}</span></div>{{if not .Done}}<a class="btn" href="{{.Href}}">{{.Button}}</a>{{end}}</div>{{end}}</div>
{{if .ViewOnly}}<div class="actnote">Working alone? <a href="/unlock?next=/dashboard">Unlock this browser</a> with the start-up key to make changes without GitHub.</div>{{end}}</div>{{end}}
{{with .Error}}<div class="banner bad">{{.}}</div>{{end}}{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}{{with .Done}}<div class="banner good">{{.}}</div>{{end}}
<form class="filters" method="get">
<label>Period<select name="range" data-autosubmit>{{range $r := list "7d" "30d" "90d" "365d"}}<option{{if eq $r $.Range}} selected{{end}}>{{$r}}</option>{{end}}</select></label>
<label>Repository<select name="repo" data-autosubmit><option value="">All</option>{{range .Repos}}<option{{if eq . $.Repo}} selected{{end}}>{{.}}</option>{{end}}</select></label>
<label>Service<select name="service" data-autosubmit><option value="">All</option>{{range .Services}}<option{{if eq . $.Service}} selected{{end}}>{{.}}</option>{{end}}</select></label>
<label>Environment<select name="env" data-autosubmit><option value="">All</option>{{range .Envs}}<option{{if eq . $.Env}} selected{{end}}>{{.}}</option>{{end}}</select></label>
</form>
{{if .Repo}}{{template "pribanner" (pricard .PRI .Repo "repository" (printf "/dashboard?repo=%s" (urlquery .Repo)))}}{{end}}
{{with .Dashboard}}<div class="tiles">
<div class="tile"><b>{{.Headline.Open}}</b><span>open findings</span>{{with sevbar .BySeverity}}<div class="sevbar" aria-label="Open findings by severity">{{range .}}<a class="sev-{{.Key}}" href="/findings?sev={{.Key}}" style="flex-grow:{{.N}}" title="{{.N}} {{.Key}}" aria-label="{{.N}} {{.Key}}"></a>{{end}}</div>{{end}}</div>
<div class="tile" title="Open findings also seen in production"><b>{{.Headline.SeenInProd}}</b><span>in production</span></div>
<div class="tile" title="{{.Headline.Accepted}} accepted, {{.Headline.Rejected}} rejected">{{if or .Headline.Accepted .Headline.Rejected}}<b>{{pct0 .Headline.AcceptRate}}</b><span>accepted</span>{{else}}<b>—</b><span>accepted</span>{{end}}</div>
<div class="tile" title="Median time from a finding to its fix"><b>{{if .Headline.MedianTTFHrs}}{{printf "%.0f" .Headline.MedianTTFHrs}} h{{else}}—{{end}}</b><span>time to fix</span></div>
<div class="tile"><b>{{.Headline.Scans}}</b><span>scans</span></div>
<div class="tile"><b>{{.Headline.ModelRequests}}</b><span>model requests</span></div>
</div>{{end}}
{{with .Glance}}<h2>Open findings at a glance</h2>{{template "glance" .}}{{end}}
{{with .PRICharts}}<h2>Production Reliability Index</h2>
{{if .Signed}}<div class="dash pridash">
<div class="card chart" id="c-pri-time"><h3>PRI over time</h3></div>
<div class="card chart" id="c-pri-services"><h3>Service PRI trends</h3></div>
<div class="card chart" id="c-pri-now"><h3>PRI now, lowest first</h3></div>
<div class="card chart" id="c-pri-indices"><h3>What the score is made of</h3></div>
</div>
<script id="pri-data" type="application/json">{{.}}</script>
{{else}}<a class="card prilocked" href="/pri?back=%2Fdashboard"><div><strong>See your PRI over time</strong><span class="muted">PRI over time, service trends, the score per repository and service, and what it is made of. Free with a {{product}} cloud account.</span></div><span class="btn">Unlock PRI</span></a>{{end}}{{end}}
{{with .Contrib}}<h2>Contributions</h2>
<div class="tiles">
<a class="tile" href="/contributions#updated" title="{{routename "model-fix"}}: accepted, ready to send"><b>{{.Updated}}</b><span>rules updated</span></a>
<a class="tile" href="/contributions#discovered" title="{{routename "model-found"}}: accepted, ready to send"><b>{{.Discovered}}</b><span>new rules</span></a>
<a class="tile" href="/contributions" title="Rejected findings that can make their rule more precise"><b>{{.Rejected}}</b><span>rejected to review</span></a>
<a class="tile" href="/contributions" title="Proposed on GitHub"><b>{{.Proposed}}</b><span>on GitHub</span></a>
<a class="tile" href="/contributions"><b>{{.Saved}}</b><span>saved as files</span></a>
<a class="tile" href="/rules/catalog" title="Custom, corrected and proposed rules"><b>{{.Own}}</b><span>rules of your own</span></a>
</div>{{end}}
{{with .Flight}}{{template "flight" .}}{{end}}
<h2>Fix pull requests</h2>
{{with .PRs}}<div class="tiles">
<div class="tile"><b>{{.Opened}}</b><span>opened from Accept</span></div>
<div class="tile"><b>{{.Merged}}</b><span>merged after the repository's checks passed</span></div>
<div class="tile"><b>{{.Open}}</b><span>still open ({{.AutoMerge}} with auto-merge)</span></div>
<div class="tile"><b>{{.Closed}}</b><span>closed without merging</span></div>
<div class="tile"><b>{{if .MedianHoursToMerge}}{{printf "%.1f" .MedianHoursToMerge}} h{{else}}—{{end}}</b><span>median time to merge</span></div>
</div>
<div class="dash">
<div class="card table"><h3 style="font-size:14px;margin:0 0 8px">By fix source</h3><table><tr><th>Source</th><th class="num">Opened</th><th class="num">Merged</th><th class="num">Open</th><th class="num">Closed</th></tr>
{{range $src, $m := .BySource}}<tr><td>{{fixsource $src}}</td><td class="num">{{index $m "opened"}}</td><td class="num">{{index $m "merged"}}</td><td class="num">{{index $m "open"}}</td><td class="num">{{index $m "closed"}}</td></tr>{{else}}<tr><td colspan="5" class="muted">None yet.</td></tr>{{end}}</table>{{if $.GitHubOn}}<form method="post" action="/api/fix-prs/refresh" class="inline" style="margin-top:8px"><input type="hidden" name="format" value="html"><button class="secondary compact" type="submit">Check status on GitHub now</button></form>{{end}}</div>
<div class="card chart" id="c-prs"><h3>Fix pull requests per day</h3></div>
</div>{{end}}
{{with .Digest}}<div class="card" style="margin-bottom:12px"><strong>This week's agent digest.</strong> {{.Runs}} model run(s), {{.Confirmed}} confirmed, {{.Doubted}} doubted, {{.FixesDrafted}} fixes drafted, {{.NewPatterns}} new patterns, {{.Accepted}} accepted and {{.Rejected}} rejected. <a href="/agent">More</a></div>{{end}}
<div class="dash">
<div class="card chart" id="c-findings"><h3>Findings over time, by label</h3></div>
<div class="card chart" id="c-reactions"><h3>Accepted and rejected, per day</h3></div>
<div class="card chart" id="c-category"><h3>Open and fixed, by category</h3></div>
<div class="card chart" id="c-service"><h3>Open and fixed, by service</h3></div>
<div class="card chart" id="c-rule"><h3>Open and fixed, by rule</h3></div>
<div class="card chart" id="c-reasons"><h3>Why findings were rejected</h3></div>
<div class="card chart" id="c-kept"><h3>Fixes kept or reverted</h3></div>
<div class="card chart" id="c-ttf"><h3>Time to fix</h3></div>
<div class="card chart" id="c-route"><h3>How open findings were found</h3></div>
<div class="card chart" id="c-cases"><h3>What {{product}} Agent did</h3></div>
<div class="card chart" id="c-sources"><h3>Accepted fixes, by source</h3></div>
<div class="card chart" id="c-signals"><h3>Runtime signals firing</h3></div>
<div class="card chart" id="c-impact"><h3>Impact of applied fixes</h3></div>
<div class="card chart" id="c-model"><h3>Model requests per day</h3></div>
<div class="card chart" id="c-agent"><h3>Agent outcomes</h3></div>
<div class="card chart" id="c-index"><h3>Code indexes pulled</h3></div>
</div>
<script id="dash-data" type="application/json">{{.Dashboard}}</script>
</main></body></html>{{end}}
{{define "health"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Setup health</title>{{template "style"}}` + chartCSS + `</head><body{{with .Otel}}{{if not .RT.LastReceived}} data-autorefresh="15"{{end}}{{end}}><main class="wide">
{{template "nav" "health"}}<h1>Setup health</h1><div class="muted">What this engine checked about its own setup, and how to fix what is missing.</div>
<div class="card table" style="margin-top:12px"><table><tr><th>Check</th><th>Status</th><th>Detail</th><th>Fix</th></tr>
{{range .Checks}}<tr><td>{{.Name}}</td><td class="{{if eq .Status "ok"}}ok{{else}}bad{{end}}">{{if eq .Status "ok"}}✓ ok{{else if eq .Status "warn"}}! check{{else}}✗ missing{{end}}</td><td>{{.Detail}}</td><td>{{if ne .Status "ok"}}{{.Fix}}{{end}}</td></tr>{{end}}</table></div>
{{with .Otel}}{{$v := .}}{{with .RT}}{{$o := .OTLP}}<div class="card ghstatus panel" id="otel" style="margin-top:16px">
<div class="panel-head"><span class="picon"><svg viewBox="0 0 24 24"><path d="M3 12h4l3-8 4 16 3-8h4"/></svg></span><div><h2>Production: OpenTelemetry <span class="muted" style="font-weight:400">· runtime</span></h2><div class="muted">Runtime findings from your traces, metrics and logs, linked to the code that runs.</div></div>
{{if .LastReceived}}<span class="pill ok">Receiving</span>{{else}}<span class="pill wait">Waiting for data</span>{{end}}</div>
<div class="ghrow"><span class="ghstep {{if .LastReceived}}ok{{end}}">1</span><div>{{if .LastReceived}}<strong>Receiving data</strong>, last {{.LastReceived}}{{with $o}}: {{.Spans}} spans, {{.Points}} metric points, {{.Logs}} log records from {{.Services}} service{{if ne .Services 1}}s{{end}}{{end}}.{{else}}<strong>Waiting for data.</strong> See <a href="#otel-how">How to receive your data</a> below.{{end}}</div><a class="btn secondary" href="/runtime">Services</a></div>
<div class="ghrow"><span class="ghstep {{if .Indexes}}ok{{end}}">2</span><div>{{if .Indexes}}<strong>{{.Indexes}} code index{{if ne .Indexes 1}}es{{end}}</strong> loaded.{{else}}<strong>No code index yet.</strong> See step 2 below.{{end}}</div><a class="btn secondary" href="/indexes">Code indexes</a></div>
<div class="ghrow"><span class="ghstep">3</span><div>Listen address, ports and the index folder are in Settings (changes apply after <strong>Restart now</strong>).</div><a class="btn secondary" href="/settings">Settings</a></div>
</div>
{{with $o}}<div class="card panel" id="otel-how"><div class="panel-head"><span class="picon"><svg viewBox="0 0 24 24"><path d="M4 12h12M12 6l6 6-6 6M20 4v16"/></svg></span><div><h2>How to receive your data</h2><div class="muted">{{if eq $v.Where "docker"}}This engine runs in a Docker container (<span class="code">{{$v.Machine}}</span>).{{else if eq $v.Where "kubernetes"}}This engine runs in Kubernetes (pod <span class="code">{{$v.Machine}}</span>).{{else}}This engine runs on this computer.{{end}} Your current tools keep working as they are.</div></div></div>
<h3>1. Send OTLP to the engine</h3>
<div class="card table"><table><tr><th>Sending from</th><th>OTLP/gRPC</th><th>OTLP/HTTP</th></tr>
{{if $v.Where}}<tr><td>{{if eq $v.Where "kubernetes"}}Pods in the cluster{{else}}Containers on the engine's Docker network{{with $v.Network}} <span class="code">{{.}}</span>{{end}}{{end}}</td><td class="code">{{if .GRPCPort}}{{$v.OTLPHost}}:{{.GRPCPort}}{{else}}off{{end}}</td><td class="code">{{if .HTTPPort}}http://{{$v.OTLPHost}}:{{.HTTPPort}}{{else}}off{{end}}</td></tr>
<tr><td>Your computer, outside {{if eq $v.Where "kubernetes"}}the cluster{{else}}Docker{{end}}</td><td colspan="2">Not reachable unless the engine's ports are published ({{if eq $v.Where "kubernetes"}}a Service or <span class="code">kubectl port-forward</span>{{else}}<span class="code">-p {{.GRPCPort}}:{{.GRPCPort}} -p {{.HTTPPort}}:{{.HTTPPort}}</span>{{end}}).</td></tr>
{{else}}<tr><td>This computer</td><td class="code">{{if .GRPCPort}}127.0.0.1:{{.GRPCPort}}{{else}}off{{end}}</td><td class="code">{{if .HTTPPort}}http://127.0.0.1:{{.HTTPPort}}{{else}}off{{end}}</td></tr>
<tr><td>Other machines and containers</td>{{if $v.LocalOnly}}<td colspan="2">Not reachable: the engine listens on <span class="code">{{.Listen}}</span> only. Set <span class="code">run.listen</span> to <span class="code">0.0.0.0</span> in <a href="/settings">Settings</a> and restart.</td>{{else}}<td class="code">{{if .GRPCPort}}{{$v.OTLPHost}}:{{.GRPCPort}}{{else}}off{{end}}</td><td class="code">{{if .HTTPPort}}http://{{$v.OTLPHost}}:{{.HTTPPort}}{{else}}off{{end}}</td>{{end}}</tr>{{end}}
</table></div>
{{if and $v.Where (not $v.AddressSet)}}<div class="banner">Set <span class="code">run.otlp_address</span>{{if eq $v.Where "docker"}} and <span class="code">run.docker_network</span>{{end}} in <a href="/settings">Settings</a> so these addresses are exact.</div>{{end}}
{{if and (eq $v.Where "docker") $v.Network}}<p class="muted" style="margin-bottom:4px">A container on another network joins this one first:</p><pre class="diff"><span>docker network connect {{$v.Network}} &lt;your collector or app container&gt;</span></pre>{{end}}
{{if .TokenRequired}}<p class="muted">A token is required: send <span class="code">Authorization: Bearer &lt;ingest token&gt;</span> (the engine's <span class="code">--ingest-token-file</span>).</p>{{else}}<p class="muted">No token is required, so keep these ports private.</p>{{end}}
<p class="muted" style="margin-bottom:4px"><strong>Through your OpenTelemetry Collector</strong> (recommended): add this next to your existing exporters.</p>
<pre class="diff"><span>{{$v.Snippet}}</span></pre>
<p class="muted" style="margin-bottom:4px"><strong>Or straight from the app's OpenTelemetry SDK</strong> (no collector):</p>
<pre class="diff"><span>{{$v.SDKEnv}}</span></pre>
<h3>2. Name each service and its version</h3>
<p class="muted" style="margin-bottom:4px">In each app's environment. The engine matches <span class="code">service.name</span> and <span class="code">service.version</span> to a code index.</p>
<pre class="diff"><span>OTEL_SERVICE_NAME=&lt;your service name&gt;
OTEL_RESOURCE_ATTRIBUTES=service.version=$(git rev-parse HEAD),deployment.environment.name=&lt;dev|staging|prod&gt;</span></pre>
<h3>3. Link each service to its code</h3>
<p class="muted">A <strong>code index</strong> links a service to its code. Build it with the <span class="code">{{$v.Product}}</span> command line and put it in the index folder{{with $v.IndexDir}} (<span class="code">{{.}}</span>){{end}}. A service is linked when both match:</p>
<div class="card table"><table><tr><th>The app reports</th><th>The index records</th></tr>
<tr><td><span class="code">service.name</span></td><td><span class="code">--service</span> (repeat it for each service built from the same repository)</td></tr>
<tr><td><span class="code">service.version</span></td><td>the commit it was built from (full or short hash), or the <span class="code">--version</span> label, if you deploy as <span class="code">v1.4.2</span> and so on</td></tr></table></div>
<p class="muted" style="margin-bottom:4px">Example: the service <span class="code">payments</span> (it charges cards through Stripe) from the repository <span class="code">acme/payments-service</span>, deployed at commit <span class="code">3f9c2e1</span>:</p>
<pre class="diff"><span>{{$v.IndexExample}}</span></pre>
<p class="muted">Do this on every deploy, ideally in CI (see <a href="/indexes">Code indexes</a>).</p></div>{{end}}
{{end}}{{else}}<div class="card panel" id="otel" style="margin-top:16px"><div class="panel-head"><span class="picon"><svg viewBox="0 0 24 24"><path d="M3 12h4l3-8 4 16 3-8h4"/></svg></span><div><h2>Production: OpenTelemetry <span class="muted" style="font-weight:400">· runtime</span></h2><div class="muted">Runtime data needs the running engine (<span class="code">run</span>).</div></div><span class="pill">Not running</span></div></div>{{end}}
</main></body></html>{{end}}
{{define "indexes"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Indexes & storage</title>{{template "style"}}</head><body>
{{template "nav" "indexes"}}<main class="wide"><h1>Indexes & storage</h1><div class="muted">Code indexes describe your code at each commit; the engine never needs repository credentials. See docs/code-indexes.md.</div>
{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}{{with .Done}}<div class="banner good">{{.}}</div>{{end}}
{{with .V}}<div class="card" style="margin-top:12px"><dl><dt>Index folder</dt><dd class="code">{{.Dir}}</dd><dt>Pulled from</dt><dd class="code">{{or .Store "— (not configured: set --index-source or TOMOSU_INDEX_STORE)"}}</dd><dt>Last pull</dt><dd>{{or .LastPull "—"}}</dd></dl></div>
<h2>Loaded indexes</h2><div class="muted">Open one to see what it contains.</div>
<div class="card table"><table><tr><th>Repository</th><th>Commit</th><th>Version</th><th>Services</th><th>Languages</th><th class="num">Files</th><th class="num">Lines</th><th class="num">Sites</th><th class="num">Size</th><th>Age</th></tr>
{{range .Indexes}}<tr><td>{{.Repo}}</td><td class="code">{{short .Commit}}</td><td>{{.Version}}</td><td>{{.Services}}</td><td>{{.Languages}}</td><td class="num">{{.Files}}</td><td class="num">{{.Lines}}</td><td class="num">{{.Sites}}</td><td class="num">{{.Size}}</td><td>{{.Age}}</td></tr>
<tr><td colspan="10" style="padding-top:0">
{{with .Kinds}}<div class="kinds">{{range .}}<span class="tag" title="{{.N}} {{.Kind}} site(s) the checks can match">{{.Kind}} {{.N}}</span>{{end}}</div>{{end}}
<details class="idx"><summary class="muted">What is in <span class="code">{{.Path}}</span></summary>
<table class="inner"><tr><th>File</th><th>Language</th><th class="num">Lines</th><th class="num">Sites</th><th>Of which</th></tr>
{{range .Contents}}<tr><td class="code">{{.Path}}</td><td>{{.Language}}</td><td class="num">{{.Lines}}</td><td class="num">{{.Sites}}</td>
<td>{{range .Kinds}}<span class="tag">{{.Kind}} {{.N}}</span>{{end}}{{if .ParseErrors}}<span class="tag bad" title="part of this file could not be parsed, so some of it is not checked">{{.ParseErrors}} parse error(s)</span>{{end}}</td></tr>{{else}}<tr><td colspan="5" class="muted">No files in this index.</td></tr>{{end}}</table></details></td></tr>
{{else}}<tr><td colspan="10" class="muted">No index loaded yet.</td></tr>{{end}}</table></div>
{{with .Errors}}<h2>Unreadable</h2><div class="card">{{range .}}<div class="bad">{{.}}</div>{{end}}</div>{{end}}{{end}}
<h2>Indexed for a branch scan</h2>
<div class="muted">Only the findings are kept; the code is deleted after each scan.</div>
{{with .Running}}<div class="card table"><table><tr><th>Scanning now</th><th>Branch</th><th>Started</th></tr>
{{range .}}<tr><td>{{.Repo}}</td><td class="code">{{.Branch}}</td><td>{{stamp .At}}</td></tr>{{end}}</table></div>{{end}}
<div class="card table"><table><tr><th>Repository</th><th>Branch</th><th>Commit</th><th>Scanned</th><th>Languages</th><th class="num">Files</th><th class="num">Lines</th><th class="num">Findings</th></tr>
{{range .Scans}}<tr><td>{{.Repo}}</td><td class="code">{{.Branch}}</td><td class="code">{{short .Commit}}</td><td>{{stamp .At}}</td><td>{{range $i, $l := .Languages}}{{if $i}}, {{end}}{{$l}}{{end}}</td><td class="num">{{.Files}}</td><td class="num">{{if .Lines}}{{.Lines}}{{else}}—{{end}}</td><td class="num"><a href="/findings?repo={{.Repo}}&branch={{.Branch}}">{{.Critical}} · {{.High}} · {{.Low}}</a></td></tr>
<tr><td colspan="8" style="padding-top:0">{{if .Indexed}}<details class="idx"><summary class="muted">What was indexed ({{len .Indexed}} file{{if ne (len .Indexed) 1}}s{{end}})</summary>
<table class="inner"><tr><th>File</th><th>Language</th><th class="num">Lines</th><th class="num">Sites</th><th>Of which</th></tr>
{{range .Indexed}}<tr><td class="code">{{.Path}}</td><td>{{.Language}}</td><td class="num">{{.Lines}}</td><td class="num">{{.Sites}}</td><td>{{range $k, $n := .ByKind}}<span class="tag">{{$k}} {{$n}}</span>{{end}}{{if .ParseErrors}}<span class="tag bad">{{.ParseErrors}} parse error(s)</span>{{end}}</td></tr>{{end}}</table></details>{{else}}<span class="muted" style="font-size:12px">{{if eq .Files 0}}No files were indexed: nothing in a language the checks read.{{else}}Scanned before file details were kept; scan again to see them.{{end}}</span>{{end}}</td></tr>
{{else}}<tr><td colspan="8" class="muted">No branch scanned yet. <a href="/scan">Scan one on Pre-Merge</a>.</td></tr>{{end}}</table></div>
{{if .CanPurge}}<h2 id="purge">Delete stored data</h2>
<div class="muted">Stored data ages out on its own (runtime detail after 24 hours, aggregates after 7 days, agent memory after 30 days, the operations log after a year). Delete it sooner here. Count first; nothing is deleted until you type <b>delete</b>. Findings, decisions and code indexes are kept. Admins only; recorded in the audit log.</div>
<div class="card"><form method="post" action="/api/purge"><input type="hidden" name="format" value="html">
<label><input type="checkbox" name="runtime" value="1"> Runtime data: spans, per-minute aggregates, exception and log templates</label><br>
<label style="margin-left:22px">Only this service <input name="service" placeholder="every service" style="width:180px"></label><br>
<label><input type="checkbox" name="memory" value="1"> {{product}} Agent memory</label><br>
<label><input type="checkbox" name="events" value="1"> Operations log (dashboard charts and audit history)</label><br>
<label>Older than <select name="older"><option value="all">everything</option><option value="1d">1 day</option><option value="7d">7 days</option><option value="30d">30 days</option></select></label>
<div style="margin-top:10px;display:flex;gap:8px;align-items:center;flex-wrap:wrap"><button type="submit" name="action" value="count">Count</button>
<input name="confirm" placeholder="type delete" style="width:120px" autocomplete="off"><button type="submit" name="action" value="delete" class="secondary">Delete</button></div>
</form></div>{{end}}
</main></body></html>{{end}}`))

func fmtPct(f float64) string { return fmt.Sprintf("%.0f%%", f*100) }

// sevSeg is one part of the dashboard's severity bar.
type sevSeg struct {
	Key string
	N   int
}

// sevBar splits open findings by severity, most severe first, leaving out
// severities with none; nil when there are no open findings.
func sevBar(by map[string]int) []sevSeg {
	var out []sevSeg
	for _, k := range []string{"Critical", "High", "Low"} {
		if n := by[k]; n > 0 {
			out = append(out, sevSeg{strings.ToLower(k), n})
		}
	}
	return out
}

// fixSourceLabel names where a fix came from.
func fixSourceLabel(k string) string {
	switch k {
	case "template", "rule", "":
		return finding.RouteName[finding.RouteRuleFix]
	case "ai-drafted", "ai-draft", "model":
		return finding.RouteName[finding.RouteModelFix]
	case "guidance":
		return finding.RouteName[finding.RouteGuidance]
	}
	return k
}

// contribStats are the Dashboard's contribution cards.
type contribStats struct {
	Proposed, Saved, Own, Rejected, Updated, Discovered int
}

func (s *server) contribStats(r *http.Request) *contribStats {
	if s.cfg.Console == nil {
		return nil
	}
	st := &contribStats{Rejected: len(s.queue(r))}
	for _, c := range s.cfg.Console.Contributions() {
		switch {
		case strings.HasPrefix(c.Status, "pull request"):
			st.Proposed++
		case strings.HasPrefix(c.Status, "saved"):
			st.Saved++
		}
	}
	for _, rr := range s.cfg.Console.Rules() {
		if rr.Origin == "proposed" || rr.Origin == "custom" {
			st.Own++
		}
	}
	model := s.modelQueue(r)
	st.Updated, st.Discovered = len(byKind(model, "fix-template")), len(byKind(model, "candidate-rule"))
	return st
}
