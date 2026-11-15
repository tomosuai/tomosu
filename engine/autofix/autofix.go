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
// and that click is the explicit Accept (CLAUDE.md §6.4c): accepted fixes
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

// Points is the effect in whole percentage points, without its sign.
func (f Factor) Points() int { return int(math.Round(math.Abs(f.Effect) * 100)) }

// Confidence is how sure the engine is that accepting the finding's fix is
// right, from 0 to 1, and why.
type Confidence struct {
	Score   float64  `json:"score"`
	Factors []Factor `json:"factors"`
}

// Band is high, medium or low.
func (c Confidence) Band() string {
	switch {
	case c.Score >= 0.75:
		return "high"
	case c.Score > 0.4:
		return "medium"
	}
	return "low"
}

// Percent is the score in whole percent.
func (c Confidence) Percent() int { return int(math.Round(c.Score * 100)) }

// Explain is the score and its factors in one line, for a tooltip.
func (c Confidence) Explain() string {
	parts := make([]string, 0, len(c.Factors))
	for _, f := range c.Factors {
		sign := "+"
		if !f.Up() {
			sign = "−"
		}
		parts = append(parts, fmt.Sprintf("%s%d %s", sign, f.Points(), f.Label))
	}
	return fmt.Sprintf("Confidence %d%%: %s", c.Percent(), strings.Join(parts, " · "))
}

// base is where every score starts.
const base = 0.5

// Score rates a finding. It uses only facts shown to the user already.
func Score(f finding.Finding, h History) Confidence {
	c := Confidence{Score: base}
	add := func(effect float64, label string) {
		if effect == 0 {
			return
		}
		c.Score += effect
		c.Factors = append(c.Factors, Factor{Label: label, Effect: effect})
	}
	if f.AISuggested() {
		add(-0.15, "found by "+finding.Agent()+", no rule matched")
	} else {
		add(0.1, "a deterministic rule matched")
	}
	switch {
	case f.Fix.DropIn() && f.Fix.Verified:
		add(0.2, "drop-in fix, verified by your build")
	case f.Fix.DropIn():
		add(0.15, "drop-in fix from the rule's template")
	case f.Fix.HasChange():
		add(0.05, "fix drafted by "+finding.Agent()+" and checked")
	case f.Fix != nil:
		add(-0.1, "guidance only, no code change")
	default:
		add(-0.1, "no fix yet")
	}
	switch {
	case Rewrites(f):
		add(-0.2, "the change rewrites existing lines")
	case f.Fix != nil && f.Fix.BehaviorNote != "":
		add(-0.05, "the fix states a behaviour change")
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
			add(-0.2, finding.Agent()+" doubts it")
		case finding.VerdictFixUnsuitable:
			add(-0.15, finding.Agent()+" says the fix may not suit")
		}
	}
	if n := h.Decided(); n >= 2 {
		rate := float64(h.Accepted) / float64(n)
		add(round2((rate-0.5)*0.3), fmt.Sprintf("your team accepted %d of %d on this rule", h.Accepted, n))
		if h.Reasons["false-positive"] >= 2 {
			add(-0.1, "rejected as a false positive before")
		}
	}
	c.Score = math.Max(0.02, math.Min(0.99, round2(c.Score)))
	return c
}

// Rewrites reports whether the fix is a proposal that rewrites existing
// lines rather than only adding protective code (CLAUDE.md §6.4b). Such a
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
var DefaultPolicy = Policy{AcceptAt: 0.75, RejectAt: 0.25, AgentAcceptFloor: 0.5, AgentRejectCeil: 0.6}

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
	case Rewrites(f):
		d.Reason = "The change rewrites existing lines, so a person should read it."
	case !f.Fix.HasChange() && c.Score >= p.AcceptAt:
		d.Reason = "There is no code change to make; a person should follow the guidance."
	case c.Score >= p.AcceptAt:
		d.Action, d.Reason = Accept, fmt.Sprintf("High confidence (%d%%) and a checked drop-in change.", c.Percent())
	case c.Score <= p.RejectAt && rejectAs(f, h) != "":
		d.Action, d.RejectAs = Reject, rejectAs(f, h)
		d.Reason = fmt.Sprintf("Low confidence (%d%%): %s.", c.Percent(), rejectWords(f, h))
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
		d.Action, d.RejectAs, d.By, d.Reason = Leave, "", "agent", reason
	case Accept:
		switch {
		case !f.Fix.HasChange():
			d.Overruled = "wanted to accept, but there is no code change to accept"
		case Rewrites(f):
			d.Overruled = "wanted to accept, but the change rewrites existing lines"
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
