// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// One earlier scan of a branch, read-only. The Findings page shows the newest
// scan of each branch (its findings carry the Accept and Reject state), so an
// older row on Pre-Merge had nowhere of its own for View to go and sent you to
// its PDF report, the same place Report goes. This page is that place: what
// the scan found, as a list, with no actions, since a newer scan has replaced
// its findings. Report is still the PDF.

import (
	"html/template"
	"net/http"
	"net/url"
	"sort"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

func (s *server) scanView(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Branches == nil {
		http.Error(w, "branch scans need the running engine", http.StatusNotFound)
		return
	}
	id := r.URL.Query().Get("id")
	var sc *ghscan.Scan
	latest := true
	seen := map[string]bool{}
	for _, x := range s.cfg.Branches.Scans() { // newest first
		isLatest := !seen[x.Key()]
		seen[x.Key()] = true
		if id != "" && x.ID == id {
			x := x
			sc, latest = &x, isLatest
			break
		}
	}
	if sc != nil {
		s.reachRepo(r, sc.Repo)
	}
	if sc == nil || !s.canReadScan(r.Context(), sc) {
		http.Error(w, "No such scan. It may have been removed; see Pre-Merge.", http.StatusNotFound)
		return
	}
	findingsURL := "/findings?" + url.Values{"repo": {sc.Repo}, "branch": {sc.Branch}}.Encode()
	if latest {
		// The newest scan of a branch is what the Findings page shows, with its actions.
		http.Redirect(w, r, findingsURL, http.StatusSeeOther)
		return
	}

	names := map[string]string{}
	if s.cfg.Recs != nil {
		for id, c := range s.cfg.Recs.Checks() {
			names[id] = c.Name
		}
	}
	type row struct {
		Severity, Name, File, Symbol, Risk string
		Line                               int
		rank                               int
	}
	rank := map[string]int{finding.SeverityCritical: 0, finding.SeverityHigh: 1}
	var rows []row
	for _, f := range sc.Findings {
		sev := finding.SeverityOf(f)
		name := firstOr(f.Title, names[f.CheckID])
		rk, ok := rank[sev]
		if !ok {
			rk = 2
		}
		rows = append(rows, row{Severity: sev, Name: firstOr(name, finding.FallbackName(f)), File: f.Location.File, Line: f.Location.StartLine,
			Symbol: f.Location.Symbol, Risk: trim(f.Risk, 220), rank: rk})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].rank != rows[j].rank {
			return rows[i].rank < rows[j].rank
		}
		if rows[i].File != rows[j].File {
			return rows[i].File < rows[j].File
		}
		return rows[i].Line < rows[j].Line
	})
	pg := paginate(r.URL.Query(), "page", len(rows), 50)
	data := map[string]any{"Product": brand.DisplayName, "S": sc, "Rows": pageOf(rows, pg), "Pager": pg, "Total": len(rows), "FindingsURL": findingsURL}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = scanTmpl.ExecuteTemplate(w, "scanview", data)
}

var _ = template.Must(scanTmpl.Parse(`{{define "scanview"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Earlier scan · {{.Product}}</title>{{template "style"}}</head><body><main class="wide">
{{template "nav" "scan"}}
<p><a href="/scan">← Back to Pre-Merge</a></p>
<div class="pagehead"><div><h1>{{.S.Repo}} <span class="muted">at {{.S.Branch}}</span></h1>
<div class="sub">Scanned {{stamp .S.At}}{{with .S.Commit}} · commit <span class="code">{{printf "%.7s" .}}</span>{{end}} · {{.S.Files}} file{{if ne .S.Files 1}}s{{end}} · {{.Total}} finding{{if ne .Total 1}}s{{end}}</div></div>
<a class="rbtn" href="/scan/report?id={{.S.ID}}" target="_blank" rel="noopener" title="Open the PDF report of this scan">Report</a></div>
<div class="banner">This is an earlier scan of this branch, shown read-only. A newer scan holds the current findings, with their fixes, on the <a href="{{.FindingsURL}}">Findings page</a>.</div>
<div class="card table">{{if .Rows}}<table class="mt"><tr><th>Severity</th><th>Check</th><th>Where</th><th>Risk</th></tr>
{{range .Rows}}<tr><td><span class="sev {{lower .Severity}}">{{.Severity}}</span></td><td>{{.Name}}</td><td><span class="code">{{base .File}}:{{.Line}}</span>{{with .Symbol}} <strong>{{.}}</strong>{{end}}</td><td class="muted">{{.Risk}}</td></tr>{{end}}</table>
{{else}}<span class="muted">This scan found nothing.</span>{{end}}</div>
{{template "pager" .Pager}}
</main></body></html>{{end}}`))
