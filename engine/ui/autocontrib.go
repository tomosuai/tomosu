// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// Auto Contribute: one click on the Contributions page plans everything not
// yet sent (rejected findings, rules updated or discovered by the agent,
// rules made from patterns, contributions only saved as files) in the
// progress window: what to send, merge or leave out. Apply plan sends what
// is kept ticked as one pull request opened as the person, or as GitHub
// proposal links when they are not signed in with GitHub.

// autoSources are the items Auto Contribute would send, and the patterns
// that need a rule made first.
func (s *server) autoSources(r *http.Request) (sources []string, patterns []string) {
	sent := map[string]bool{}
	list := s.cfg.Console.Contributions()
	for _, c := range list {
		// A proposal link nobody turned into a pull request within an hour
		// was abandoned (GitHub may have refused it): send it again.
		if strings.HasPrefix(c.Status, "pull request") && (c.PR > 0 || c.Status != "pull request started on GitHub" || time.Since(c.At) < time.Hour) {
			sent[c.Source] = true
			for _, src := range c.Sources {
				sent[src] = true
			}
		}
	}
	seen := map[string]bool{}
	add := func(src string) {
		if src != "" && !sent[src] && !seen[src] {
			seen[src] = true
			sources = append(sources, src)
		}
	}
	for _, q := range s.queue(r) {
		add("finding:" + q.FindingID)
	}
	for _, q := range s.modelQueue(r) {
		add("finding:" + q.FindingID)
	}
	for _, p := range s.agentPatterns() {
		if p.RuleID != "" {
			add("rule:" + p.RuleID)
		} else if p.Key != "" {
			patterns = append(patterns, p.Key)
		}
	}
	for _, c := range list {
		if strings.HasSuffix(c.Target, ".tar.gz") && strings.Contains(c.Source, ":") {
			add(c.Source)
		}
	}
	return sources, patterns
}

func (s *server) autoContributor() AutoContributor {
	a, _ := s.cfg.Console.(AutoContributor)
	return a
}

// autoDrafts turns everything not yet sent into drafts (patterns become
// rules of your own first; they start hidden).
func (s *server) autoDrafts(r *http.Request, actor string) []ContributionDraft {
	sources, patterns := s.autoSources(r)
	if rp, ok := s.cfg.Console.(RuleProposer); ok {
		for _, key := range patterns {
			if id, _, err := rp.ProposeRule(key, actor); err == nil && id != "" {
				sources = append(sources, "rule:"+id)
			}
		}
	}
	var drafts []ContributionDraft
	for _, src := range sources {
		d, err := s.cfg.Console.PrepareContribution(src)
		if err != nil || d == nil || len(d.Files) == 0 {
			continue
		}
		drafts = append(drafts, *d)
	}
	return drafts
}

// autoContribute makes the Auto Contribute plan. From the console
// (background=1) it runs as a task in the progress window, which links to
// the plan; Apply plan then sends it. An API or CLI call (`rules
// contribute --all`) plans and sends in one step, keeping the plan's
// decisions.
func (s *server) autoContribute(w http.ResponseWriter, r *http.Request) {
	actor, msg, ok := s.allow(r, scopeWrite, "")
	if !ok {
		redirectOr(w, r, "/contributions", http.StatusUnauthorized, msg, nil)
		return
	}
	ac := s.autoContributor()
	if ac == nil || s.cfg.Console == nil {
		redirectOr(w, r, "/contributions", http.StatusNotFound, "Auto Contribute needs the running engine.", nil)
		return
	}
	drafts := s.autoDrafts(r, actor)
	if inBackground(r) {
		t, started := s.tasks.start("contrib", "auto-contribute", "Auto Contribute", actor)
		if started {
			go s.contribPlanTask(t.ID, drafts, actor)
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"task": t})
		return
	}
	ctx := context.WithoutCancel(r.Context())
	pl, err := ac.PlanBatch(ctx, drafts, actor, nil)
	if err != nil {
		redirectOr(w, r, "/contributions", http.StatusBadRequest, err.Error(), nil)
		return
	}
	if wantsHTML(r) {
		http.Redirect(w, r, "/contribute/plan/"+pl.ID, http.StatusSeeOther)
		return
	}
	credit, signoff := strings.TrimSpace(r.FormValue("credit")), strings.TrimSpace(r.FormValue("signoff"))
	if signoff == "" {
		credit, signoff = s.contributor(r)
	}
	tok := ""
	if s.githubSession(r) != nil {
		tok, _, _ = s.GitHubToken(r.Context(), r)
	}
	parts, note, err := ac.ApplyBatch(ctx, pl.ID, nil, signoff, credit, actor, tok, nil)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "plan": pl})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"plan": pl, "parts": parts, "note": note})
}

