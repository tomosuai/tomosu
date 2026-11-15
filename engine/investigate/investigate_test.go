package investigate

import (
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/rules"
)

// fn is a function site; calls are "file:qualname" keys of functions it calls.
func fn(name string, line, end int, calls ...string) indexer.Site {
	var cl []any
	for _, c := range calls {
		cl = append(cl, c)
	}
	return indexer.Site{Kind: indexer.SiteFunction, Line: line, EndLine: end, Symbol: name,
		Facts: map[string]any{"qualname": name, "calls_local": cl}}
}

func call(in string, line int, callee string) indexer.Site {
	return indexer.Site{Kind: indexer.SiteCall, Line: line, EndLine: line, Symbol: in, Facts: map[string]any{"callee": callee}}
}

// shop: checkout (handler) calls charge, which calls the payments API.
// report is unrelated.
func shop(commit, chargeCallee string) *indexer.Index {
	return &indexer.Index{Repo: "acme/shop", Commit: commit, Files: []indexer.File{
		{Path: "app.py", SHA256: commit + chargeCallee, Sites: []indexer.Site{
			fn("checkout", 10, 20, "pay.py:charge"),
			call("checkout", 12, "charge"),
			fn("report", 30, 40),
		}},
		{Path: "pay.py", SHA256: "p-" + chargeCallee, Sites: []indexer.Site{
			fn("charge", 5, 15),
			call("charge", 7, chargeCallee),
		}},
	}}
}

func runtimeFinding(id, check, category string, clues ...finding.Clue) finding.Finding {
	return finding.Finding{ID: id, CheckID: check, Category: category, Origin: finding.OriginRuntime,
		Location:      finding.Location{Repo: "acme/shop", Commit: "c2", File: "app.py", StartLine: 10, Symbol: "checkout"},
		Evidence:      []finding.Evidence{{SignalID: check, Subject: "POST /checkout", Confidence: 0.9, Dependency: "http"}},
		Reasoning:     finding.Reasoning{WhyThisFix: "Add timeouts and a circuit breaker on the failing dependency."},
		Investigation: &finding.Investigation{Clues: clues}}
}

func ruleFinding(id, check, category, file, symbol string, line int, fix *finding.Fix, deps ...string) finding.Finding {
	return finding.Finding{ID: id, CheckID: check, Category: category, Origin: finding.OriginPreMerge, Weight: 0.6,
		Location: finding.Location{Repo: "acme/shop", Commit: "c2", File: file, StartLine: line, Symbol: symbol}, Fix: fix, Dependencies: deps}
}

var template = &finding.Fix{Kind: finding.FixTemplate, Patch: "--- a\n+++ b\n"}

func input(fs ...finding.Finding) Input {
	return Input{
		Findings: fs,
		Checks: map[string]*rules.Check{
			"01.external-call-timeouts": {ID: "01.external-call-timeouts", PairsWith: []string{"R11.calls-timing-out"}},
		},
		Categories: map[string]rules.Category{"R11": {ID: "R11", Investigates: []string{"01", "22"}}},
		Indexes: func(repo, commit string) (*indexer.Index, *indexer.Index) {
			return shop("c2", "requests.post"), shop("c1", "requests.post")
		},
	}
}

func byID(fs []finding.Finding) map[string]finding.Finding {
	m := map[string]finding.Finding{}
	for _, f := range fs {
		m[f.ID] = f
	}
	return m
}

// The signal fires on the handler, but the rule finding is in the function
// it calls: the investigation follows the call graph and routes the signal
// there, as Pre-merge + Runtime with the rule's fix.
func TestRoutesSignalToRuleFindingDownTheCallGraph(t *testing.T) {
	rt := runtimeFinding("r1", "R11.dependency-error-share", "R11",
		finding.Clue{Kind: finding.ClueLinked, File: "app.py", Line: 10, Symbol: "checkout", Weight: 0.9, Detail: "where POST /checkout is handled"})
	pre := ruleFinding("p1", "01.retry-backoff", "01", "pay.py", "charge", 7, template, "http")
	other := ruleFinding("p2", "13.n-plus-one", "13", "app.py", "report", 32, template)
	out := byID(Run(input(rt, pre, other)))
	if _, ok := out["r1"]; ok {
		t.Fatal("the runtime finding should be absorbed by its cause")
	}
	got := out["p1"]
	if got.Origin != finding.OriginBoth {
		t.Fatalf("origin = %s, want Pre-merge + Runtime", got.Origin)
	}
	if got.Investigation == nil || !strings.Contains(got.Investigation.Cause, "Cause 1 of 1") || !strings.Contains(got.Investigation.Cause, "called from checkout") {
		t.Fatalf("cause = %+v", got.Investigation)
	}
	if len(got.Evidence) != 1 || !strings.HasPrefix(got.Evidence[0].LinkDetail, "runtime investigation:") {
		t.Fatalf("evidence = %+v", got.Evidence)
	}
	if !got.Fix.DropIn() {
		t.Fatal("the rule's fix must be kept")
	}
	if out["p2"].Origin != finding.OriginPreMerge {
		t.Fatal("a finding in unrelated code must not be routed to")
	}
}

