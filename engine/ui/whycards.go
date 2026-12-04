// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// The "Why" part of a finding's page as cards: what matched, what
// production showed, why it matters, the fix, how confident the engine is
// and the team's track record. Each card leads with one plain line and a
// picture (a meter, ticks, chips); its full reasoning lines sit under
// "More", so nothing from the reasoning trail is lost,
// and the whole trail stays one click away underneath.

import (
	"fmt"
	"math"
	"strings"

	"github.com/tomosuai/tomosu/engine/autofix"
	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/explain"
	"github.com/tomosuai/tomosu/engine/finding"
)

// whyCard is one card.
type whyCard struct {
	Key   string // icon and colour: match, prod, risk, fix, conf, record, agent
	Title string
	Lead  string
	// Note is a quieter second line.
	Note string
	// Muted marks a card whose answer is "nothing yet".
	Muted bool
	Chips []string
	// Meter is a bar from 0 to 100, when the card has one.
	Meter *whyMeter
	// Ticks are checks that passed; Warns are things to look at.
	Ticks, Warns []string
	// Factors are signed reasons (the confidence card).
	Factors []autofix.Factor
	More    []string
}

type whyMeter struct {
	Label   string
	Percent int
	Band    string
}

func meterOf(label string, f float64) *whyMeter {
	p := int(math.Round(f * 100))
	b := "low"
	switch {
	case f >= 0.7:
		b = "high"
	case f >= 0.5:
		b = "medium"
	}
	return &whyMeter{Label: label, Percent: p, Band: b}
}

// stepLines returns the lines of the trail step with this title.
func stepLines(trail []explain.Step, title string) []string {
	for _, st := range trail {
		if st.Title == title || strings.HasPrefix(st.Title, title) {
			return st.Lines
		}
	}
	return nil
}

func whyCards(it *book.Item, trail []explain.Step, conf autofix.Confidence, h autofix.History) []whyCard {
	f := it.Finding
	var out []whyCard

	match := whyCard{Key: "match", Title: "What matched", Lead: firstOr(it.Name, f.CheckID), More: stepLines(trail, "What matched")}
	if f.AISuggested() {
		match.Lead = firstOr(it.Name, "A pattern") + " (found by " + finding.Agent() + ")"
	}
	if f.Location.File != "" {
		loc := fmt.Sprintf("%s:%d", f.Location.File, f.Location.StartLine)
		if f.Location.Symbol != "" {
			loc += " in " + f.Location.Symbol
		}
		match.Chips = append(match.Chips, loc)
	}
	if f.Category != "" {
		match.Chips = append(match.Chips, "category "+f.Category)
	}
	out = append(out, match)

	prod := whyCard{Key: "prod", Title: "Seen in production"}
	prod.More = append(append([]string{}, stepLines(trail, "Runtime evidence")...), stepLines(trail, "How code and production were linked")...)
	if len(f.Evidence) == 0 {
		prod.Lead, prod.Muted = "Not seen in production yet: found in the code alone.", true
	} else {
		e := f.Evidence[0]
		prod.Lead = firstOr(e.Summary, firstOr(e.Subject, "A paired production signal fired on this code."))
		best := 0.0
		method := ""
		for _, x := range f.Evidence {
			if x.LinkMethod != "" && x.Confidence >= best {
				best, method = x.Confidence, string(x.LinkMethod)
			}
		}
		if method != "" {
			prod.Meter = meterOf("Code link · "+method, best)
		}
		for _, c := range []string{e.Service, e.Window, e.Status} {
			if c != "" {
				prod.Chips = append(prod.Chips, c)
			}
		}
		if n := len(f.Evidence); n > 1 {
			prod.Chips = append(prod.Chips, fmt.Sprintf("%d signals", n))
		}
	}
	out = append(out, prod)

	risk := whyCard{Key: "risk", Title: "Why it matters", Lead: firstOr(f.Risk, firstOr(f.Reasoning.WhyItMatters, "No risk is written for this rule yet.")), More: stepLines(trail, "Why it matters")}
	if f.Reasoning.WhyItMatters != "" && f.Reasoning.WhyItMatters != risk.Lead {
		risk.Note = "Prevents: " + f.Reasoning.WhyItMatters
	}
	out = append(out, risk)

	fix := whyCard{Key: "fix", Title: "The fix", More: stepLines(trail, "Why this fix")}
	switch {
	case f.Fix.DropIn():
		fix.Lead = "A drop-in change is ready."
		if f.Fix.Verified {
			fix.Ticks = append(fix.Ticks, "verified by your build and tests")
		}
	case f.Fix.HasChange():
		fix.Lead = "A change drafted by " + finding.Agent() + ", checked like a rule's fix."
	case f.Fix != nil:
		fix.Lead = "Guidance only: " + firstOr(f.Fix.NoDropIn, "there is no safe drop-in change") + "."
	default:
		fix.Lead, fix.Muted = "No fix for this one yet.", true
	}
	if f.Fix != nil {
		fix.Ticks = append(fix.Ticks, f.Fix.Safety...)
		if f.Fix.BehaviorNote != "" {
			fix.Warns = append(fix.Warns, "Behaviour change: "+f.Fix.BehaviorNote)
		}
		if f.Fix.HasChange() && !f.Fix.Verified {
			fix.Warns = append(fix.Warns, "Unverified until your build and tests run with it")
		}
	}
	out = append(out, fix)

	cc := whyCard{Key: "conf", Title: "Confidence", Meter: meterOf("How sure "+finding.Agent()+" is that the problem is real", conf.Score), Factors: conf.Factors, More: stepLines(trail, "Ranking")}
	switch {
	case conf.Band() == "high":
		cc.Lead = "High: the evidence says this problem is real."
	case conf.Band() == "medium":
		cc.Lead = "Medium: likely real; worth a quick look."
	default:
		cc.Lead = "Low: there is a reason to doubt it; check it before accepting."
	}
	if l := conf.FixLabel(); l != "" {
		cc.Lead += " Fix: " + l + " (" + conf.FixNote + ")."
	}
	out = append(out, cc)

	rec := whyCard{Key: "record", Title: "Track record", More: stepLines(trail, "Track record")}
	if n := h.Decided(); n > 0 {
		rec.Lead = fmt.Sprintf("Your team accepted %d of %d on this rule.", h.Accepted, n)
		rec.Meter = meterOf("Accepted", float64(h.Accepted)/float64(n))
		if r := h.TopReason(); r != "" {
			rec.Chips = append(rec.Chips, "most rejected as: "+reasonLabel(r))
		}
	} else {
		rec.Lead, rec.Muted = "No decisions on this rule yet.", true
	}
	out = append(out, rec)

	if m := f.Model; m != nil && (m.Verdict != "" || len(m.Steps) > 0) {
		ag := whyCard{Key: "agent", Title: finding.Agent(), More: stepLines(trail, finding.Agent())}
		switch m.Verdict {
		case finding.VerdictConfirmed:
			ag.Lead = "Verified: it agrees with the rule."
		case finding.VerdictDoubtful:
			ag.Lead = "Doubts it: " + firstOr(m.Reason, "no reason given") + "."
		case finding.VerdictFixUnsuitable:
			ag.Lead = "Says the rule's fix may not suit: " + firstOr(m.Reason, "no reason given") + "."
		default:
			ag.Lead = "Worked on this finding."
		}
		if m.Provider != "" {
			ag.Chips = append(ag.Chips, m.Provider)
		}
		out = append(out, ag)
	}
	return out
}

