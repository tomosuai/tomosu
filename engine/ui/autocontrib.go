package ui

import (
	"html/template"
	"net/http"
	"strings"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// Auto Contribute: one click on the Contributions page sends everything not
// yet sent (rejected findings, rules updated or discovered by the agent,
// rules made from patterns, contributions only saved as files) as one
// contribution through GitHub's propose page, like Create PR.

// autoSources are the items Auto Contribute would send, and the patterns
// that need a rule made first.
func (s *server) autoSources(r *http.Request) (sources []string, patterns []string) {
	sent := map[string]bool{}
	list := s.cfg.Console.Contributions()
	for _, c := range list {
		if strings.HasPrefix(c.Status, "pull request") {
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

func (s *server) autoContribute(w http.ResponseWriter, r *http.Request) {
	back := func(key, msg string) {
		code := http.StatusOK
		if key == "problem" {
			code = http.StatusBadRequest
		}
		redirectOr(w, r, "/contributions", code, msg, nil)
	}
	actor, msg, ok := s.allow(r, scopeWrite, "")
	if !ok {
		back("problem", msg)
		return
	}
	ac := s.autoContributor()
	if ac == nil || s.cfg.Console == nil {
		back("problem", "Auto Contribute needs the running engine.")
		return
	}
	credit, signoff := strings.TrimSpace(r.FormValue("credit")), strings.TrimSpace(r.FormValue("signoff"))
	if signoff == "" {
		credit, signoff = s.contributor(r)
	}
	sources, patterns := s.autoSources(r)
	// A pattern becomes a rule of your own first (it starts hidden), then
	// goes in like any of your rules.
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
		d.SignOff = signoff
		if credit != "" {
			d.Credit = credit
		} else if d.Credit == "" {
			d.Credit = actor
		}
		drafts = append(drafts, *d)
	}
	parts, err := ac.ProposeBatch(drafts, signoff, actor)
	if err != nil {
		back("problem", err.Error())
		return
	}
	s.rememberContributor(credit, signoff)
	if !wantsHTML(r) {
		writeJSON(w, http.StatusOK, map[string]any{"parts": parts})
		return
	}
	if len(parts) == 1 && len(parts[0].Skipped) == 0 {
		// The form opened a new tab: send it straight to GitHub.
		http.Redirect(w, r, parts[0].URL, http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = autoTmpl.ExecuteTemplate(w, "autoparts", map[string]any{"Product": brand.DisplayName, "Parts": parts})
}

var autoTmpl = template.Must(template.Must(pageTmpl.Clone()).Parse(`{{define "autoparts"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Auto Contribute · {{.Product}}</title>{{template "style"}}</head><body><main>
{{template "nav" "contributions"}}
<div class="pagehead"><div><h1>Auto Contribute</h1><div class="sub">Too big for one GitHub page, so it is split into parts. Open each part: on GitHub press <strong>Propose changes</strong>, then <strong>Create pull request</strong>.</div></div></div>
<div class="card table"><table><tr><th>Part</th><th class="num">Items</th><th class="num">Rules passing</th><th></th></tr>
{{range .Parts}}<tr><td>{{.Title}}</td><td class="num">{{.Items}}</td><td class="num">{{.Passing}}</td><td style="text-align:right"><a class="btn compact" href="{{.URL}}" target="_blank" rel="noopener">Open on GitHub ↗</a></td></tr>{{end}}</table></div>
{{range .Parts}}{{with .Skipped}}<div class="banner">Left out, too big for a GitHub page (contribute them one by one and save them as files): {{range $i, $t := .}}{{if $i}}, {{end}}{{$t}}{{end}}.</div>{{end}}{{end}}
<p><a href="/contributions">← Contributions</a></p>
</main></body></html>{{end}}`))

type autoView struct {
	Repo, Credit, SignOff string
	Ready                 int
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
	credit, signoff := s.contributor(r)
	return &autoView{Repo: gp.ContribGitHubRepo(), Credit: credit, SignOff: signoff, Ready: len(src) + len(pats)}
}
