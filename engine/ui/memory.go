package ui

// The Agent memory page: what model assist remembers on this machine, why,
// and how much (CLAUDE.md §6.4d). Nothing here leaves the machine.

import (
	"html/template"
	"net/http"
	"strconv"
	"time"

	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// MemoryStore is model assist's local memory.
type MemoryStore interface {
	Stats() agentmem.Stats
	// Entries returns the newest n entries of a kind ("" for all).
	Entries(kind string, n int) []agentmem.Entry
	Reset() error
}

func (s *server) memoryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /memory", s.memoryPage)
	mux.HandleFunc("GET /api/memory", s.apiMemory)
	mux.HandleFunc("POST /api/memory/reset", s.resetMemory)
}

func (s *server) memoryData(r *http.Request) map[string]any {
	kind := r.URL.Query().Get("kind")
	n, _ := strconv.Atoi(r.URL.Query().Get("n"))
	if n <= 0 || n > 5000 {
		n = 5000
	}
	data := map[string]any{"Product": brand.DisplayName, "Binary": brand.BinaryName, "On": s.cfg.Agent != nil, "Explained": agentmem.Explained,
		"Kind": kind, "Done": r.URL.Query().Get("done"), "Problem": r.URL.Query().Get("problem")}
	if s.cfg.Memory != nil {
		data["Stats"] = s.cfg.Memory.Stats()
		es := s.cfg.Memory.Entries(kind, n)
		pg := paginate(r.URL.Query(), "page", len(es), 25)
		data["Entries"], data["Pager"] = pageOf(es, pg), pg
	}
	return data
}

func (s *server) memoryPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = memoryTmpl.ExecuteTemplate(w, "memory", s.memoryData(r))
}

