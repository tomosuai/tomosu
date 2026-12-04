// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// The Findings page lists findings by rule: one card per rule with its count,
// severity, what it is about, and one row per place it was found (file and
// line, repository, branch, and what happened to it). Long cards show the
// first rows and fold the rest.

import (
	"path"
	"strings"

	"github.com/tomosuai/tomosu/engine/autofix"
	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/fixpr"
)

// cardRows is how many places a card shows before "Show N more".
const cardRows = 5

// ruleCard is one rule (or one pattern the agent named) and where it was
// found.
type ruleCard struct {
	Lead         cardRow
	Name         string
	Severity     string
	Risk         string
	CategoryName string
	Lang         string
	Count        int
	Rows, More   []cardRow
}

// cardRow is one place a rule matched.
type cardRow struct {
	recRow
	PR *fixpr.Record
	// Conf is the confidence score of an open finding.
	Conf *autofix.Confidence
}

// ruleCards groups findings by rule, keeping the order given (most urgent
// first), so each card takes its first, most urgent finding's severity.
func ruleCards(items []book.Item, githubOn bool, reasons []string, prs map[string]*fixpr.Record, cats map[string]string) []ruleCard {
	idx := map[string]int{}
	var out []ruleCard
	for _, it := range items {
		key := it.CheckID
		if it.AISuggested() {
			key += "\x00" + strings.ToLower(it.Name)
		}
		row := cardRow{recRow: recRow{Item: it, GitHubOn: githubOn, Reasons: reasons}, PR: prs[it.ID]}
		i, ok := idx[key]
		if !ok {
			idx[key] = len(out)
			out = append(out, ruleCard{Lead: row, Name: it.Name, Severity: it.Severity, Risk: it.Risk, CategoryName: cats[it.Category], Lang: language(it.Location.File)})
			i = len(out) - 1
		}
		c := &out[i]
		c.Count++
		if len(c.Rows) < cardRows {
			c.Rows = append(c.Rows, row)
		} else {
			c.More = append(c.More, row)
		}
		if c.Lang == "" {
			c.Lang = language(it.Location.File)
		}
	}
	return out
}

// language names a file's language by its extension, for the card's tag.
func language(file string) string {
	switch strings.ToLower(path.Ext(file)) {
	case ".py":
		return "Python"
	case ".js", ".mjs", ".cjs", ".jsx":
		return "JavaScript"
	case ".ts", ".tsx":
		return "TypeScript"
	case ".go":
		return "Go"
	case ".rs":
		return "Rust"
	case ".java":
		return "Java"
	case ".sql":
		return "SQL"
	}
	return ""
}

// prsByFinding maps finding ids to their fix pull requests.
func (s *server) prsByFinding() map[string]*fixpr.Record {
	out := map[string]*fixpr.Record{}
	if s.cfg.FixPRs == nil {
		return out
	}
	rs, err := s.cfg.FixPRs.List()
	if err != nil {
		return out
	}
	for i := range rs {
		if _, ok := out[rs[i].FindingID]; !ok {
			out[rs[i].FindingID] = &rs[i]
		}
	}
	return out
}

// categoryNames are the categories' display names, by id.
func (s *server) categoryNames() map[string]string {
	if s.cfg.Names == nil {
		return nil
	}
	cats, _ := s.cfg.Names()
	return cats
}

const codeCardsHTML = `{{define "rulecard"}}<section class="rcard sev-{{lower .Severity}}">
<div class="rmain"><div class="rhead"><span class="sev {{lower .Severity}}">{{.Severity}}</span><a class="rname" href="/findings/{{.Lead.ID}}">{{.Name}}</a>
<div class="rtags">{{with route .Lead.Finding}}{{if ne .Key "runtime"}}<span class="tag route {{.Key}}" title="{{.Detail}}">{{.Label}}</span>{{end}}{{end}}<span class="tag {{originclass (print .Lead.Origin)}}">{{.Lead.Origin.Label}}</span>{{with .CategoryName}}<span class="rtag">{{.}}</span>{{end}}{{with .Lang}}<span class="rtag"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 7l-5 5 5 5M16 7l5 5-5 5"/></svg>{{.}}</span>{{end}}</div></div>
{{with .Risk}}<div class="rdesc" data-clamp>{{.}}</div>{{end}}
<div class="rlocs">{{range .Rows}}{{template "locrow" .}}{{end}}</div>
{{with .More}}<details class="rmore"><summary>Show {{len .}} more</summary><div class="rlocs">{{range .}}{{template "locrow" .}}{{end}}</div></details>{{end}}
</div></section>{{end}}
{{define "locrow"}}<div class="loc" data-finding="{{.ID}}">
<div class="lwhere"><a class="lfile" href="/findings/{{.ID}}">{{if .Location.File}}{{.Location.File}}:{{.Location.StartLine}}{{else}}production signal{{end}}</a>{{with .Location.Symbol}}<span class="muted">in {{.}}</span>{{end}}</div>
<div class="lmeta">{{with .Location.Repo}}<span title="Repository"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 4h11a2 2 0 0 1 2 2v14H7a2 2 0 0 1-2-2zM5 18a2 2 0 0 1 2-2h11"/></svg>{{.}}</span>{{end}}{{with .Location.Branch}}<span title="Branch"><svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="6" cy="5" r="2"/><circle cx="6" cy="19" r="2"/><circle cx="18" cy="8" r="2"/><path d="M6 7v10M18 10c0 4-6 3-12 7"/></svg>{{.}}</span>{{end}}</div>
<div class="lstate">{{template "confpill" .Conf}}{{with .PR}}<a class="prlink {{lower .State}}" href="{{.URL}}" target="_blank" rel="noopener" title="Fix pull request">{{template "pricon"}} #{{.Number}}{{if ne .State "open"}} · {{.State}}{{end}}</a>{{else}}{{with .Reaction}}<span class="pill{{if eq .Reaction "accepted"}} ok{{end}}">{{.Reaction}}</span>{{else}}<span class="pill open">Open</span>{{end}}{{end}}</div>
<div class="icons">{{if not .Reaction}}<form method="post" action="/api/findings/{{.ID}}/accept" data-ajax><input type="hidden" name="format" value="html"><input type="hidden" name="back" value="/findings">
<button class="ib ok" type="submit" title="{{if and .GitHubOn .Fix.HasChange}}Accept: the fix goes into this branch's pull request{{else}}Accept{{end}}" aria-label="Accept"><svg viewBox="0 0 24 24"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg></button></form>
<details class="pop"><summary class="ib no" title="Reject" aria-label="Reject"><svg viewBox="0 0 24 24"><path d="M6 6l12 12M18 6L6 18"/></svg></summary>
<form method="post" action="/api/findings/{{.ID}}/reject" class="menu" data-ajax><input type="hidden" name="format" value="html"><input type="hidden" name="back" value="/findings"><div class="h">Reject because…</div>{{range .Reasons}}<button type="submit" name="reason" value="{{.}}">{{reasonlabel .}}</button>{{end}}</form></details>{{end}}
<a class="ib" href="/findings/{{.ID}}" title="Why, and the full change" aria-label="Details"><svg viewBox="0 0 24 24"><path d="M9 6l6 6-6 6"/></svg></a></div></div>{{end}}`
