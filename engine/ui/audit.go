// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// Audit reports: what was checked, when, what was found and how much of
// the code it touches, which agents ran and who decided what.

import (
	"fmt"
	"github.com/tomosuai/tomosu/engine/cloudclient"
	"html/template"
	"net/http"
	"time"

	"github.com/tomosuai/tomosu/engine/audit"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// AuditSource builds audit reports.
type AuditSource interface {
	Report(since, until time.Time) audit.Report
}

// cloudTransfers is what the engine sent to Tomosu cloud (*cloudclient.Link).
type cloudTransfers interface {
	Transfers(since time.Time) []cloudclient.Transfer
}

func (s *server) auditRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /audit", s.auditPage)
	mux.HandleFunc("GET /api/audit", s.apiAudit)
}

func (s *server) auditReport(r *http.Request) (audit.Report, string, error) {
	sinceArg := firstOr(r.URL.Query().Get("since"), "30d")
	now := time.Now()
	since, err := audit.ParseSince(sinceArg, now)
	if err != nil {
		return audit.Report{}, sinceArg, err
	}
	if s.cfg.Audit == nil {
		return audit.Build(audit.Input{Since: since, Until: now}), sinceArg, nil
	}
	return s.cfg.Audit.Report(since, now), sinceArg, nil
}