func (s *server) apiMemory(w http.ResponseWriter, r *http.Request) {
	d := s.memoryData(r)
	for _, k := range []string{"Product", "Binary", "Done", "Problem", "Pager"} {
		delete(d, k)
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *server) resetMemory(w http.ResponseWriter, r *http.Request) {
	actor, msg, ok := s.allow(r, scopeAdmin, "")
	if !ok {
		redirectOr(w, r, "/memory", http.StatusUnauthorized, msg, nil)
		return
	}
	if r.FormValue("confirm") != "reset" {
		redirectOr(w, r, "/memory", http.StatusBadRequest, "type reset to confirm", nil)
		return
	}
	if s.cfg.Memory == nil {
		redirectOr(w, r, "/memory", http.StatusNotFound, "no memory here", nil)
		return
	}
	if err := s.cfg.Memory.Reset(); err != nil {
		redirectOr(w, r, "/memory", http.StatusInternalServerError, err.Error(), nil)
		return
	}
	s.event("memory", actor, "agent memory reset")
	redirectOr(w, r, "/memory", http.StatusOK, "Agent memory deleted. "+brand.DisplayName+" Agent starts again from nothing.", nil)
}

func kb(n int64) string {
	switch {
	case n >= 1<<20:
		return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MB"
	case n >= 1<<10:
		return strconv.FormatFloat(float64(n)/(1<<10), 'f', 1, 64) + " KB"
	}
	return strconv.FormatInt(n, 10) + " bytes"
}

func barPct(v int, cs []agentmem.Count) int {
	m := 0
	for _, c := range cs {
		m = max(m, c.Count)
	}
	if m == 0 {
		return 0
	}
	return v * 100 / m
}

var memoryTmpl = template.Must(template.Must(pageTmpl.Clone()).Funcs(template.FuncMap{
	"stamp": func(t time.Time) string { return t.Format("2006-01-02 15:04") },
	"kb":    kb,
	"bar":   barPct,
}).Parse(`{{define "memory"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Product}} agent memory</title>{{template "style"}}<style>.bars td.b{width:60%}.bars i{display:block;height:10px;border-radius:4px;background:var(--accent);min-width:2px}</style></head><body><main class="wide">
{{template "nav" "memory"}}
<h1>Agent memory</h1>
<div class="muted">What {{product}} Agent remembers on this machine, and why. It stays in the engine's data folder and is never sent anywhere; only the anonymized learning signals you can see with <span class="code">{{.Binary}} signals show</span> leave it.</div>
{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}{{with .Done}}<div class="banner good">{{.}}</div>{{end}}
{{if not .On}}<div class="banner">{{product}} Agent is off, so nothing new is being remembered. What was kept before is shown below until it expires.</div>{{end}}
<h2>What it stores, and why</h2>
<div class="card table"><table><tr><th>Kind</th><th>What</th><th>Why</th></tr>
{{range .Explained}}<tr><td class="code">{{.Kind}}</td><td>{{.What}}</td><td>{{.Why}}</td></tr>{{end}}
<tr><td class="code">reactions</td><td>Your Accept and Reject decisions and reasons (kept with the findings, not in this file).</td><td>Used to rank findings and, with {{product}} Agent on, shown to it as examples of what your team accepts.</td></tr></table></div>
{{with .Stats}}
<h2>How much</h2>
<div class="tiles">
<div class="tile"><b>{{.Entries}}</b><span>entries</span></div>
<div class="tile"><b>{{kb .SizeBytes}}</b><span>on disk</span></div>
<div class="tile"><b>{{.Days}} days</b><span>kept, then deleted</span></div>
<div class="tile"><b>{{with .Oldest}}{{stamp .}}{{else}}—{{end}}</b><span>oldest entry</span></div>
<div class="tile"><b>{{.Runs}}</b><span>model runs ({{.Requests}} requests, ~{{.Tokens}} tokens)</span></div>
<div class="tile"><b>{{.Suggestions.Patterns}}</b><span>suggested patterns ({{.Suggestions.Shadow}} in shadow)</span></div>
</div>
<div class="grid2">
<div class="card table"><h3 style="font-size:14px;margin:0 0 8px">By kind</h3><table>{{range $k, $v := .ByKind}}<tr><td class="code">{{$k}}</td><td class="num">{{$v}}</td></tr>{{else}}<tr><td class="muted">Empty.</td></tr>{{end}}</table></div>
<div class="card table"><h3 style="font-size:14px;margin:0 0 8px">Verdicts on rule findings</h3><table>{{range $k, $v := .Verdicts}}<tr><td>{{$k}}</td><td class="num">{{$v}}</td></tr>{{else}}<tr><td class="muted">None yet.</td></tr>{{end}}</table></div>
<div class="card table"><h3 style="font-size:14px;margin:0 0 8px">Fixes drafted, by source</h3><table>{{range $k, $v := .FixSources}}<tr><td>{{$k}}</td><td class="num">{{$v}}</td></tr>{{else}}<tr><td class="muted">None yet.</td></tr>{{end}}<tr><td>passed verification</td><td class="num">{{.DraftsOK}}</td></tr></table></div>
<div class="card table"><h3 style="font-size:14px;margin:0 0 8px">Checks remembered most</h3><table class="bars">{{$t := .TopChecks}}{{range .TopChecks}}<tr><td class="code">{{.Name}}</td><td class="num">{{.Count}}</td><td class="b"><i style="width:{{bar .Count $t}}%"></i></td></tr>{{else}}<tr><td class="muted">None yet.</td></tr>{{end}}</table></div>
<div class="card table"><h3 style="font-size:14px;margin:0 0 8px">Entries per day, last 30 days</h3><table class="bars">{{$d := .PerDay}}{{range .PerDay}}{{if .Count}}<tr><td style="white-space:nowrap">{{.Name}}</td><td class="num">{{.Count}}</td><td class="b"><i style="width:{{bar .Count $d}}%"></i></td></tr>{{end}}{{end}}</table></div>
<div class="card table"><h3 style="font-size:14px;margin:0 0 8px">Repositories</h3><table>{{range .Repos}}<tr><td>{{.Name}}</td><td class="num">{{.Count}}</td></tr>{{else}}<tr><td class="muted">None yet.</td></tr>{{end}}</table></div>
</div>
<p class="muted">Stored in <span class="code">{{.Path}}</span>.</p>
{{end}}
<h2>Entries</h2>
<nav class="tabs"><a href="/memory" {{if eq .Kind ""}}class="on"{{end}}>All</a>{{range .Explained}}<a href="/memory?kind={{.Kind}}" {{if eq $.Kind .Kind}}class="on"{{end}}>{{.Kind}}</a>{{end}}</nav>
<div class="card table"><table><tr><th>When</th><th>Kind</th><th>About</th><th>Kept</th></tr>
{{range .Entries}}<tr><td style="white-space:nowrap">{{stamp .At}}</td><td class="code">{{.Kind}}</td><td>{{with .FindingID}}<a href="/findings/{{.}}">{{.}}</a> {{end}}{{.CheckID}}{{with .Title}} · {{.}}{{end}}{{with .File}}<div class="muted">{{.}}{{with $.Kind}}{{end}}</div>{{end}}{{with .Run}}{{.Provider}}: {{.Requests}} requests{{end}}</td><td>{{with .Verdict}}verdict: {{.}}{{end}}{{with .Reason}}<div class="muted">{{.}}</div>{{end}}{{if .DraftOK}}<div>{{.FixSource}} draft verified</div>{{end}}{{if .Shadow}}<div>in shadow</div>{{end}}</td></tr>
{{else}}<tr><td colspan="4" class="muted">Nothing remembered.</td></tr>{{end}}</table></div>
{{with .Pager}}{{template "pager" .}}{{end}}
<h2>Delete it</h2>
<div class="card"><form method="post" action="/api/memory/reset"><input type="hidden" name="format" value="html">
<div>Deletes everything above. {{product}} Agent then starts from nothing; your Accept and Reject decisions are not affected. Same as <span class="code">{{.Binary}} memory reset</span>.</div>
<label>Type <strong>reset</strong> to confirm<input type="text" name="confirm" autocomplete="off" required></label>

<button class="secondary" type="submit">Delete agent memory</button></form></div>
</main></body></html>{{end}}`))
