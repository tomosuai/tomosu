// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package autofix

import (
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/finding"
)

func dropIn() *finding.Fix {
	return &finding.Fix{Kind: finding.FixTemplate, Patch: "--- a\n+++ b\n", Safety: []string{"parses"}}
}

func TestScoreRewardsCheckedChangesAndProduction(t *testing.T) {
	plain := finding.Finding{ID: "a", CheckID: "01.x", Fix: &finding.Fix{Kind: finding.FixGuidance, Guidance: "do it"}}
	strong := finding.Finding{ID: "b", CheckID: "01.x", Fix: dropIn(), Origin: finding.OriginBoth,
		Evidence: []finding.Evidence{{LinkMethod: "trace-span", Confidence: 0.9}}, Model: &finding.ModelNote{Verdict: finding.VerdictConfirmed}}
	ps, ss := Score(plain, History{}), Score(strong, History{})
	if ss.Score <= ps.Score {
		t.Fatalf("a verified, production-linked drop-in fix (%v) must outscore guidance (%v)", ss.Score, ps.Score)
	}
	if ss.Band() != "high" || ss.Score > 0.99 {
		t.Fatalf("strong finding: %v %s", ss.Score, ss.Band())
	}
	if !strings.Contains(ss.Explain(), "seen in production") {
		t.Fatalf("the tooltip names its reasons: %s", ss.Explain())
	}
}

func TestScoreLearnsFromTheTeam(t *testing.T) {
	f := finding.Finding{ID: "a", CheckID: "01.x", Fix: dropIn()}
	liked := Score(f, History{Accepted: 5, Rejected: 0})
	disliked := Score(f, History{Accepted: 0, Rejected: 5, Reasons: map[string]int{"false-positive": 5}})
	if liked.Score <= disliked.Score {
		t.Fatalf("team history must move the score: %v vs %v", liked.Score, disliked.Score)
	}
}

// At 50% or more every finding with a code change is accepted by default,
// fixes to review included; guidance never is.
func TestByScoreAcceptsAtFiftyPercentButNeverGuidance(t *testing.T) {
	p := DefaultPolicy
	beh := dropIn()
	beh.Kind = finding.FixAIDraft
	beh.BehaviorNote = "The draft rewrites existing lines, not only adds code; review the behavior change."
	f := finding.Finding{ID: "a", CheckID: "01.x", Fix: beh, Origin: finding.OriginBoth}
	if d := ByScore(f, Confidence{Score: 0.95}, History{}, p); d.Action != Accept || !strings.Contains(d.Reason, "needs your review") {
		t.Fatalf("a draft that rewrites lines: %+v", d)
	}
	if d := ByScore(f, Confidence{Score: 0.5}, History{}, p); d.Action != Accept {
		t.Fatalf("at 50%%: %s", d.Action)
	}
	if d := ByScore(f, Confidence{Score: 0.45}, History{}, p); d.Action != Leave {
		t.Fatalf("under 50%% with no reason to reject: %s", d.Action)
	}
	g := finding.Finding{ID: "b", CheckID: "01.x", Fix: &finding.Fix{Kind: finding.FixGuidance}}
	if d := ByScore(g, Confidence{Score: 0.95}, History{}, p); d.Action != Leave {
		t.Fatalf("guidance: %s", d.Action)
	}
	ok := finding.Finding{ID: "c", CheckID: "01.x", Fix: dropIn()}
	ok.Fix.BehaviorNote = "Retries are spaced out." // a rule's stated, protective change
	if d := ByScore(ok, Confidence{Score: 0.8}, History{}, p); d.Action != Accept {
		t.Fatalf("checked drop-in at 80%%: %s", d.Action)
	}
}

func TestByScoreRejectsOnlyWithAConcreteReason(t *testing.T) {
	p := DefaultPolicy
	f := finding.Finding{ID: "a", CheckID: "01.x", Fix: dropIn()}
	if d := ByScore(f, Confidence{Score: 0.1}, History{}, p); d.Action != Leave {
		t.Fatalf("low score alone is not a reason to reject: %s", d.Action)
	}
	f.Model = &finding.ModelNote{Verdict: finding.VerdictDoubtful, Reason: "handled by the caller"}
	d := ByScore(f, Confidence{Score: 0.1}, History{}, p)
	if d.Action != Reject || d.RejectAs != "false-positive" {
		t.Fatalf("doubted and low: %+v", d)
	}
}