func (s *server) auditPage(w http.ResponseWriter, r *http.Request) {
	rep, since, err := s.auditReport(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	q := r.URL.Query()
	// The picker counts every repository, then the report is narrowed to
	// the chosen one: figures and tables move together, so no tile ever
	// shows a total for everything under one repository's name.
	picker := newRepoPicker("/audit", q.Get("repo"), "findings", rep.RepoCounts(), q)
	rep = rep.Only(q.Get("repo"))
	fp, ap := paginate(q, "fpage", len(rep.Files), 25), paginate(q, "apage", len(rep.Activity), 25)
	var cloud []cloudclient.Transfer
	if ct, ok := s.cfg.PRI.(cloudTransfers); ok && s.cfg.PRI != nil {
		cloud = ct.Transfers(rep.Since)
	}
	cp := paginate(q, "cpage", len(cloud), 10)
	sp, gp := paginate(q, "spage", len(rep.Scans), 10), paginate(q, "gpage", len(rep.AgentRuns), 10)
	_ = auditTmpl.ExecuteTemplate(w, "audit", map[string]any{"Product": brand.DisplayName, "Binary": brand.BinaryName, "R": rep, "Since": since,
		"RepoPicker": picker, "Repo": q.Get("repo"), "OriginRoute": originRouteTable(rep.Summary),
		"Files": pageOf(rep.Files, fp), "FP": fp, "Activity": pageOf(rep.Activity, ap), "AP": ap, "Scans": pageOf(rep.Scans, sp), "SP": sp, "Agents": pageOf(rep.AgentRuns, gp), "GP": gp,
		"Error": errString(err), "Tables": audit.Tables, "On": s.cfg.Audit != nil, "CloudCtx": s.cloudContext(), "PRIOf": s.priByRepo(rep),
		"Cloud": pageOf(cloud, cp), "CP": cp, "CloudLinked": s.cfg.PRI != nil && s.cfg.PRI.Status().SignedIn})
}

// priByRepo is each repository's PRI score and band, when there is one.
func (s *server) priByRepo(rep audit.Report) map[string]string {
	out := map[string]string{}
	v := s.priView()
	if v == nil || !v.signed {
		return out
	}
	for _, r := range rep.Repos {
		if c := newPriCard(v, r.Repo, "repository", ""); c.Score != nil {
			out[r.Repo] = fmt.Sprintf("%d %s", c.Score.PRI, c.Score.Band)
		}
	}
	return out
}

func (s *server) apiAudit(w http.ResponseWriter, r *http.Request) {
	rep, since, err := s.auditReport(r)
	rep = rep.Only(r.URL.Query().Get("repo"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	name := "audit-" + time.Now().Format("2006-01-02") + "-" + since
	switch r.URL.Query().Get("format") {
	case "csv":
		table := firstOr(r.URL.Query().Get("table"), "repos")
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+"-"+table+`.csv"`)
		if err := rep.CSV(w, table); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
	case "text":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		rep.Text(w)
	default:
		if r.URL.Query().Get("download") == "1" {
			w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.json"`)
		}
		writeJSON(w, http.StatusOK, rep)
	}
}

var auditTmpl = template.Must(template.Must(pageTmpl.Clone()).Funcs(template.FuncMap{
	"stamp": func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") },
	"stampp": func(t *time.Time) string {
		if t == nil {
			return "—"
		}
		return t.Local().Format("2006-01-02 15:04")
	},
	"rate": audit.Pct,
	"day":  func(t time.Time) string { return t.Local().Format("2006-01-02") },
}).Parse(`{{define "audit"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Product}} audit report</title>{{template "style"}}` + chartCSS + `</head><body><main class="wide">
{{template "nav" "audit"}}
<h1>Audit report</h1>
<div class="muted">What was checked, what was found, and who decided what. The <strong>reliability weakness rate</strong> is the share of checked files with an open finding.</div>
{{with .Error}}<div class="banner bad">{{.}}</div>{{end}}
<form class="filters" method="get"><label>Period<select name="since" data-autosubmit>{{range $p := list "7d" "30d" "90d" "365d"}}<option{{if eq $p $.Since}} selected{{end}}>{{$p}}</option>{{end}}</select></label></form>
{{with .R}}
<p class="muted">{{day .Since}} to {{day .Until}} · generated {{stamp .GeneratedAt}} ·
Download: <a href="/api/audit?since={{$.Since}}{{with $.Repo}}&repo={{.}}{{end}}&format=json&download=1">JSON</a> · <a href="/api/audit?since={{$.Since}}{{with $.Repo}}&repo={{.}}{{end}}&format=text">text</a> · CSV {{range $.Tables}}<a href="/api/audit?since={{$.Since}}{{with $.Repo}}&repo={{.}}{{end}}&format=csv&table={{.}}">{{.}}</a> {{end}}· same as <span class="code">{{$.Binary}} audit --since {{$.Since}}</span></p>
{{template "repopicker" $.RepoPicker}}
{{template "cloudstrip" $.CloudCtx}}
{{with .Summary}}<div class="tiles">
<div class="tile"><b>{{rate .FileWeaknessRate}}</b><span>files with open findings ({{.FilesWithFindings}} of {{.Files}})</span></div>
<div class="tile"><b>{{rate .FunctionWeaknessRate}}</b><span>functions with open findings ({{.FunctionsWithFindings}} of {{.Functions}})</span></div>
<div class="tile"><b>{{.OpenFindings}}</b><span>open findings in {{.Repos}} {{if eq .Repos 1}}repository{{else}}repositories{{end}}</span></div>
<div class="tile"><b>{{.Scans}}</b><span>scans</span></div>
{{range routes .ByRoute}}<div class="tile"><b>{{.N}}</b><span>{{.Name}}</span></div>{{end}}
<div class="tile"><b>{{.AgentRuns}}</b><span>agent runs ({{.ModelRequests}} model requests)</span></div>
<div class="tile"><b>{{.Accepted}} / {{.Rejected}}</b><span>accepted / rejected · {{.PRsOpened}} fix PRs, {{.PRsMerged}} merged</span></div>
</div>{{end}}
{{with $.OriginRoute}}<h2>Where findings came from, and how</h2>
<div class="muted">Pre-merge and runtime findings alike can come from a rule or from {{product}} Agent. This is both at once.</div>
<div class="card table"><table><tr><th>Origin</th>{{range .Names}}<th class="num">{{.}}</th>{{end}}<th class="num">Total</th></tr>
{{range .Rows}}<tr>{{range $i, $c := .}}{{if $i}}<td class="num">{{$c}}</td>{{else}}<td>{{$c}}</td>{{end}}{{end}}</tr>{{end}}
</table></div>{{end}}
{{with .Summary.Cases}}<h2>What {{product}} Agent did</h2>
<div class="card"><table>
<tr><th>Case 1 — a rule matched and its check has a fix</th><td>{{.Confirmed}} confirmed, {{.Doubted}} doubted, {{.FixUnsuitable}} judged an unsuitable fix (handed to case 2), {{.Reused}} verdicts reused from memory with no request</td></tr>
<tr><th>Cases 2 and 3 — {{product}} Agent drafts the fix</th><td>{{.Drafted}} draft(s) passed verification, {{.DraftsFailed}} refused; a finding whose drafts were all refused keeps written guidance</td></tr>
<tr><th>Case 3 — no rule matched</th><td>{{.NewPatterns}} pattern(s) found, {{.Shadow}} kept in shadow, {{.Ungrounded}} dropped as ungrounded</td></tr>
</table></div>{{end}}
<h2>Repositories</h2>
<div class="card table"><table><tr><th>Repository</th><th>Commit</th><th>Indexed</th><th>Last scan</th><th class="num">Files</th><th class="num">Weak files</th><th class="num">Functions</th><th class="num">Weak functions</th><th class="num">Open</th>{{if $.CloudCtx.Signed}}<th>PRI</th>{{end}}</tr>
{{range .Repos}}<tr><td>{{.Repo}}{{with .Services}}<div class="muted">{{range $i, $s := .}}{{if $i}}, {{end}}{{$s}}{{end}}</div>{{end}}</td><td class="code">{{printf "%.12s" .Commit}}</td><td>{{stampp .IndexedAt}}</td><td>{{stampp .LastScan}}</td><td class="num">{{.Files}}</td><td class="num">{{.FilesWithFindings}} ({{rate .FileWeaknessRate}})</td><td class="num">{{.Functions}}</td><td class="num">{{.FunctionsWithFindings}} ({{rate .FunctionWeaknessRate}})</td><td class="num">{{.OpenFindings}}</td>{{if $.CloudCtx.Signed}}<td>{{with index $.PRIOf .Repo}}{{.}}{{else}}<span class="muted">unavailable</span>{{end}}</td>{{end}}</tr>
{{else}}<tr><td colspan="9" class="muted">No repositories yet: load a code index or run a scan.</td></tr>{{end}}</table></div>
<h2>Files with open findings</h2>
<div class="card table"><table><tr><th>Repository</th><th>File</th><th class="num">Findings</th><th>Functions</th><th>Checks</th></tr>
{{range $.Files}}<tr><td>{{.Repo}}</td><td class="code">{{.File}}</td><td class="num">{{.Findings}}</td><td class="code">{{range $j, $s := .Functions}}{{if $j}}, {{end}}{{$s}}{{end}}</td><td class="code">{{if gt (len .Checks) 1}}<details class="cellmore"><summary>{{len .Checks}} checks</summary>{{range .Checks}}<div>{{.}}</div>{{end}}</details>{{else}}{{range .Checks}}{{.}}{{end}}{{end}}</td></tr>
{{else}}<tr><td colspan="5" class="muted">None.</td></tr>{{end}}</table></div>{{template "pager" $.FP}}
<div class="grid2">
<div><h2>Scans</h2><div class="card table"><table><tr><th>When</th><th>By</th><th>Repository</th><th class="num">Findings</th></tr>
{{range $.Scans}}<tr><td style="white-space:nowrap">{{stamp .At}}</td><td>{{.Source}}</td><td>{{.Repo}}</td><td class="num">{{.Findings}}</td></tr>{{else}}<tr><td colspan="4" class="muted">None in this period.</td></tr>{{end}}</table></div>{{template "pager" $.SP}}</div>
<div><h2>Agents that ran</h2><div class="card table"><table><tr><th>When</th><th>Mode</th><th>Repository</th><th>Result</th></tr>
{{range $.Agents}}<tr><td style="white-space:nowrap">{{stamp .At}}</td><td>{{.Mode}}{{with .Provider}}<div class="muted">{{.}}</div>{{end}}</td><td>{{.Repo}}</td><td>{{.Requests}} requests · case 1: {{.Confirmed}} confirmed, {{.Doubted}} doubted{{if .Reused}}, {{.Reused}} reused{{end}} · cases 2–3: {{.Drafted}} drafted, {{.DraftsFailed}} refused · case 3: {{.NewPatterns}} new{{if .Shadow}}, {{.Shadow}} in shadow{{end}}{{if .Ungrounded}}, {{.Ungrounded}} ungrounded{{end}}{{with .Stopped}} · stopped: {{.}}{{end}}</td></tr>{{else}}<tr><td colspan="4" class="muted">No model-assist runs in this period.</td></tr>{{end}}</table></div>{{template "pager" $.GP}}</div>
</div>
<h2>Decisions and changes</h2>
<div class="card table"><table><tr><th>When</th><th>What</th><th>Who</th><th>Detail</th></tr>
{{range $.Activity}}<tr><td style="white-space:nowrap">{{stamp .At}}</td><td>{{.Kind}}</td><td>{{.Actor}}</td><td>{{.Repo}}{{if .Repo}} · {{end}}{{.What}}</td></tr>{{else}}<tr><td colspan="4" class="muted">None in this period.</td></tr>{{end}}</table></div>{{template "pager" $.AP}}
<h2 id="cloud">Sent to {{product}} cloud</h2>
<div class="muted">What this engine sent to {{product}} cloud, at a high level. Never code, names, paths or secrets.</div>
<div class="card table"><table><tr><th>When</th><th>What</th><th>By</th><th>Detail</th></tr>
{{range $.Cloud}}<tr><td style="white-space:nowrap">{{stamp .At}}</td><td>{{.What}}</td><td>{{or .By "the engine"}}</td><td>{{.Detail}}</td></tr>{{else}}<tr><td colspan="4" class="muted">Nothing sent in this period.{{if not $.CloudLinked}} This engine is not signed in to {{product}} cloud.{{end}}</td></tr>{{end}}</table></div>{{template "pager" $.CP}}
{{end}}
</main></body></html>{{end}}`))

// originRouteTable is the origin-and-route cross for the page, or nil when
// there is nothing to show.
func originRouteTable(s audit.Summary) any {
	cols, names, rows := s.OriginRouteRows()
	if len(cols) == 0 || len(rows) == 0 {
		return nil
	}
	return map[string]any{"Names": names, "Rows": rows}
}
