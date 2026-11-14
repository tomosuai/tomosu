package finding

// How a finding came to be recommended, in the three cases model assist
// routes through (CLAUDE.md §6.4d):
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
	switch {
	case f.AISuggested():
		r.Key, r.Case, r.Label = RouteModelFound, 3, "Model found this"
		r.Detail = "No rule matched this code. The model named the pattern, the engine checked the claim against the indexed facts, and the fix was drafted and verified."
		return r

	case f.Fix != nil && f.Fix.Kind == FixAIDraft:
		r.Key, r.Case, r.Label = RouteModelFix, 2, "Rule found it, model wrote the fix"
		r.Detail = "A rule matched, but its check carries no drop-in fix, so the model drafted one. The draft was verified the same way a template fix is: it parses, compiles and resolves the finding."
		return r

	case f.Fix.DropIn():
		r.Key, r.Case, r.Label = RouteRuleFix, 1, "Rule fix"
		r.Detail = "A rule matched and the fix comes from its check's own template. It does not depend on a model."
		switch r.Verdict {
		case VerdictConfirmed:
			r.Label = "Rule fix · model agrees"
			r.Detail += " The model checked it and agreed."
		case VerdictDoubtful:
			r.Label = "Rule fix · model doubts it"
			r.Detail += " The model doubted it, which lowers its ranking; the finding and its fix are unchanged."
		case VerdictFixUnsuitable:
			r.Label = "Rule fix · model offers another"
			r.Detail += " The model judged this fix a poor match for the code and drafted an alternative; the template fix is left as it was."
		}
		return r

	case f.Fix != nil:
		r.Key, r.Case, r.Label = RouteGuidance, 2, "Guidance only"
		r.Detail = "A rule matched, but no change could be made safely, so this is written guidance."
		if r.Checked {
			r.Detail += " The model tried to draft one and no draft passed verification."
		} else {
			r.Detail += " The model was not asked."
		}
		return r
	}
	r.Key, r.Case, r.Label = RouteRuntimeOnly, 0, "Runtime signal"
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

// RouteName is the plain name of a route key, for a heading or a filter.
var RouteName = map[string]string{
	RouteRuleFix:     "Rule fix",
	RouteModelFix:    "Model-drafted fix",
	RouteGuidance:    "Guidance only",
	RouteModelFound:  "Model found it",
	RouteRuntimeOnly: "Runtime signal",
}
