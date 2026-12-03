// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package autofix is Auto Fix on the Findings page: a confidence score for
// every open finding, and Tomosu Agent's plan for a repository (accept,
// reject or leave each finding for a person).
//
// The score is deterministic: it comes from facts the engine already holds
// about the finding and from what this team decided on the same rule
// before. It never uses a check's detection logic or weight, so it can be
// shown anywhere. With the customer's own model switched on, the agent
// reviews the findings and may change a decision, but only inside the
// guardrails in Guard; without a model the plan comes from the scores
// alone.
//
// A plan changes nothing by itself. A person applies it with one click,
// and that click is the explicit Accept: accepted fixes
// then go into one pull request per repository, which merges only once the
// repository's own checks pass.
package autofix

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/finding"
)

// History is what a team decided before on one rule (one check id).
type History struct {
	Accepted int
	Rejected int
	// Reasons counts the reject reasons.
	Reasons map[string]int
	// Kept and Reverted count this rule's merged fixes still in the code
	// after 14 days, or taken out (free). HeldUp and Regressed count Tomosu
	// cloud's verdicts on them after the deploy (fix safety, paid): better
	// or unchanged, or worse.
	Kept, Reverted    int
	HeldUp, Regressed int
}

// Decided is how many decisions there are.
func (h History) Decided() int { return h.Accepted + h.Rejected }

// TopReason is the most common reject reason, "" when there is none.
func (h History) TopReason() string {
	best, n := "", 0
	for r, c := range h.Reasons {
		if c > n || (c == n && r < best) {
			best, n = r, c
		}
	}
	return best
}

// Factor is one reason the score went up or down.
type Factor struct {
	Label  string  `json:"label"`
	Effect float64 `json:"effect"` // signed, 0..1 scale
}

// Up reports whether the factor raised the score.
func (f Factor) Up() bool { return f.Effect > 0 }

// Base says the factor is where the score started, not a change to it.
func (f Factor) Base() bool { return f.Effect == 0 }

// Points is the effect in whole percentage points, without its sign.
func (f Factor) Points() int { return int(math.Round(math.Abs(f.Effect) * 100)) }

// Confidence is how sure the engine is that the finding is real, from 0 to
// 1, and why; Fix says separately how ready its fix is to apply, because one
// blended number made real problems with a fix to review look like doubtful
// findings.
type Confidence struct {
	Score   float64  `json:"score"`
	Factors []Factor `json:"factors"`
	// Fix is FixReady, FixReview or FixGuidance; FixNote says what to check.
	Fix     string `json:"fix_readiness,omitempty"`
	FixNote string `json:"fix_note,omitempty"`
}

// Fix readiness.
const (
	FixReady    = "ready"    // a checked change that only adds protective code
	FixReview   = "review"   // a change to existing lines or behaviour: read the pull request
	FixGuidance = "guidance" // written advice, no code change
)

// FixLabel is the readiness in words. A fix to review has no tag: its pull
// request is reviewed like any other.
func (c Confidence) FixLabel() string {
	switch c.Fix {
	case FixReady:
		return "Ready to apply"
	case FixGuidance:
		return "Guidance only"
	}
	return ""
}

// Band is high, medium or low.
func (c Confidence) Band() string {
	switch {
	case c.Score >= 0.7:
		return "high"
	case c.Score >= 0.5:
		return "medium"
	}
	return "low"
}

// Percent is the score in whole percent.
func (c Confidence) Percent() int { return int(math.Round(c.Score * 100)) }

// Explain is the score and its factors in one line, for a tooltip.
func (c Confidence) Explain() string {
	parts := make([]string, 0, len(c.Factors)+1)
	for _, f := range c.Factors {
		switch {
		case f.Effect == 0:
			parts = append(parts, "starts from "+f.Label)
		case f.Up():
			parts = append(parts, fmt.Sprintf("+%d %s", f.Points(), f.Label))
		default:
			parts = append(parts, fmt.Sprintf("−%d %s", f.Points(), f.Label))
		}
	}
	if l := c.FixLabel(); l != "" {
		parts = append(parts, "fix: "+strings.ToLower(l))
	}
	return fmt.Sprintf("Confidence %d%%: %s", c.Percent(), strings.Join(parts, " · "))
}