const whyHTML = `{{define "whyicon"}}<span class="wicon {{.}}" aria-hidden="true"><svg viewBox="0 0 24 24">{{if eq . "match"}}<path d="M8 7l-5 5 5 5M16 7l5 5-5 5"/>{{else if eq . "prod"}}<path d="M3 12h4l3-8 4 16 3-8h4"/>{{else if eq . "risk"}}<path d="M12 3l9 16H3zM12 10v4M12 17h.01"/>{{else if eq . "fix"}}<path d="M14.7 6.3a4 4 0 0 0-5.4 5.4L3 18l3 3 6.3-6.3a4 4 0 0 0 5.4-5.4l-2.5 2.5-2.4-.6-.6-2.4z"/>{{else if eq . "conf"}}<path d="M12 3l7 3v6c0 4.5-3 7.7-7 9-4-1.3-7-4.5-7-9V6z"/><path d="M9 12l2 2 4-4"/>{{else if eq . "record"}}<path d="M4 20V10M10 20V4M16 20v-7M22 20H2"/>{{else}}<path d="M12 3l1.8 4.7L18.5 9.5l-4.7 1.8L12 16l-1.8-4.7L5.5 9.5l4.7-1.8z"/>{{end}}</svg></span>{{end}}
{{define "whycards"}}<div class="whygrid">{{range .}}<section class="wcard w-{{.Key}}{{if .Muted}} muted-card{{end}}">
<header>{{template "whyicon" .Key}}<h3>{{.Title}}</h3></header>
<p class="wlead">{{.Lead}}</p>{{with .Note}}<p class="wnote">{{.}}</p>{{end}}
{{with .Meter}}<div class="wmeter {{.Band}}"><div class="wbar"><span style="width:{{.Percent}}%"></span></div><div class="wml"><span>{{.Label}}</span><b>{{.Percent}}%</b></div></div>{{end}}
{{with .Chips}}<div class="wchips">{{range .}}<span>{{.}}</span>{{end}}</div>{{end}}
{{with .Factors}}<ul class="wfactors">{{range .}}{{if .Base}}<li class="base">Starts from: {{.Label}}</li>{{else}}<li class="{{if .Up}}up{{else}}down{{end}}"><b>{{if .Up}}+{{else}}−{{end}}{{.Points}}</b> {{.Label}}</li>{{end}}{{end}}</ul>{{end}}
{{with .Ticks}}<ul class="wticks">{{range .}}<li>{{.}}</li>{{end}}</ul>{{end}}
{{with .Warns}}<ul class="wwarns">{{range .}}<li>{{.}}</li>{{end}}</ul>{{end}}
{{with .More}}<details class="wmore"><summary>More</summary>{{range .}}<div>{{.}}</div>{{end}}</details>{{end}}
</section>{{end}}</div>{{end}}`
