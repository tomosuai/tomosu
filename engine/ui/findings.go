// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// The runtime Findings page and its JSON endpoint.

import (
	"net/http"
	"strconv"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// findingsPage renders the runtime findings, filtered by status (active by
// default, resolved or all). It is not found when the runtime is not running.
func (s *server) findingsPage(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Runtime == nil {
		http.NotFound(w, r)
		return
	}
	status := r.URL.Query().Get("status")
	if status == "" {
		status = "active"
	}
	if status == "all" {
		status = ""
	}
	fs, err := s.cfg.Runtime.Findings(status, 0)
	data := map[string]any{"Product": brand.DisplayName, "Findings": fs, "Status": s.cfg.Runtime.Status(), "Error": errString(err),
		"Filter": firstOr(r.URL.Query().Get("status"), "active")}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.ExecuteTemplate(w, "findings", data)
}

// firstOr returns s, or d when s is empty.
func firstOr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// runtimeFindings serves the runtime findings as JSON, optionally filtered by
// status and service id.
func (s *server) runtimeFindings(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Runtime == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "runtime is not running"})
		return
	}
	svc, _ := strconv.ParseInt(r.URL.Query().Get("service"), 10, 64)
	fs, err := s.cfg.Runtime.Findings(r.URL.Query().Get("status"), svc)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"findings": fs})
}

// ev0 returns a finding's first piece of evidence, or an empty one when it has
// none.
func ev0(f finding.Finding) finding.Evidence {
	if len(f.Evidence) == 0 {
		return finding.Evidence{}
	}
	return f.Evidence[0]
}

var findingsHTML = `{{define "findingcard"}}{{$e := ev0 .}}<div class="card" style="margin-bottom:12px">
<div class="chips" style="margin-top:0"><span class="chip"><strong>{{.Origin.Label}}</strong></span>
<span class="chip {{if eq $e.Status "active"}}warn{{end}}">{{$e.Status}}{{if eq $e.Status "active"}} since {{when $e.FirstSeen}}{{else}} · last seen {{when $e.LastSeen}}{{end}}</span>
<span class="chip">weight {{printf "%.2f" .Weight}}</span><span class="chip code">{{.CheckID}}</span></div>
<h3 style="margin:6px 0 2px;font-size:15px">{{$e.Summary}}</h3>
<div class="muted">{{$e.Service}}{{if $e.Version}} · version {{$e.Version}}{{end}} · {{$e.Window}}</div>
<dl style="margin-top:10px">
<dt>Code</dt><dd>{{if .Location.File}}<span class="code">{{.Location.File}}:{{.Location.StartLine}}</span> <strong>{{.Location.Symbol}}</strong>
<div class="conf">{{$e.LinkMethod}} · confidence {{pct $e.Confidence}} · {{$e.LinkDetail}}</div>{{else}}<span class="conf">{{$e.LinkDetail}}</span>{{end}}</dd>
<dt>Why it matters</dt><dd>{{.Reasoning.WhyItMatters}}</dd>
{{with .Reasoning.WhyThisFix}}<dt>What to do</dt><dd>{{.}}</dd>{{end}}
<dt>Evidence</dt><dd><span class="code">{{range $i, $r := stats $e.Stats}}{{if $i}} · {{end}}{{index $r 0}} <strong>{{index $r 1}}</strong>{{end}}</span></dd>
</dl></div>{{end}}
{{define "findings"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="refresh" content="30"><title>{{.Product}} findings</title>{{template "style"}}</head><body><main style="max-width:1100px">
{{template "nav" "findings"}}
<h1>Findings</h1>
<div class="muted">Runtime signals from your rules matrix that fired on live data, traced to code. Refreshes every 30 seconds.</div>
{{template "statusbar" .Status}}
<nav style="margin:8px 0 12px"><a href="/findings?status=active" {{if eq .Filter "active"}}class="on"{{end}}>Active</a>
<a href="/findings?status=resolved" {{if eq .Filter "resolved"}}class="on"{{end}}>Resolved</a>
<a href="/findings?status=all" {{if eq .Filter "all"}}class="on"{{end}}>All</a></nav>
{{with .Error}}<div class="banner bad">{{.}}</div>{{end}}
{{range .Findings}}{{template "findingcard" .}}{{else}}<div class="card"><span class="muted">No findings here. Signals are evaluated every minute over the last 5 minutes; a fresh engine needs a few minutes of traffic.</span></div>{{end}}
</main></body></html>{{end}}`