// Where a score starts: a deterministic rule matched, or Tomosu Agent found
// the problem and the engine grounded it against the code.
const (
	baseRule  = 0.7
	baseAgent = 0.6
)

// Score is how sure the engine is that a finding is real. It rises with
// evidence (production, the agent confirming it, your build verifying the
// fix, your team accepting the rule) and falls only for real doubt (the
// agent doubts it, your team rejected the rule). How ready the fix is
// goes in Fix, not in the score.
func Score(f finding.Finding, h History) Confidence {
	c := Confidence{}
	add := func(effect float64, label string) {
		if effect == 0 {
			return
		}
		c.Score += effect
		c.Factors = append(c.Factors, Factor{Label: label, Effect: effect})
	}
	if f.AISuggested() {
		c.Score = baseAgent
		c.Factors = append(c.Factors, Factor{Label: "found by " + finding.Agent() + " and checked against the code", Effect: 0})
	} else {
		c.Score = baseRule
		c.Factors = append(c.Factors, Factor{Label: "a deterministic rule matched", Effect: 0})
	}
	if f.Fix != nil && f.Fix.HasChange() && f.Fix.Verified {
		add(0.05, "fix verified by your build")
	}
	if f.Origin == finding.OriginBoth {
		add(0.08, "seen in production")
	}
	if stillFiring(f) {
		add(0.04, "still firing in production")
	}
	if best := linkConfidence(f); best >= 0.8 {
		add(0.04, fmt.Sprintf("code linked to production at %d%%", int(math.Round(best*100))))
	} else if best > 0 && best < 0.5 {
		add(-0.04, fmt.Sprintf("weak link to production (%d%%)", int(math.Round(best*100))))
	}
	if m := f.Model; m != nil {
		switch m.Verdict {
		case finding.VerdictConfirmed:
			add(0.1, finding.Agent()+" verified it")
		case finding.VerdictDoubtful:
			add(-0.25, finding.Agent()+" doubts it")
		}
	}
	if n := h.Decided(); n >= 2 {
		rate := float64(h.Accepted) / float64(n)
		add(round2((rate-0.5)*0.6), fmt.Sprintf("your team accepted %d of %d on this rule", h.Accepted, n))
		if h.Reasons["false-positive"] >= 2 {
			add(-0.1, "rejected as a false positive before")
		}
	}
	// Fixes from this rule held up in production (fix safety): the paid
	// verdicts when there are any, else the team's own kept and reverted
	// record.
	switch n := h.HeldUp + h.Regressed; {
	case n >= 1:
		add(round2((float64(h.HeldUp)/float64(n)-0.5)*0.2), fmt.Sprintf("%d of %d fixes from this rule held up in production", h.HeldUp, n))
	case h.Kept+h.Reverted >= 2:
		k := h.Kept + h.Reverted
		add(round2((float64(h.Kept)/float64(k)-0.5)*0.1), fmt.Sprintf("%d of %d fixes from this rule were kept", h.Kept, k))
	}
	c.Score = math.Max(0.02, math.Min(0.99, round2(c.Score)))
	c.Fix, c.FixNote = readiness(f)
	return c
}

func readinessOf(f finding.Finding) string { r, _ := readiness(f); return r }

// readiness says how ready a finding's fix is to apply, and what to check.
func readiness(f finding.Finding) (string, string) {
	switch {
	case f.Fix == nil || !f.Fix.HasChange():
		return FixGuidance, "no code change to apply; follow the guidance"
	case Rewrites(f):
		return FixReview, "the change rewrites existing lines"
	case f.Fix.BehaviorNote != "":
		return FixReview, f.Fix.BehaviorNote
	case f.Fix.Kind == finding.FixAIDraft:
		return FixReview, "drafted by " + finding.Agent() + "; check the pull request"
	}
	return FixReady, "a checked change that only adds protective code"
}