// The confidence says how sure the engine is the problem is real; how ready
// the fix is goes beside it. A real problem with a fix to review is not a
// doubtful finding.
func TestConfidenceIsAboutTheProblemNotTheFix(t *testing.T) {
	draft := &finding.Fix{Kind: finding.FixAIDraft, Patch: "--- a\n+++ b\n", BehaviorNote: "The draft rewrites existing lines, not only adds code; review the behavior change."}
	agent := finding.Finding{ID: "a", CheckID: finding.AICheckPrefix + "21", Fix: draft}
	c := Score(agent, History{})
	if c.Score < 0.5 || c.Fix != FixReview || c.FixLabel() != "" {
		t.Fatalf("an agent finding with a draft to review: %+v", c)
	}
	rule := Score(finding.Finding{ID: "b", CheckID: "01.x", Fix: dropIn()}, History{})
	if rule.Score < 0.7 || rule.Fix != FixReady || rule.Band() != "high" {
		t.Fatalf("a rule with a drop-in fix: %+v", rule)
	}
	doubted := Score(finding.Finding{ID: "c", CheckID: "01.x", Fix: dropIn(), Model: &finding.ModelNote{Verdict: finding.VerdictDoubtful}}, History{})
	if doubted.Score >= 0.5 || doubted.Band() != "low" {
		t.Fatalf("real doubt still lowers it: %+v", doubted)
	}
	if g := Score(finding.Finding{ID: "d", CheckID: "01.x", Fix: &finding.Fix{Kind: finding.FixGuidance}}, History{}); g.Fix != FixGuidance {
		t.Fatalf("guidance: %+v", g)
	}
	// The team rejecting a rule pulls it under 50%.
	if h := Score(finding.Finding{ID: "e", CheckID: "01.x", Fix: dropIn()}, History{Rejected: 2}); h.Score >= 0.5 {
		t.Fatalf("rejected twice: %v", h.Score)
	}
}

func valid(r string) bool { return r == "false-positive" || r == "not-applicable" }

func TestGuardKeepsTheAgentInsideTheRails(t *testing.T) {
	p := DefaultPolicy
	f := finding.Finding{ID: "a", CheckID: "01.x", Fix: &finding.Fix{Kind: finding.FixGuidance}}
	base := Decision{FindingID: "a", Action: Leave, Confidence: Confidence{Score: 0.9}}
	if d := Guard(f, base, AgentCall{Action: Accept, Reason: "looks fine"}, valid, p); d.Action != Leave || d.Overruled == "" {
		t.Fatalf("no code change to accept: %+v", d)
	}
	g := finding.Finding{ID: "b", CheckID: "01.x", Fix: dropIn()}
	low := Decision{FindingID: "b", Action: Leave, Confidence: Confidence{Score: 0.3}}
	if d := Guard(g, low, AgentCall{Action: Accept, Reason: "x"}, valid, p); d.Action != Leave {
		t.Fatalf("accept under the floor: %+v", d)
	}
	mid := Decision{FindingID: "b", Action: Leave, Confidence: Confidence{Score: 0.6}}
	if d := Guard(g, mid, AgentCall{Action: Accept, Reason: "real and safe"}, valid, p); d.Action != Accept || d.By != "agent" {
		t.Fatalf("accept inside the rails: %+v", d)
	}
	if d := Guard(g, mid, AgentCall{Action: Reject, RejectAs: "made-up"}, valid, p); d.Action != Leave || d.Overruled == "" {
		t.Fatalf("reject without a fixed reason: %+v", d)
	}
	hi := Decision{FindingID: "b", Action: Accept, Confidence: Confidence{Score: 0.9}}
	if d := Guard(g, hi, AgentCall{Action: Reject, RejectAs: "false-positive"}, valid, p); d.Action != Leave {
		t.Fatalf("the agent disagreeing with a confident score leaves it for a person: %+v", d)
	}
	// The agent's caution does not untick a finding accepted by default; it
	// goes with it for the reviewer.
	if d := Guard(g, hi, AgentCall{Action: Leave, Reason: "unsure about the caller"}, valid, p); d.Action != Accept || !strings.Contains(d.Reason, "unsure about the caller") {
		t.Fatalf("leave on a default accept: %+v", d)
	}
	if d := Guard(g, mid, AgentCall{Action: Leave, Reason: "unsure"}, valid, p); d.Action != Leave {
		t.Fatalf("leave is allowed when nothing was accepted: %+v", d)
	}
}

func TestOrderAndSummary(t *testing.T) {
	ds := []Decision{{Action: Leave}, {Action: Accept, Confidence: Confidence{Score: .8}}, {Action: Reject}, {Action: Accept, Confidence: Confidence{Score: .9}}}
	Order(ds)
	if ds[0].Confidence.Score != .9 || ds[2].Action != Reject || ds[3].Action != Leave {
		t.Fatalf("order: %+v", ds)
	}
	if s := Summarize(ds); s.Accept != 2 || s.Reject != 1 || s.Leave != 1 {
		t.Fatalf("summary: %+v", s)
	}
}

// Fixes from a rule that held up in production raise its findings'
// confidence; regressions lower it. Without verdicts, the team's kept and
// reverted record counts, more lightly.
func TestHeldUpInProduction(t *testing.T) {
	f := finding.Finding{CheckID: "01.x", Origin: finding.OriginPreMerge}
	base := Score(f, History{}).Score
	if up := Score(f, History{HeldUp: 3}).Score; up <= base {
		t.Errorf("held up: %v vs %v", up, base)
	}
	if down := Score(f, History{Regressed: 2}).Score; down >= base {
		t.Errorf("regressed: %v vs %v", down, base)
	}
	if kept := Score(f, History{Kept: 4}).Score; kept <= base || kept >= Score(f, History{HeldUp: 4}).Score {
		t.Errorf("kept: %v", kept)
	}
	if one := Score(f, History{Kept: 1}).Score; one != base {
		t.Errorf("a single kept fix is not a record yet: %v", one)
	}
}
