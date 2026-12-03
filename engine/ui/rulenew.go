// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// The rule builder page: make a rule from a few answers, see the YAML it
// becomes, test it on its examples and on your code, and save it.

import (
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/rulegen"
)

func (s *server) ruleNewRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /rules/new", s.ruleNewPage)
	mux.HandleFunc("POST /rules/new", s.ruleNewPost)
}

type catOption struct{ ID, Label string }

func (s *server) categoryOptions() []catOption {
	var out []catOption
	if s.cfg.Names != nil {
		cats, _ := s.cfg.Names()
		for id, n := range cats {
			out = append(out, catOption{id, id + " · " + n})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func specFrom(r *http.Request) rulegen.Spec {
	v := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	return rulegen.Spec{ID: v("id"), Name: v("name"), Category: v("category"), Severity: firstOr(v("severity"), "High"), Pattern: firstOr(v("pattern"), rulegen.MissingArg),
		Calls: v("calls"), Arg: v("arg"), ArgValue: v("arg_value"), Target: v("target"), Condition: r.FormValue("condition"),
		Risk: v("risk"), Prevents: v("prevents"), Fix: v("fix"), Bad: strings.ReplaceAll(r.FormValue("bad"), "\r\n", "\n"), Good: strings.ReplaceAll(r.FormValue("good"), "\r\n", "\n")}
}

func (s *server) renderRuleNew(w http.ResponseWriter, spec rulegen.Spec, d *RuleDraft, problem string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = ruleNewTmpl.ExecuteTemplate(w, "rulenew", map[string]any{"S": spec, "Draft": d, "Problem": problem, "Cats": s.categoryOptions(),
		"Patterns": rulegen.Patterns, "Severities": rulegen.Severities})
}

func (s *server) ruleNewPage(w http.ResponseWriter, r *http.Request) {
	if s.consoleOff(w, "rules", "New rule") {
		return
	}
	spec := rulegen.Spec{Severity: "High", Pattern: rulegen.MissingArg, Category: r.URL.Query().Get("category")}
	s.renderRuleNew(w, spec, nil, r.URL.Query().Get("problem"))
}

func (s *server) ruleNewPost(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Console == nil {
		http.NotFound(w, r)
		return
	}
	spec := specFrom(r)
	actor, msg, ok := s.allow(r, scopeWrite, "")
	if !ok {
		s.renderRuleNew(w, spec, nil, msg)
		return
	}
	if p := spec.Check(); len(p) > 0 {
		s.renderRuleNew(w, spec, nil, "Almost there: "+strings.Join(p, "; ")+".")
		return
	}
	if r.FormValue("action") == "save" {
		id, err := s.cfg.Console.CreateRule(spec, actor)
		if err != nil {
			d, _ := s.cfg.Console.PreviewRule(spec)
			s.renderRuleNew(w, spec, d, err.Error())
			return
		}
		http.Redirect(w, r, "/rules/catalog/"+url.PathEscape(id)+"?done="+url.QueryEscape("Rule created. Set it to active below to start using it."), http.StatusSeeOther)
		return
	}
	d, err := s.cfg.Console.PreviewRule(spec)
	s.renderRuleNew(w, spec, d, errString(err))
}

var ruleNewTmpl = template.Must(template.Must(pagesTmpl.Clone()).Parse(`{{define "rulenew"}}` + head + `<title>New rule</title>{{template "style"}}</head><body><main class="wide">
{{template "nav" "rules"}}<p><a href="/rules/catalog">← Rules</a></p>
<div class="pagehead"><div><h1>New rule</h1><div class="sub">Answer a few questions; the rule is written, tested on your examples and code, and saved in shadow until you turn it on.</div></div></div>
{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}
<form method="post" action="/rules/new" class="rulenew">
<div class="card"><h2 style="margin-top:0">1. What is it?</h2>
<label>Name<input type="text" name="name" value="{{.S.Name}}" placeholder="HTTP calls without a timeout" required></label>
<div class="grid2"><label>Category<select name="category" required><option value="">Choose…</option>{{range .Cats}}<option value="{{.ID}}"{{if eq .ID $.S.Category}} selected{{end}}>{{.Label}}</option>{{end}}</select></label>
<label>Severity<select name="severity">{{range .Severities}}<option{{if eq .Key $.S.Severity}} selected{{end}}>{{.Key}}</option>{{end}}</select></label></div></div>

<div class="card"><h2 style="margin-top:0">2. What should it catch?</h2>
<div class="grid2"><label>Flag a call to these functions<input type="text" name="calls" value="{{.S.Calls}}" placeholder="requests.get, requests.post, httpx.*"></label>
<label>when it…<select name="pattern" data-toggle>{{range .Patterns}}<option value="{{.Key}}"{{if eq .Key $.S.Pattern}} selected{{end}}>{{.Label}}</option>{{end}}</select></label></div>
<div class="grid2" data-show="missing-arg"><label>The argument that must be there<input type="text" name="arg" value="{{.S.Arg}}" placeholder="timeout"></label>
<label>Value to add as the fix (optional: makes a one-click fix)<input type="text" name="arg_value" value="{{.S.ArgValue}}" placeholder="10"></label></div>
<div data-show="custom"><div class="grid2"><label>Look at<select name="target">{{range $t := list "call" "function" "loop" "except" "sql" "log" "model_call"}}<option{{if eq $t $.S.Target}} selected{{end}}>{{$t}}</option>{{end}}</select></label></div>
<label>Condition (CEL over the site's facts, for example <span class="code">site.callee == "requests.get" &amp;&amp; !("timeout" in site.kwargs)</span>)<textarea name="condition" rows="4" class="code">{{.S.Condition}}</textarea></label></div></div>

<div class="card"><h2 style="margin-top:0">3. Explain it</h2>
<label>What can go wrong<input type="text" name="risk" value="{{.S.Risk}}" placeholder="The call can wait forever when the server does not answer." required></label>
<label>What it prevents (optional)<input type="text" name="prevents" value="{{.S.Prevents}}" placeholder="Requests piling up and the service running out of workers."></label>
<label>How to fix it<input type="text" name="fix" value="{{.S.Fix}}" placeholder="Pass timeout=10 (seconds), sized to the dependency's normal response time." required></label></div>

<div class="card"><h2 style="margin-top:0">4. Examples</h2>
<div class="grid2"><label>Code it should flag<textarea name="bad" rows="9" class="code" placeholder="import requests&#10;&#10;def load():&#10;    return requests.get(URL)" required>{{.S.Bad}}</textarea></label>
<label>Code it should leave alone (optional)<textarea name="good" rows="9" class="code" placeholder="import requests&#10;&#10;def load():&#10;    return requests.get(URL, timeout=10)">{{.S.Good}}</textarea></label></div>
<details style="margin-top:8px"><summary class="muted">Rule id (optional)</summary><label>Id<input type="text" name="id" value="{{.S.ID}}" placeholder="made from the category and name, for example 01.http-calls-without-a-timeout"></label></details></div>

<div style="display:flex;gap:8px"><button class="secondary" type="submit" name="action" value="preview">Preview and test</button><button type="submit" name="action" value="save">Create rule</button></div>
</form>
{{with .Draft}}<h2>Preview: {{.ID}}</h2>
{{with .BadLines}}<div class="banner good">Flags your bad example on line{{if gt (len .) 1}}s{{end}} {{range $i, $l := .}}{{if $i}}, {{end}}{{$l}}{{end}}{{if $.S.Good}}, and leaves the good example alone{{end}}.</div>{{end}}
{{with .Test}}{{range .Errors}}<div class="banner bad">{{.}}</div>{{end}}
{{if .Matches}}<div class="card"><strong>On your code it would flag {{len .Matches}} place{{if gt (len .Matches) 1}}s{{end}}:</strong><ul>{{range .Matches}}<li class="code">{{.}}</li>{{end}}</ul></div>{{else}}<p class="muted">It flags nothing in the code indexes loaded here.</p>{{end}}{{end}}
<h3 style="font-size:14px">The rule, as it will be saved (check.yaml)</h3><pre class="diff"><span>{{.YAML}}</span></pre>{{end}}
</main></body></html>{{end}}`))