// contribPlanTask makes a plan as a background task.
func (s *server) contribPlanTask(id string, drafts []ContributionDraft, actor string) {
	defer func() {
		if p := recover(); p != nil {
			s.tasks.update(id, func(t *task) { t.Done, t.Error = true, fmt.Sprint("Auto Contribute stopped: ", p) })
		}
	}()
	pl, err := s.autoContributor().PlanBatch(context.Background(), drafts, actor, func(step string, pct int) { s.tasks.progress(id, step, pct) })
	s.tasks.update(id, func(t *task) {
		t.Done, t.Pct, t.Step = true, 100, ""
		if err != nil {
			t.Error = err.Error()
			return
		}
		t.Note = fmt.Sprintf("%d to send, %d merged into duplicates, %d left out", pl.Send, pl.Merge, pl.Leave)
		t.Link, t.LinkText = "/contribute/plan/"+pl.ID, "View plan"
	})
}

// contribResults keep what applying a plan produced, for its page.
var contribResults = struct {
	sync.Mutex
	m map[string]contribResult
}{m: map[string]contribResult{}}

type contribResult struct {
	Parts []AutoPart
	Note  string
	At    time.Time
}

// autoPlanPage shows a plan, or what applying it produced.
func (s *server) autoPlanPage(w http.ResponseWriter, r *http.Request) {
	ac := s.autoContributor()
	var pl *ContribPlan
	if ac != nil {
		pl = ac.ContribPlan(r.PathValue("id"))
	}
	if pl == nil {
		http.Redirect(w, r, "/contributions?problem="+url.QueryEscape("That Auto Contribute plan has expired; press Auto Contribute again."), http.StatusSeeOther)
		return
	}
	contribResults.Lock()
	res, done := contribResults.m[pl.ID]
	contribResults.Unlock()
	credit, signoff := s.contributor(r)
	data := map[string]any{"Product": brand.DisplayName, "Plan": pl, "Credit": credit, "SignOff": signoff,
		"SignedIn": s.githubSession(r) != nil, "Problem": r.URL.Query().Get("problem")}
	if done {
		data["Result"] = res
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = autoTmpl.ExecuteTemplate(w, "autoplan", data)
}

// autoApply sends the items kept ticked. With background=1 it runs as a
// task; the task links to the pull request, or to the page of links.
func (s *server) autoApply(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	self := "/contribute/plan/" + id
	actor, msg, ok := s.allow(r, scopeWrite, "")
	if !ok {
		redirectOr(w, r, self, http.StatusUnauthorized, msg, nil)
		return
	}
	ac := s.autoContributor()
	if ac == nil || ac.ContribPlan(id) == nil {
		redirectOr(w, r, "/contributions", http.StatusNotFound, "that plan has expired; press Auto Contribute again", nil)
		return
	}
	_ = r.ParseForm()
	keep := map[string]bool{}
	for _, k := range r.Form["pick"] {
		keep[k] = true
	}
	credit, signoff := strings.TrimSpace(r.FormValue("credit")), strings.TrimSpace(r.FormValue("signoff"))
	if signoff == "" {
		credit, signoff = s.contributor(r)
	}
	if signoff == "" {
		redirectOr(w, r, self, http.StatusBadRequest, "give your sign-off (Name <email>) to send", nil)
		return
	}
	s.rememberContributor(credit, signoff)
	// The pull request is opened as the person: their sign-in is read now.
	tok := ""
	if s.githubSession(r) != nil {
		tok, _, _ = s.GitHubToken(r.Context(), r)
	}
	run := func(ctx context.Context, progress func(string, int)) (contribResult, error) {
		parts, note, err := ac.ApplyBatch(ctx, id, keep, signoff, credit, actor, tok, progress)
		res := contribResult{Parts: parts, Note: note, At: time.Now()}
		if err == nil {
			contribResults.Lock()
			for k, v := range contribResults.m {
				if time.Since(v.At) > 2*time.Hour {
					delete(contribResults.m, k)
				}
			}
			contribResults.m[id] = res
			contribResults.Unlock()
		}
		return res, err
	}
	if inBackground(r) {
		t, _ := s.tasks.start("apply", "contrib-"+id, "Apply plan · Auto Contribute", actor)
		go func() {
			defer func() {
				if p := recover(); p != nil {
					s.tasks.update(t.ID, func(t *task) { t.Done, t.Error = true, fmt.Sprint("Applying the plan stopped: ", p) })
				}
			}()
			res, err := run(context.Background(), func(step string, pct int) { s.tasks.progress(t.ID, step, pct) })
			s.tasks.update(t.ID, func(t *task) {
				t.Done, t.Pct, t.Step = true, 100, ""
				if err != nil {
					t.Error = err.Error()
					return
				}
				t.Note = resultNote(res)
				if len(res.Parts) == 1 && res.Parts[0].Pull {
					t.PR = res.Parts[0].URL
				}
				t.Link, t.LinkText = self, "View"
			})
		}()
		writeJSON(w, http.StatusAccepted, map[string]any{"task": t})
		return
	}
	res, err := run(context.WithoutCancel(r.Context()), nil)
	if err != nil {
		redirectOr(w, r, self, http.StatusBadRequest, err.Error(), nil)
		return
	}
	if !wantsHTML(r) {
		writeJSON(w, http.StatusOK, map[string]any{"parts": res.Parts, "note": res.Note})
		return
	}
	http.Redirect(w, r, self, http.StatusSeeOther)
}

func resultNote(res contribResult) string {
	n := 0
	for _, p := range res.Parts {
		n += p.Items
	}
	note := fmt.Sprintf("%d item%s sent", n, plural(n))
	if len(res.Parts) == 1 && res.Parts[0].Pull {
		note += " in one pull request"
	} else {
		note += fmt.Sprintf(" as %d GitHub link%s to open", len(res.Parts), plural(len(res.Parts)))
	}
	if res.Note != "" {
		note += ". " + res.Note
	}
	return note
}

var autoTmpl = template.Must(template.Must(pageTmpl.Clone()).Parse(`{{define "autoplan"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Auto Contribute · {{.Product}}</title>{{template "style"}}</head><body><main class="wide">
{{template "nav" "contributions"}}
<p><a href="/contributions">← Contributions</a></p>
<div class="pagehead"><div><h1>Auto Contribute plan</h1><div class="sub">To <span class="code">{{.Plan.Repo}}</span>: {{.Plan.Send}} to send{{with .Plan.Merge}}, {{.}} merged into duplicates{{end}}{{with .Plan.Leave}}, {{.}} left out{{end}}.{{with .Plan.Agent}} Checked by {{.}}.{{end}}</div></div></div>
{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}
{{with .Plan.AgentNote}}<div class="banner">{{.}}</div>{{end}}
{{with .Result}}<div class="card"><h3 style="margin-top:0">Sent</h3>{{with .Note}}<div class="muted clamp">{{.}}</div>{{end}}
<div class="table"><table><tr><th>Part</th><th class="num">Items</th><th class="num">Rules passing</th><th></th></tr>
{{range .Parts}}<tr><td>{{.Title}}</td><td class="num">{{.Items}}</td><td class="num">{{.Passing}}</td><td style="text-align:right">{{if .Pull}}<a class="btn compact" href="{{.URL}}" target="_blank" rel="noopener">Pull request ↗</a>{{else}}<a class="btn compact" href="{{.URL}}" target="_blank" rel="noopener">Open on GitHub ↗</a>{{end}}</td></tr>{{end}}</table></div>
{{range .Parts}}{{if not .Pull}}<div class="muted" style="margin-top:8px">On GitHub press <strong>Propose changes</strong>, then <strong>Create pull request</strong>.</div>{{break}}{{end}}{{end}}
{{range .Parts}}{{with .Skipped}}<div class="banner">Too big for a GitHub link, sign in with GitHub to send: {{range $i, $t := .}}{{if $i}}, {{end}}{{$t}}{{end}}.</div>{{end}}{{end}}</div>
{{else}}
{{if or .Plan.Send .Plan.Merge}}<div class="card"><div class="muted clamp">{{.Plan.Summary}}</div></div>{{else}}<div class="banner">Nothing to send: every item is left out, for the reason shown. Tick one to send it anyway.</div>{{end}}
<form method="post" action="/api/contributions/auto/{{.Plan.ID}}/apply" data-task-form><input type="hidden" name="format" value="html">
<div class="card table"><table data-page="15"><tr><th></th><th>Contribution</th><th>Decision</th><th>Examples</th></tr>
{{range .Plan.Items}}<tr><td><input type="checkbox" name="pick" value="{{.Key}}"{{if ne .Decision "leave"}} checked{{end}} aria-label="Send {{.Title}}"></td>
<td>{{.Title}}<div class="muted code">{{.Kind}}</div></td>
<td>{{if eq .Decision "send"}}<span class="tag good">Send</span>{{else if eq .Decision "merge"}}<span class="tag">Merge</span><div class="muted clamp">into {{.Into}}: {{.Reason}}</div>{{else}}<span class="tag bad">Leave out</span><div class="muted clamp">{{.Reason}}</div>{{end}}</td>
<td>{{if eq .Status "passes"}}Rule passes{{else if eq .Status "needs work"}}Needs work{{else}}Example{{end}}</td></tr>{{end}}</table></div>
<div class="autoform" style="margin-top:12px"><label>Credit<input name="credit" value="{{.Credit}}" placeholder="Your name"></label><label>Sign-off<input name="signoff" value="{{.SignOff}}" placeholder="Your Name &lt;you@example.com&gt;" required></label>
<button type="submit" data-busy="Sending…">Apply plan</button></div>
<div class="muted" style="margin-top:6px">{{if .SignedIn}}Opens one pull request as you, with your GitHub sign-in.{{else}}Sign in with GitHub to have the pull request opened for you; otherwise you get GitHub links to open.{{end}} Examples are cleaned and tiers stay unassigned.</div>
</form>{{end}}
</main></body></html>{{end}}`))

type autoView struct {
	Repo  string
	Ready int
}

// contributor is the credit and sign-off to fill in: what was used last
// time, otherwise the person signed in with GitHub.
func (s *server) contributor(r *http.Request) (credit, signoff string) {
	if m, ok := s.cfg.Console.(ContributorMemory); ok {
		credit, signoff = m.SavedContributor()
	}
	if signoff == "" || credit == "" {
		c, so := s.signedInContributor(r)
		if signoff == "" {
			signoff = so
		}
		if credit == "" {
			credit = c
		}
	}
	return credit, signoff
}

func (s *server) rememberContributor(credit, signoff string) {
	if m, ok := s.cfg.Console.(ContributorMemory); ok {
		m.RememberContributor(credit, signoff)
	}
}

// autoView is the Auto Contribute card, nil when the console cannot send.
func (s *server) autoView(r *http.Request) *autoView {
	ac := s.autoContributor()
	gp, ok := s.cfg.Console.(GitHubProposer)
	if ac == nil || !ok {
		return nil
	}
	src, pats := s.autoSources(r)
	return &autoView{Repo: gp.ContribGitHubRepo(), Ready: len(src) + len(pats)}
}