// Rewrites reports whether the fix is a proposal that rewrites existing
// lines rather than only adding protective code. Such a
// change is never accepted by Auto Fix: a person reads it first. A rule's
// own template fix only adds code; its stated behaviour change (for
// example "retries are spaced out") is the protection itself.
func Rewrites(f finding.Finding) bool {
	return f.Fix != nil && strings.Contains(f.Fix.BehaviorNote, "rewrites existing lines")
}

func stillFiring(f finding.Finding) bool {
	for _, e := range f.Evidence {
		if e.Status == "active" {
			return true
		}
	}
	return false
}

func linkConfidence(f finding.Finding) float64 {
	best := 0.0
	for _, e := range f.Evidence {
		if e.LinkMethod != "" && e.Confidence > best {
			best = e.Confidence
		}
	}
	return best
}

func round2(x float64) float64 { return math.Round(x*100) / 100 }

// Actions an Auto Fix plan takes.
const (
	Accept = "accept"
	Reject = "reject"
	Leave  = "leave"
)

// Policy holds the thresholds the plan uses.
type Policy struct {
	// AcceptAt is the lowest score accepted from the score alone.
	AcceptAt float64
	// RejectAt is the highest score rejected from the score alone.
	RejectAt float64
	// AgentAcceptFloor is the lowest score the agent may accept.
	AgentAcceptFloor float64
	// AgentRejectCeil is the highest score the agent may reject.
	AgentRejectCeil float64
}

// DefaultPolicy is the policy used unless one is set.
// Every finding at 50% or more with a code change is accepted by default,
// whatever its severity or origin, fixes to review included: nothing applies until a person presses Apply plan, and the
// pull request still has to pass the repository's checks. Rejects need a
// concrete reason and a score under 50%.
var DefaultPolicy = Policy{AcceptAt: 0.5, RejectAt: 0.49, AgentAcceptFloor: 0.5, AgentRejectCeil: 0.49}

// Decision is the plan for one finding.
type Decision struct {
	FindingID  string     `json:"finding_id"`
	Action     string     `json:"action"`
	Reason     string     `json:"reason"`
	RejectAs   string     `json:"reject_reason,omitempty"`
	By         string     `json:"by"` // "score" or "agent"
	Confidence Confidence `json:"confidence"`
	// Overruled says the agent wanted another action that the guardrails
	// did not allow, in words.
	Overruled string `json:"overruled,omitempty"`
}

// ByScore decides from the score alone.
func ByScore(f finding.Finding, c Confidence, h History, p Policy) Decision {
	d := Decision{FindingID: f.ID, Action: Leave, By: "score", Confidence: c}
	switch {
	case c.Score <= p.RejectAt && rejectAs(f, h) != "":
		d.Action, d.RejectAs = Reject, rejectAs(f, h)
		d.Reason = fmt.Sprintf("Confidence %d%%: %s.", c.Percent(), rejectWords(f, h))
	case !f.Fix.HasChange():
		d.Reason = "There is no code change to make; follow the guidance."
	case c.Score >= p.AcceptAt && readinessOf(f) == FixReview:
		_, note := readiness(f)
		d.Action, d.Reason = Accept, fmt.Sprintf("Confidence %d%%. The fix needs your review: %s.", c.Percent(), strings.TrimSuffix(note, "."))
	case c.Score >= p.AcceptAt:
		d.Action, d.Reason = Accept, fmt.Sprintf("Confidence %d%% and a checked change that only adds protective code.", c.Percent())
	default:
		d.Reason = fmt.Sprintf("Confidence %d%% is not enough to decide without a person.", c.Percent())
	}
	return d
}

// rejectAs is the reason a low-confidence finding would be rejected with,
// "" when there is no concrete one (then it is left for a person).
func rejectAs(f finding.Finding, h History) string {
	if f.Model != nil && f.Model.Verdict == finding.VerdictDoubtful {
		return "false-positive"
	}
	if h.Rejected >= 2 && h.Rejected > h.Accepted {
		if r := h.TopReason(); r != "" {
			return r
		}
		return "not-applicable"
	}
	return ""
}

