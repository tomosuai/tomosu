// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// Teasers: what a free or rules-only user would gain,
// shown where they work, never blocking anything.
//
//   - "intelteaser": on Scan when Tomosu Intelligence (the agent with the
//     customer's own model) is off or not set up. Scans then use rules only.
//   - "proteaser": on Findings for the Community plan, a one-line label
//     below the PRI card: the community rules applied and the Pro rule
//     areas that apply to this code, locked. It names
//     areas only, never how a Pro rule detects, and gives no counts (the
//     engine cannot know them without the Pro rules).

import (
	"fmt"
	"strings"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/rules"
)

const teaserHTML = `{{define "intelteaser"}}{{if not .Assist}}<section class="card teaser intel" aria-label="{{product}} Intelligence">
<div class="tzhead"><svg class="tzicon" viewBox="0 0 24 24" aria-hidden="true"><path d="M12 3l1.8 4.7L18.5 9.5l-4.7 1.8L12 16l-1.8-4.7L5.5 9.5l4.7-1.8zM18 15l.9 2.1L21 18l-2.1.9L18 21l-.9-2.1L15 18l2.1-.9z"/></svg>
<div><strong>{{if .AgentOn}}Finish setting up {{product}} Intelligence{{else}}{{product}} Intelligence is off: scans use rules only{{end}}</strong>
<div class="muted">You won't get {{product}} Intelligence for broader reliability categories.</div></div></div>
<ul class="wticks"><li>Checks every finding is real in your code, so you fix what matters first</li><li>Drafts fixes where a rule has no ready-made one, verified before you see them</li><li>Finds problems no rule covers: retries, timeouts, caching, concurrency, error handling and AI calls</li></ul>
<div class="tzfoot"><a class="btn" href="/settings#agent">Turn on {{product}} Intelligence</a><span class="muted">Uses your own model and key. Your code goes only to the provider you choose.</span></div></section>{{end}}{{end}}
{{define "proteaser"}}{{with .ProTeaser}}<div class="prolabel" aria-label="Pro rules">{{template "lockicon"}}<span class="plapplied" title="{{.Applied}}">{{.Short}}</span>
<span class="plareas" title="Pro rules would also check {{if .Repo}}{{.Repo}}{{else}}this code{{end}} for {{range $i, $a := .Areas}}{{if $i}}, {{end}}{{$a.Name}}{{end}}">Pro adds {{range .Shown}}<span class="plpill">{{.Name}}</span>{{end}}{{with .More}}<span class="plmore">+{{.}}</span>{{end}}</span>
<a class="plunlock" href="/prorules">Unlock Pro →</a></div>{{end}}{{end}}`

const teaserCSS = `.teaser{position:relative;border:1px solid color-mix(in srgb,var(--accent) 35%,var(--line));background:linear-gradient(135deg,color-mix(in srgb,var(--accent) 7%,var(--card)),var(--card) 60%);margin:0 0 16px}
.teaser .tzhead{display:flex;gap:12px;align-items:flex-start}.teaser .tzicon,.teaser .tzhead .minilock{width:22px;height:22px;flex:none;fill:none;stroke:var(--accent);stroke-width:1.8;stroke-linejoin:round;margin-top:2px}
.teaser .wticks{margin:10px 0 0}.teaser .tzfoot{display:flex;gap:12px;align-items:center;flex-wrap:wrap;margin-top:12px}.teaser .tzfoot .muted{font-size:13px}
.prolabel{display:flex;align-items:center;gap:10px;margin:-4px 0 14px;padding:6px 8px 6px 12px;border-radius:10px;font-size:13px;white-space:nowrap;overflow:hidden;
border:1px solid color-mix(in srgb,var(--accent) 30%,var(--line));border-left:3px solid var(--accent);
background:linear-gradient(90deg,color-mix(in srgb,var(--accent) 10%,var(--card)),color-mix(in srgb,#8b5cf6 7%,var(--card)))}
.prolabel .minilock{width:14px;height:14px;flex:none;fill:none;stroke:var(--accent);stroke-width:2.2}
.prolabel .plapplied{font-weight:650;color:var(--fg);flex:none}
.prolabel .plareas{display:flex;align-items:center;gap:6px;min-width:0;overflow:hidden;color:var(--muted)}
.prolabel .plpill{flex:none;padding:2px 9px;border-radius:999px;font-size:12px;font-weight:600;color:#6d28d9;background:color-mix(in srgb,#8b5cf6 14%,var(--card));border:1px solid color-mix(in srgb,#8b5cf6 30%,transparent)}
.prolabel .plmore{flex:none;font-size:12px;font-weight:600;color:var(--muted)}
.prolabel .plunlock{margin-left:auto;flex:none;padding:4px 12px;border-radius:999px;font-weight:650;font-size:12px;color:#fff;background:linear-gradient(90deg,var(--accent),#8b5cf6);text-decoration:none}
.prolabel .plunlock:hover{filter:brightness(1.08);text-decoration:none}
@media (prefers-color-scheme:dark){:root:not([data-theme=light]) .prolabel .plpill{color:#c4b5fd}}:root[data-theme=dark] .prolabel .plpill{color:#c4b5fd}
.offwarn{margin-top:6px;font-size:12px;color:var(--warn,#b45309)}
`