// Rule findings in any category can be the cause; pairing and related
// categories only rank them.
func TestRanksPairedAndRelatedCategoriesAboveOthers(t *testing.T) {
	rt := runtimeFinding("r1", "R11.calls-timing-out", "R11",
		finding.Clue{Kind: finding.ClueLinked, File: "pay.py", Line: 7, Symbol: "charge", Weight: 1, Detail: "where the call is made"})
	any := ruleFinding("a", "18.lock-held-across-await", "18", "pay.py", "charge", 9, template)
	related := ruleFinding("b", "22.retry-repeats-one-time-action", "22", "pay.py", "charge", 8, template)
	paired := ruleFinding("c", "01.external-call-timeouts", "01", "pay.py", "charge", 7, template)
	out := Run(input(rt, any, related, paired))
	want := map[string]string{"c": "Cause 1 of 3", "b": "Cause 2 of 3", "a": "Cause 3 of 3"}
	for _, f := range out {
		if w, ok := want[f.ID]; ok && (f.Investigation == nil || !strings.HasPrefix(f.Investigation.Cause, w)) {
			t.Errorf("%s: cause = %+v, want %q", f.ID, f.Investigation, w)
		}
	}
}

// With no rule finding at any suspect the signal stays Runtime, with its
// suspects and written guidance.
func TestUnexplainedSignalKeepsSuspectsAndGuidance(t *testing.T) {
	rt := runtimeFinding("r1", "R11.dependency-error-share", "R11",
		finding.Clue{Kind: finding.ClueLinked, File: "app.py", Line: 10, Symbol: "checkout", Weight: 0.9, Detail: "where POST /checkout is handled"},
		finding.Clue{Kind: finding.ClueException, File: "pay.py", Line: 7, Symbol: "charge", Weight: 0.8, Detail: "raised TimeoutError (12 times)"})
	out := Run(input(rt))
	if len(out) != 1 || out[0].Origin != finding.OriginRuntime {
		t.Fatalf("out = %+v", out)
	}
	inv := out[0].Investigation
	if inv == nil || len(inv.Suspects) != 2 || inv.Suspects[0].Symbol != "charge" || inv.Suspects[0].Score != 1 {
		t.Fatalf("suspects = %+v", inv)
	}
	if f := out[0].Fix; f == nil || f.Kind != finding.FixGuidance || f.Guidance == "" || !strings.Contains(f.NoDropIn, "no rule matched") {
		t.Fatalf("fix = %+v", out[0].Fix)
	}
	if r := finding.RouteOf(out[0]); r.Key != finding.RouteGuidance {
		t.Fatalf("route = %s, want guidance", r.Key)
	}
}

// Code changed since the previous deploy ranks higher, and the finding says
// what changed.
func TestChangedCodeRanksHigher(t *testing.T) {
	in := input()
	in.Indexes = func(repo, commit string) (*indexer.Index, *indexer.Index) {
		return shop("c2", "requests.post"), shop("c1", "httpx.post") // charge changed
	}
	// Unchanged, report (0.5) would outrank charge (0.4).
	rt := runtimeFinding("r1", "R02.p99-far-slower", "R02",
		finding.Clue{Kind: finding.ClueLog, File: "app.py", Line: 31, Symbol: "report", Weight: 0.5, Detail: "logged warning \"slow\""},
		finding.Clue{Kind: finding.ClueCall, File: "pay.py", Line: 7, Symbol: "charge", Weight: 0.4, Detail: "calls payments"})
	in.Findings = []finding.Finding{rt}
	out := Run(in)
	inv := out[0].Investigation
	if inv.Suspects[0].Symbol != "charge" {
		t.Fatalf("the changed callee should rank first: %+v", inv.Suspects)
	}
	if !strings.Contains(inv.Changes, "1 function(s) changed") {
		t.Fatalf("changes = %q", inv.Changes)
	}
	var said bool
	for _, w := range inv.Suspects[0].Why {
		said = said || strings.Contains(w, "changed since the previous deploy")
	}
	if !said {
		t.Fatalf("why = %v", inv.Suspects[0].Why)
	}
}

// Without an index the clues still name suspects, and a weak link to a rule
// finding in an unrelated category is not taken as the cause.
func TestThresholdAndNoIndex(t *testing.T) {
	in := input()
	in.Indexes = func(repo, commit string) (*indexer.Index, *indexer.Index) { return nil, nil }
	rt := runtimeFinding("r1", "R02.extreme-tail", "R02",
		finding.Clue{Kind: finding.ClueLinked, File: "app.py", Line: 10, Symbol: "checkout", Weight: 0.9, Detail: "where it is handled"},
		finding.Clue{Kind: finding.ClueLog, File: "app.py", Line: 31, Symbol: "report", Weight: 0.2, Detail: "logged warning"})
	weak := ruleFinding("w", "13.n-plus-one", "13", "app.py", "report", 32, template)
	in.Findings = []finding.Finding{rt, weak}
	out := byID(Run(in))
	if out["w"].Origin != finding.OriginPreMerge {
		t.Fatalf("a weakly pointed-at finding in an unrelated category was routed to: %+v", out["w"].Investigation)
	}
	if out["r1"].Investigation == nil || len(out["r1"].Investigation.Suspects) != 2 {
		t.Fatalf("suspects = %+v", out["r1"].Investigation)
	}
}