func rejectWords(f finding.Finding, h History) string {
	if f.Model != nil && f.Model.Verdict == finding.VerdictDoubtful {
		w := finding.Agent() + " doubts this finding"
		if f.Model.Reason != "" {
			w += " (" + f.Model.Reason + ")"
		}
		return w
	}
	return fmt.Sprintf("your team rejected this rule %d of %d times", h.Rejected, h.Decided())
}

// AgentCall is what the model proposed for one finding.
type AgentCall struct {
	Action   string
	Reason   string
	RejectAs string
}

// Guard applies the agent's call within the guardrails and returns the
// final decision. The agent may:
//   - accept only a checked code change that only adds protective code,
//     with a score of at least AgentAcceptFloor;
//   - reject only with one of the fixed reasons, with a score of at most
//     AgentRejectCeil;
//   - always leave a finding for a person.
//
// Otherwise the score's own decision stands, and Overruled says why.
func Guard(f finding.Finding, byScore Decision, call AgentCall, valid func(string) bool, p Policy) Decision {
	d := byScore
	reason := strings.TrimSpace(call.Reason)
	if reason == "" {
		reason = "No reason given."
	}
	c := byScore.Confidence
	switch call.Action {
	case Leave:
		if byScore.Action == Accept {
			// Accepted by default at this confidence; the
			// agent's caution goes with it for the pull request's reviewer.
			d.Reason = byScore.Reason + " " + finding.Agent() + " says: " + reason
			break
		}
		d.Action, d.RejectAs, d.By, d.Reason = Leave, "", "agent", reason
	case Accept:
		switch {
		case !f.Fix.HasChange():
			d.Overruled = "wanted to accept, but there is no code change to accept"
		case c.Score < p.AgentAcceptFloor:
			d.Overruled = fmt.Sprintf("wanted to accept, but confidence %d%% is under %d%%", c.Percent(), int(p.AgentAcceptFloor*100))
		default:
			d.Action, d.RejectAs, d.By, d.Reason = Accept, "", "agent", reason
		}
	case Reject:
		as := call.RejectAs
		switch {
		case as == "" || !valid(as):
			d.Overruled = "wanted to reject without one of the fixed reasons"
		case c.Score > p.AgentRejectCeil:
			d.Overruled = fmt.Sprintf("wanted to reject, but confidence %d%% is over %d%%", c.Percent(), int(p.AgentRejectCeil*100))
		default:
			d.Action, d.RejectAs, d.By, d.Reason = Reject, as, "agent", reason
		}
	default:
		d.Overruled = "gave no usable answer"
	}
	if d.Overruled != "" && d.Action != Leave && d.Action != call.Action {
		// The agent disagreed with the score and could not have its way:
		// neither side decides, a person does.
		d.Action, d.RejectAs, d.By = Leave, "", "agent"
		d.Reason = "The score alone would " + byScore.Action + " this, but " + finding.Agent() + " disagreed."
	}
	return d
}

// Summary counts a plan's actions.
type Summary struct{ Accept, Reject, Leave int }

// Summarize counts the decisions.
func Summarize(ds []Decision) Summary {
	var s Summary
	for _, d := range ds {
		switch d.Action {
		case Accept:
			s.Accept++
		case Reject:
			s.Reject++
		default:
			s.Leave++
		}
	}
	return s
}

// Order sorts decisions: accept, reject, leave; most confident first.
func Order(ds []Decision) {
	rank := map[string]int{Accept: 0, Reject: 1, Leave: 2}
	sort.SliceStable(ds, func(i, j int) bool {
		if rank[ds[i].Action] != rank[ds[j].Action] {
			return rank[ds[i].Action] < rank[ds[j].Action]
		}
		return ds[i].Confidence.Score > ds[j].Confidence.Score
	})
}
