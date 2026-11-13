package ui

// Recommendations: the joined list of pre-merge and runtime findings, the
// reasoning trail behind each, and Accept / Reject (CLAUDE.md §6.3, §6.4a,
// §6.4c). Viewing needs nothing; Accept and Reject need the UI token.

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/explain"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Recs supplies recommendations (the engine's book).
type Recs interface {
	List(ctx context.Context, f book.Filter) ([]book.Item, error)
	Get(ctx context.Context, id string) (*book.Item, error)
	React(ctx context.Context, id, reaction, reason, note, source string) (*book.Item, error)
	Count(ctx context.Context) (book.Counts, error)
	Checks() map[string]*rules.Check
}

var views = []struct{ Key, Label string }{
	{"open", "All open"}, {"seen", "Pre-merge + Runtime"}, {"runtime", "Runtime"}, {"pre-merge", "Pre-merge review"},
	{"accepted", "Accepted"}, {"rejected", "Rejected"}, {"resolved", "Resolved signals"},
}

func (s *server) recsPage(w http.ResponseWriter, r *http.Request) {
	view := firstOr(r.URL.Query().Get("view"), "open")
	ctx := r.Context()
	items, err := s.cfg.Recs.List(ctx, book.Filter{View: view})
	counts, _ := s.cfg.Recs.Count(ctx)
	data := map[string]any{"Product": brand.DisplayName, "Items": items, "View": view, "Views": views, "Counts": counts,
		"Checks": s.cfg.Recs.Checks(), "Error": errString(err)}
	if s.cfg.Runtime != nil {
		data["Status"] = s.cfg.Runtime.Status()
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.ExecuteTemplate(w, "recs", data)
}

func (s *server) recPage(w http.ResponseWriter, r *http.Request) {
	it, err := s.cfg.Recs.Get(r.Context(), r.PathValue("id"))
	if err == nil && it == nil {
		http.NotFound(w, r)
		return
	}
	data := map[string]any{"Product": brand.DisplayName, "Item": it, "Error": errString(err), "Reasons": graph.RejectReasons,
		"Done": r.URL.Query().Get("done"), "Problem": r.URL.Query().Get("problem"), "Binary": brand.BinaryName}
	if it != nil {
		c := s.cfg.Recs.Checks()[it.CheckID]
		data["Trail"] = explain.Trail(it.Finding, c)
		data["Check"] = c
		data["Elsewhere"] = s.seenElsewhere(r.Context(), it)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.ExecuteTemplate(w, "rec", data)
}

// seenElsewhere lists the other repositories and services where the same
// check flags code now, for the "Seen elsewhere" banner.
func (s *server) seenElsewhere(ctx context.Context, it *book.Item) []string {
	items, err := s.cfg.Recs.List(ctx, book.Filter{View: "open"})
	if err != nil {
		return nil
	}
	here := map[string]bool{it.Location.Repo: true}
	for _, e := range it.Evidence {
		here[e.Service] = true
	}
	seen := map[string]bool{}
	var out []string
	for _, o := range items {
		if o.ID == it.ID || o.CheckID != it.CheckID {
			continue
		}
		names := []string{o.Location.Repo}
		for _, e := range o.Evidence {
			names = append(names, e.Service)
		}
		for _, n := range names {
			if n != "" && !here[n] && !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}

func (s *server) apiRecs(w http.ResponseWriter, r *http.Request) {
	items, err := s.cfg.Recs.List(r.Context(), book.Filter{View: firstOr(r.URL.Query().Get("view"), "open")})
	if err != nil && items == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	out := map[string]any{"findings": items}
	if err != nil {
		out["warning"] = err.Error()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) apiRec(w http.ResponseWriter, r *http.Request) {
	it, err := s.cfg.Recs.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if it == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such finding"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"finding": it, "reasoning": explain.Trail(it.Finding, s.cfg.Recs.Checks()[it.CheckID])})
}

func (s *server) apiPatch(w http.ResponseWriter, r *http.Request) {
	it, err := s.cfg.Recs.Get(r.Context(), r.PathValue("id"))
	if err != nil || it == nil || !it.Fix.DropIn() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/x-diff; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+it.ID+`.patch"`)
	_, _ = w.Write([]byte(it.Fix.Patch))
}

// react handles POST /api/findings/{id}/accept and /reject.
func (s *server) react(reaction string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		html := wantsHTML(r)
		fail := func(code int, msg string) {
			if html {
				http.Redirect(w, r, "/findings/"+url.PathEscape(id)+"?problem="+url.QueryEscape(msg), http.StatusSeeOther)
				return
			}
			writeJSON(w, code, map[string]string{"error": msg})
		}
		repo := ""
		if it, err := s.cfg.Recs.Get(r.Context(), id); err == nil && it != nil {
			repo = it.Location.Repo
		}
		actor, msg, ok := s.allow(r, scopeWrite, repo)
		if !ok {
			fail(http.StatusUnauthorized, msg)
			return
		}
		reason := r.FormValue("reason")
		if reaction == graph.ReactionAccepted {
			reason = ""
		}
		if !graph.ValidReason(reason) {
			fail(http.StatusBadRequest, "unknown reason; use one of "+strings.Join(graph.RejectReasons, ", "))
			return
		}
		note := r.FormValue("note")
		if len(note) > 500 {
			note = note[:500]
		}
		source := "api"
		switch {
		case html:
			source = "ui"
		case r.FormValue("source") == "cli":
			source = "cli"
		}
		if actor != "machine key" {
			source += ":" + actor
		}
		it, err := s.cfg.Recs.React(r.Context(), id, reaction, reason, note, source)
		if err != nil {
			fail(http.StatusBadRequest, err.Error())
			return
		}
		if html {
			http.Redirect(w, r, "/findings/"+url.PathEscape(id)+"?done="+reaction, http.StatusSeeOther)
			return
		}
		out := map[string]any{"finding": it}
		if reaction == graph.ReactionAccepted && it.Fix.DropIn() {
			out["patch"] = it.Fix.Patch
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// diffRow is one rendered line of a patch.
type diffRow struct{ Class, Text string }

func diffRows(p string) []diffRow {
	var out []diffRow
	for _, l := range strings.Split(strings.TrimRight(p, "\n"), "\n") {
		switch {
		case strings.HasPrefix(l, "---") || strings.HasPrefix(l, "+++"):
			continue
		case strings.HasPrefix(l, "@@"):
			out = append(out, diffRow{"hunk", l})
		case strings.HasPrefix(l, "+"):
			out = append(out, diffRow{"add", l})
		case strings.HasPrefix(l, "-"):
			out = append(out, diffRow{"del", l})
		default:
			out = append(out, diffRow{"ctx", l})
		}
	}
	return out
}

func originClass(o string) string {
	switch o {
	case "pre-merge+runtime":
		return "both"
	case "runtime":
		return "rt"
	}
	return "pm"
}

var recsHTML = `{{define "diff"}}<pre class="diff">{{range diffrows .}}<span class="{{.Class}}">{{.Text}}</span>{{end}}</pre>{{end}}
{{define "originchip"}}<span class="chip origin {{originclass (print .)}}"><strong>{{.Label}}</strong></span>{{end}}
{{define "reccard"}}{{$e := ev0 .Finding}}<div class="card rec">
<div class="chips" style="margin-top:0">{{template "originchip" .Origin}}
{{with .Reaction}}<span class="chip">{{.Reaction}}{{with .Reason}} · {{.}}{{end}}</span>{{end}}
{{if .Fix.DropIn}}<span class="chip">drop-in fix ready</span>{{else if .Fix}}<span class="chip">guidance</span>{{end}}
<span class="chip">weight {{printf "%.2f" .Weight}}</span><span class="chip code">{{.CheckID}}</span></div>
<h3><a href="/findings/{{.ID}}">{{.Name}}</a></h3>
<div class="muted">{{if .Location.File}}<span class="code">{{.Location.File}}:{{.Location.StartLine}}</span> in <strong>{{.Location.Symbol}}</strong>{{else}}{{$e.LinkDetail}}{{end}}
{{if .Location.Repo}} · {{.Location.Repo}}{{end}}</div>
<p style="margin:8px 0">{{.Risk}}</p>
{{range $i, $ev := .Evidence}}{{if lt $i 2}}{{with $ev}}<div class="seen"><strong>Seen in production:</strong> {{.Summary}}<div class="conf">{{.Service}}{{with .Window}} · {{.}}{{end}}{{if .LinkMethod}} · linked by {{.LinkMethod}}, confidence {{pct .Confidence}}{{end}}</div>
<div class="code" style="margin-top:4px">{{range $i, $r := stats .Stats}}{{if $i}} · {{end}}{{index $r 0}} <strong>{{index $r 1}}</strong>{{end}}</div></div>{{end}}{{end}}{{end}}
{{if gt (len .Evidence) 2}}<div class="conf">and {{sub (len .Evidence) 2}} more production signals on this code: see details</div>{{end}}
{{if .Fix.DropIn}}{{template "diff" .Fix.Patch}}{{else if .Fix}}<div class="muted"><strong>What to do:</strong> {{or .Fix.Guidance .Reasoning.WhyThisFix}}</div>{{else if .Reasoning.WhyThisFix}}<div class="muted"><strong>What to do:</strong> {{.Reasoning.WhyThisFix}}</div>{{end}}
<div style="margin-top:8px"><a href="/findings/{{.ID}}">Why, and accept or reject →</a></div>
</div>{{end}}
{{define "recs"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="refresh" content="30"><title>{{.Product}} findings</title>{{template "style"}}</head><body><main style="max-width:1100px">
{{template "nav" "findings"}}
<h1>Findings</h1>
<div class="muted">Problems in your code and in production, from your rules matrix. Seen-in-production findings come first. Refreshes every 30 seconds.</div>
{{with .Status}}{{template "statusbar" .}}{{end}}
<nav class="tabs">{{$v := .View}}{{$c := .Counts}}{{range .Views}}<a href="/findings?view={{.Key}}" {{if eq $v .Key}}class="on"{{end}}>{{.Label}}{{with count $c .Key}} ({{.}}){{end}}</a>{{end}}</nav>
{{with .Error}}<div class="banner bad">{{.}}</div>{{end}}
{{range .Items}}{{template "reccard" .}}{{else}}<div class="card"><span class="muted">Nothing here. Code findings appear once a code index is loaded; production findings need a few minutes of traffic.</span></div>{{end}}
</main></body></html>{{end}}
{{define "rec"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Product}} finding</title>{{template "style"}}</head><body><main style="max-width:1100px">
{{template "nav" "findings"}}
<p><a href="/findings">← All findings</a></p>
{{with .Error}}<div class="banner bad">{{.}}</div>{{end}}
{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}
{{with .Item}}
{{if eq $.Done "accepted"}}<div class="banner good"><strong>Accepted.</strong> {{if .Fix.DropIn}}Apply the change in your checkout with <span class="code">{{$.Binary}} fix accept {{.ID}}</span>, or <a href="/api/findings/{{.ID}}/patch">download the patch</a>. Opening a pull request for you needs the GitHub App, which comes later.{{else}}There is no drop-in change for this one; follow the guidance below.{{end}}</div>{{end}}
{{if eq $.Done "rejected"}}<div class="banner good"><strong>Rejected.</strong> It is hidden from the open list and comes back only if this code changes. It is listed under Rejected.</div>{{end}}
{{with .Reaction}}{{if eq .Reaction "rejected"}}{{if or (eq .Reason "false-positive") (eq .Reason "fix-wrong") (eq .Reason "not-applicable") (eq .Reason "handled-elsewhere")}}<div class="banner">You rejected this finding. Help make the rule more precise: <a href="/contributions/new?from=finding:{{$.Item.ID}}">contribute it as {{if eq .Reason "fix-wrong"}}a wrong-fix report{{else}}a negative example{{end}}</a>. You review and edit everything before anything is sent.</div>{{end}}{{end}}{{end}}
<div class="chips">{{template "originchip" .Origin}}{{with .Reaction}}<span class="chip">{{.Reaction}}{{with .Reason}} · {{.}}{{end}}</span>{{end}}<span class="chip code">{{.ID}}</span></div>
<h1>{{.Name}}</h1>
<div class="muted">{{if .Location.File}}<span class="code">{{.Location.File}}:{{.Location.StartLine}}</span> in <strong>{{.Location.Symbol}}</strong>{{end}}{{if .Location.Repo}} · {{.Location.Repo}}{{end}}</div>
{{with $.Elsewhere}}<div class="banner">Seen elsewhere: the same check flags code in {{range $i, $n := .}}{{if $i}}, {{end}}<strong>{{$n}}</strong>{{end}}.</div>{{end}}
{{with .Model}}<div class="chips">{{if .Verdict}}<span class="chip">model: {{.Verdict}}{{with .Reason}} · {{.}}{{end}}</span>{{end}}<span class="chip">AI-generated note</span></div>{{end}}
{{if .Fix.DropIn}}<h2>The change</h2>{{template "diff" .Fix.Patch}}<p class="muted">Unverified until your build and tests run with it. <a href="/api/findings/{{.ID}}/patch">Download patch</a></p>{{end}}
{{if and .Fix (eq .Fix.Kind "ai-draft")}}<h2>AI-drafted change</h2>{{template "diff" .Fix.Patch}}<p class="muted">Drafted by your own model and verified like a template fix; unverified until your build and tests run with it.</p>{{end}}
{{with .Model}}{{with .AlternativeFix}}<h2>Alternative AI-drafted change</h2>{{template "diff" .Patch}}<p class="muted">Your model judged the template fix unsuitable here. The template fix above is unchanged.</p>{{end}}{{end}}
<h2>Why</h2>
<div class="card"><ol class="trail">{{range $.Trail}}<li><strong>{{.Title}}</strong>{{range .Lines}}<div>{{.}}</div>{{end}}</li>{{end}}</ol></div>
<h2>Accept or reject</h2>
<div class="grid2">
<div class="card"><form method="post" action="/api/findings/{{.ID}}/accept"><input type="hidden" name="format" value="html">
<div>{{if .Fix.DropIn}}Accept the change. You then apply it from your checkout or the patch; a pull request is opened for you once the GitHub App is set up (coming later).{{else}}Accept the recommendation and follow the guidance.{{end}}</div>
<label>UI token<input type="password" name="token" autocomplete="off" required></label>
<button type="submit">Accept</button></form></div>
<div class="card"><form method="post" action="/api/findings/{{.ID}}/reject"><input type="hidden" name="format" value="html">
<label>Reason<select name="reason">{{range $.Reasons}}<option value="{{.}}">{{reasonlabel .}}</option>{{end}}</select></label>
<label>Note (stays in this engine; never sent anywhere)<input type="text" name="note" maxlength="500"></label>
<label>UI token<input type="password" name="token" autocomplete="off" required></label>
<button class="secondary" type="submit">Reject</button></form></div>
</div>
{{end}}
</main></body></html>{{end}}`

func reasonLabel(r string) string {
	switch r {
	case "not-applicable":
		return "Not applicable here"
	case "handled-elsewhere":
		return "Handled elsewhere"
	case "fix-wrong":
		return "The fix is wrong"
	case "false-positive":
		return "False positive: the code is fine"
	}
	return "Other"
}

func countFor(c book.Counts, view string) int {
	switch view {
	case "open":
		return c.Open
	case "seen":
		return c.Seen
	case "runtime":
		return c.Runtime
	case "pre-merge":
		return c.PreMerge
	case "accepted":
		return c.Accepted
	case "rejected":
		return c.Rejected
	}
	return 0
}
