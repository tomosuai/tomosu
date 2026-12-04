// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package finding

import "testing"

// Every finding says which of the three cases produced it, whether or not a
// model was involved, and a finding stored before model assist existed still
// gets the right label.
func TestRouteOf(t *testing.T) {
	tmpl := &Fix{Kind: FixTemplate, Patch: "--- a\n+++ b\n"}
	for _, tc := range []struct {
		name    string
		f       Finding
		key     string
		kase    int
		label   string
		checked bool
	}{
		{"rule with a template fix, model not asked",
			Finding{CheckID: "01.x", Fix: tmpl}, RouteRuleFix, 1, "Rule Passed with Code Fix", false},
		{"rule fix the model agreed with",
			Finding{CheckID: "01.x", Fix: tmpl, Model: &ModelNote{Verdict: VerdictConfirmed}},
			RouteRuleFix, 1, "Rule Passed with Code Fix · verified by " + Agent(), true},
		{"rule fix the model doubted",
			Finding{CheckID: "01.x", Fix: tmpl, Model: &ModelNote{Verdict: VerdictDoubtful}},
			RouteRuleFix, 1, "Rule Passed with Code Fix · " + Agent() + " doubts it", true},
		{"rule fix the model would replace",
			Finding{CheckID: "01.x", Fix: tmpl, Model: &ModelNote{Verdict: VerdictFixUnsuitable}},
			RouteRuleFix, 1, "Rule Passed with Code Fix · " + Agent() + " offers another", true},
		{"rule matched, the model wrote the fix",
			Finding{CheckID: "22.x", Fix: &Fix{Kind: FixAIDraft, Patch: "p"}, Model: &ModelNote{}},
			RouteModelFix, 2, "Rule updated by " + Agent(), true},
		{"rule matched, nothing safe to change",
			Finding{CheckID: "14.x", Fix: &Fix{Kind: FixGuidance, Guidance: "do x"}},
			RouteGuidance, 2, "Rule Passed with Guidance", false},
		{"no rule matched",
			Finding{CheckID: AICheckPrefix + "n-plus-one", Fix: &Fix{Kind: FixAIDraft, Patch: "p"}, Model: &ModelNote{}},
			RouteModelFound, 3, "New rule discovered by " + Agent(), true},
		{"runtime signal with no fix",
			Finding{CheckID: "R02.x"}, RouteRuntimeOnly, 0, "Runtime signal", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := RouteOf(tc.f)
			if got.Key != tc.key || got.Case != tc.kase || got.Label != tc.label || got.Checked != tc.checked {
				t.Errorf("RouteOf = %+v, want key %q case %d label %q checked %v",
					got, tc.key, tc.kase, tc.label, tc.checked)
			}
			if got.Detail == "" {
				t.Error("every route needs a sentence explaining it")
			}
			if RouteName[got.Key] == "" {
				t.Errorf("route %q has no plain name", got.Key)
			}
		})
	}
}

// Guidance says whether the model was asked, because "no fix" means
// something different when nobody looked.
func TestGuidanceSaysWhetherTheModelTried(t *testing.T) {
	asked := RouteOf(Finding{CheckID: "14.x", Fix: &Fix{Kind: FixGuidance}, Model: &ModelNote{}})
	notAsked := RouteOf(Finding{CheckID: "14.x", Fix: &Fix{Kind: FixGuidance}})
	if asked.Detail == notAsked.Detail {
		t.Error("guidance must read differently when the model was asked")
	}
}

func TestRouteCounts(t *testing.T) {
	fs := []Finding{
		{CheckID: "01.x", Fix: &Fix{Kind: FixTemplate, Patch: "p"}},
		{CheckID: "02.x", Fix: &Fix{Kind: FixTemplate, Patch: "p"}},
		{CheckID: "14.x", Fix: &Fix{Kind: FixGuidance}},
		{CheckID: AICheckPrefix + "x", Fix: &Fix{Kind: FixAIDraft, Patch: "p"}},
	}
	got := RouteCounts(fs)
	if got[RouteRuleFix] != 2 || got[RouteGuidance] != 1 || got[RouteModelFound] != 1 {
		t.Errorf("counts = %v", got)
	}
	if _, ok := got[RouteModelFix]; ok {
		t.Error("a route with no findings must not be counted")
	}
}