// proTeaserData is the "proteaser" card.
type proTeaserData struct {
	Repo    string
	Applied string
	// Short is the compact form shown on the label.
	Short string
	Areas []proArea
	// Shown are the first areas named on the label; More counts the rest.
	Shown []proArea
	More  int
}

type proArea struct{ Name, Why string }

// proAreaList is what the Pro rules check, by area, with the community
// categories (or check prefixes) whose findings show the code does the
// thing the area is about, and that thing in words. Names only: never how
// a Pro rule detects.
var proAreaList = []struct {
	Name     string
	Triggers []string
	Why      string
}{
	{"Retry safety and idempotency", []string{"01", "11", "E01", "E02", "E03"}, "your code calls other services"},
	{"Downstream dependency health in production", []string{"01", "E01", "E02", "E03", "E05"}, "your code calls other services"},
	{"Timers, clocks and backoff", []string{"01", "11"}, "your code waits on other services"},
	{"Database health in production", []string{"13", "E06"}, "your code queries a database"},
	{"Queue and stream health", []string{"12"}, "your code sends or reads messages"},
	{"AI provider errors and limits", []string{"A01", "A04", "A21", "AR01", "AR04", "AR21"}, "your code calls AI models"},
	{"Error-handling semantics", []string{"10", "E13"}, "your code handles errors"},
	{"Failure-path signal coverage", []string{"02"}, "your code logs and emits telemetry"},
	{"Concurrency safety and resource lifecycle", nil, ""},
	{"Caching resilience and Redis errors", nil, ""},
}

// proTeaser builds the Findings page's Pro label for the Community plan, or
// nil on the Pro plan. The plan alone decides: Pro rules fetched before a
// sign-out keep working until they expire, but the person is on Community.
func (s *server) proTeaser(repo string, items []book.Item) *proTeaserData {
	if s.cfg.PRI != nil {
		if st := s.cfg.PRI.Status(); st.SignedIn && st.Plan == cloudclient.PlanPro {
			return nil
		}
	}
	checks := s.cfg.Recs.Checks()
	cats := map[string]bool{}
	n := 0
	for _, c := range checks {
		if c == nil || c.Kind != rules.KindPreMerge || !c.Scored() || c.Tier == rules.TierPro {
			continue
		}
		n++
		cats[c.Category] = true
	}
	if n == 0 {
		return nil
	}
	seen := map[string]bool{}
	for _, it := range items {
		if repo != "" && it.Location.Repo != repo {
			continue
		}
		pre, _, _ := strings.Cut(it.CheckID, ".")
		seen[pre] = true
		if c := checks[it.CheckID]; c != nil {
			seen[c.Category] = true
		}
	}
	d := &proTeaserData{Repo: repo, Applied: fmt.Sprintf("Community rules applied: %d rule%s in %d categor%s.", n, pluralWord(n, "", "s"), len(cats), pluralWord(len(cats), "y", "ies"))}
	var general []proArea
	for _, a := range proAreaList {
		hit := false
		for _, t := range a.Triggers {
			if seen[t] {
				hit = true
				break
			}
		}
		switch {
		case hit:
			d.Areas = append(d.Areas, proArea{Name: a.Name, Why: a.Why})
		case len(a.Triggers) == 0:
			general = append(general, proArea{Name: a.Name})
		}
	}
	// The areas this code shows first; then the ones every service has.
	d.Areas = append(d.Areas, general...)
	if len(d.Areas) > 6 {
		d.Areas = d.Areas[:6]
	}
	d.Short = fmt.Sprintf("%d community rules applied", n)
	d.Shown = d.Areas
	if len(d.Shown) > 2 {
		d.Shown, d.More = d.Areas[:2], len(d.Areas)-2
	}
	return d
}

func pluralWord(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
