// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// The agent page: model assist's recent work and the weekly digest.
// Read-only; it never calls a model.

import (
	"html/template"
	"net/http"
	"net/url"
	"time"

	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// agentRecent is how many entries the page reads at most. A busy week of
// model assist is thousands of entries; the page shows them a screen at a
// time rather than one long wall or an arbitrary first 30.
const agentRecent = 2000

func (s *server) agentData(q url.Values) map[string]any {
	data := map[string]any{"Product": brand.DisplayName, "Binary": brand.BinaryName, "On": s.cfg.Agent != nil, "CloudCtx": s.cloudContext()}
	if s.cfg.Agent != nil {
		recent := s.cfg.Agent.Recent(agentRecent)
		pg := paginate(q, "page", len(recent), 25)
		data["Recent"], data["Pager"] = pageOf(recent, pg), pg
		data["Digest"] = s.cfg.Agent.Digest(time.Now().AddDate(0, 0, -7))
	}
	return data
}

func (s *server) agentPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = agentTmpl.ExecuteTemplate(w, "agent", s.agentData(r.URL.Query()))
}

func (s *server) apiAgent(w http.ResponseWriter, r *http.Request) {
	data := s.agentData(r.URL.Query())
	delete(data, "Product")
	delete(data, "Binary")
	delete(data, "Pager")
	writeJSON(w, http.StatusOK, data)
}

var agentTmpl = template.Must(template.Must(pageTmpl.Clone()).Funcs(template.FuncMap{
	"stamp": func(t time.Time) string { return t.Format("2006-01-02 15:04") },
	"isrun": func(e agentmem.Entry) bool { return e.Kind == agentmem.KindRun },
}).Parse(`{{define "agent"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Product}} agent</title>{{template "style"}}</head><body><main style="max-width:1100px">
{{template "nav" "agent"}}
<h1>Agent</h1>
{{template "cloudstrip" .CloudCtx}}
{{if .CloudCtx.ProActive}}<p class="muted">{{product}} Agent checks and drafts fixes for findings from community rules. Findings from Pro rules keep their own fix or guidance and are not sent to your model, so how a Pro rule detects never leaves this engine.</p>{{end}}
{{if not .On}}<div class="banner">{{product}} Agent is off. Turn it on in <a href="/settings">Settings</a> with your own model.</div>
{{else}}{{with .Digest}}<h2>This week</h2>
<div class="weekgrid">
<section class="wkcard"><h3>Runs</h3><b>{{.Runs}}</b><p>{{.Requests}} request{{if ne .Requests 1}}s{{end}}, about {{.Tokens}} tokens{{with .Provider}}<br><span class="muted">{{.}}</span>{{end}}</p></section>
<section class="wkcard"><h3>Rule findings checked</h3><b>{{.Confirmed}}</b><p>confirmed · {{.Doubted}} doubted · {{.FixUnsuitable}} with a fix that may not suit{{if .Reused}} · {{.Reused}} reused from memory{{end}}</p><span class="wkcase">A rule matched and has a fix</span></section>
<section class="wkcard"><h3>Fixes drafted</h3><b>{{.FixesDrafted}}</b><p>passed checks · {{.DraftsFailed}} failed · {{.AIDraftsTaken}} of {{.AIDraftsShown}} accepted</p><span class="wkcase">A rule matched, no fix in the rule</span></section>
<section class="wkcard"><h3>New patterns</h3><b>{{.NewPatterns}}</b><p>{{.Shadow}} in shadow · {{.Ungrounded}} dropped as ungrounded</p><span class="wkcase">No rule matched</span></section>
<section class="wkcard"><h3>Your decisions</h3><b>{{.Accepted}}</b><p>accepted · {{.Rejected}} rejected{{if $.CloudCtx.Signed}}<br><span class="muted">each counts in the PRI as soon as it is made</span>{{end}}</p></section>
{{with .ProposeReady}}<section class="wkcard hi"><h3>Ready to become rules</h3><b>{{len .}}</b><p>patterns accepted often enough: <span class="code">rules propose</span></p></section>{{end}}
</div>{{end}}
<h2>Recent agent work</h2>
<table><tr><th>When</th><th>What</th><th>Finding</th><th>Result</th></tr>
{{range .Recent}}<tr><td>{{stamp .At}}</td>{{if isrun .}}<td colspan="2">{{.Mode}} run{{with .Repo}} · {{.}}{{end}}</td><td>{{with .Run}}{{.Confirmed}} confirmed, {{.Doubted}} doubted, {{.FixesDrafted}} drafted, {{.NewPatterns}} new, {{.Requests}} requests{{with .Stopped}} · stopped: {{.}}{{end}}{{end}}</td>
{{else}}<td>{{.Kind}}{{if .Shadow}} (shadow){{end}}</td><td><a href="/findings/{{.FindingID}}">{{.FindingID}}</a> {{.CheckID}}{{with .Title}} · {{.}}{{end}}<div class="muted">{{.File}}:{{.Line}}</div></td><td>{{with .Verdict}}{{.}}{{end}}{{if .DraftOK}} · {{.FixSource}} verified{{end}}</td>{{end}}</tr>
{{else}}<tr><td colspan="4" class="muted">Nothing yet.</td></tr>{{end}}</table>
{{with .Pager}}{{template "pager" .}}{{end}}
{{end}}
</main></body></html>{{end}}`))
