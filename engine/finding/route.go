// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package finding

import "github.com/tomosuai/tomosu/engine/internal/brand"

// How a finding came to be recommended, in the three cases model assist
// routes through:
//
//	1. a rule matched and its check has a fix          -> the model checks it
//	2. a rule matched and its check has no fix         -> the model drafts one
//	3. no rule matched                                 -> the model finds the
//	                                                      pattern and drafts
//
// Every surface shows the same short label, so a reader can tell at a glance
// which of the three produced what they are looking at, and whether a model
// was involved at all. The label is derived from the finding itself, so it
// stays true for findings stored before this existed.

// Route keys. They are stable: counts, filters and the labels on every page
// are keyed by them.
const (
	RouteRuleFix     = "rule-fix"    // case 1: rule matched, drop-in fix from its template
	RouteModelFix    = "model-fix"   // case 2: rule matched, the model drafted the fix
	RouteGuidance    = "guidance"    // case 1 or 2 with no safe drop-in change
	RouteModelFound  = "model-found" // case 3: no rule matched
	RouteRuntimeOnly = "runtime"     // a runtime signal with no code fix to offer
)

// RouteOrder is the order the keys are shown and counted in.
var RouteOrder = []string{RouteRuleFix, RouteModelFix, RouteGuidance, RouteModelFound, RouteRuntimeOnly}

// Route describes how one finding was produced.
type Route struct {
	// Key is one of the Route* constants.
	Key string
	// Case is 1, 2 or 3 as above; 0 for a runtime-only finding.
	Case int
	// Label is the chip text, kept short enough to sit beside a severity.
	Label string
	// Detail is one sentence, for a tooltip or a line under the chip.
	Detail string
	// Checked says a model looked at this finding, whatever it concluded.
	Checked bool
	// Verdict is the model's verdict when there is one.
	Verdict string
}

// RouteOf says how a finding was produced.
func RouteOf(f Finding) Route {
	m := f.Model
	r := Route{Checked: m != nil}
	if m != nil {
		r.Verdict = m.Verdict
	}
	agent := Agent()
	switch {
	case f.AISuggested():
		r.Key, r.Case, r.Label = RouteModelFound, 3, RouteName[RouteModelFound]
		r.Detail = "No rule matched this code. " + agent + " named the pattern and the engine confirmed it against the indexed code."
		if f.Fix != nil && f.Fix.Kind == FixAIDraft {
			r.Detail += " " + agent + " drafted the fix, and it passed the same checks as a rule's fix."
		}
		return r

	case f.Fix != nil && f.Fix.Kind == FixAIDraft:
		r.Key, r.Case, r.Label = RouteModelFix, 2, RouteName[RouteModelFix]
		r.Detail = "A rule matched but has no ready-made fix, so " + agent + " drafted one. It passed the same checks as a rule's fix."
		return r

	case f.Fix.DropIn():
		r.Key, r.Case, r.Label = RouteRuleFix, 1, RouteName[RouteRuleFix]
		r.Detail = "A rule matched; the fix is the rule's own."
		switch r.Verdict {
		case VerdictConfirmed:
			r.Label = RouteName[RouteRuleFix] + " · verified by " + agent
			r.Detail += " " + agent + " checked it and agrees."
		case VerdictDoubtful:
			r.Label = RouteName[RouteRuleFix] + " · " + agent + " doubts it"
			r.Detail += " " + agent + " doubts it, so it ranks lower; the fix is unchanged."
		case VerdictFixUnsuitable:
			r.Label = RouteName[RouteRuleFix] + " · " + agent + " offers another"
			r.Detail += " " + agent + " judged the fix a poor match and drafted an alternative."
		}
		return r

	case f.Fix != nil:
		r.Key, r.Case, r.Label = RouteGuidance, 2, RouteName[RouteGuidance]
		r.Detail = "A rule matched, but no change could be made safely."
		if r.Checked {
			r.Detail += " " + agent + " tried; no draft passed the checks."
		}
		return r
	}
	r.Key, r.Case, r.Label = RouteRuntimeOnly, 0, RouteName[RouteRuntimeOnly]
	r.Detail = "Seen in production and traced to this code. There is no code change to offer."
	return r
}

// RouteLabel is the chip text for a finding.
func RouteLabel(f Finding) string { return RouteOf(f).Label }

// RouteCounts counts findings by route key, for the summaries each page
// shows. Keys with no findings are left out.
func RouteCounts(fs []Finding) map[string]int {
	out := map[string]int{}
	for _, f := range fs {
		out[RouteOf(f).Key]++
	}
	return out
}

// RouteName is the plain name of a route key, for a heading, a filter or a
// chip; every surface takes the name from here. The two
// Agent groups are the ones a person can contribute once accepted: an
// updated rule (the Agent drafted the fix a rule lacked) and a newly
// discovered rule (no rule matched; the Agent named the pattern).
var RouteName = map[string]string{
	RouteRuleFix:     "Rule Passed with Code Fix",
	RouteModelFix:    "Rule updated by " + Agent(),
	RouteGuidance:    "Rule Passed with Guidance",
	RouteModelFound:  "New rule discovered by " + Agent(),
	RouteRuntimeOnly: "Runtime signal",
}

// Agent is what people see for model assist's work: the product's agent
// ("Tomosu Agent"), not "AI" or "the model".
func Agent() string { return brand.DisplayName + " Agent" }
