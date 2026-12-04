// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package finding defines the recommendation the engine produces.
package finding

import (
	"strings"
	"time"
)

// Origin is the label every recommendation carries.
type Origin string

const (
	// OriginPreMerge: found by a check on the code; no matching runtime signal observed.
	OriginPreMerge Origin = "pre-merge"
	// OriginRuntime: a runtime signal fired and was traced to this code; no pre-merge check matched.
	OriginRuntime Origin = "runtime"
	// OriginBoth: a pre-merge check matched code where its paired runtime signal fired.
	OriginBoth Origin = "pre-merge+runtime"
)

// Label is the human-readable origin shown in every surface.
func (o Origin) Label() string {
	switch o {
	case OriginPreMerge:
		return "Pre-merge review"
	case OriginRuntime:
		return "Runtime"
	case OriginBoth:
		return "Pre-merge + Runtime"
	}
	return string(o)
}

// Rank orders origins: seen-in-production findings first.
func (o Origin) Rank() int {
	switch o {
	case OriginBoth:
		return 0
	case OriginRuntime:
		return 1
	default:
		return 2
	}
}

// LinkMethod says how runtime behaviour was tied to code, in confidence order.
type LinkMethod string

const (
	// LinkTraceSpan: a span, its code.* attributes or its route names the function.
	LinkTraceSpan LinkMethod = "trace-span"
	// LinkStackTrace: a stack frame names the function at the deployed commit.
	LinkStackTrace LinkMethod = "stack-trace"
	// LinkLogTemplate: a log message matches a log statement in the code.
	LinkLogTemplate LinkMethod = "log-template"
	// LinkTimeWindow: only the service, version and time window match; the
	// weakest link, always labelled as such.
	LinkTimeWindow LinkMethod = "time-window"
)

// Location identifies code at a specific commit.
type Location struct {
	Repo      string `json:"repo,omitempty"`
	Commit    string `json:"commit,omitempty"`
	File      string `json:"file"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line,omitempty"`
	Symbol    string `json:"symbol,omitempty"`
	// Branch is set for findings from a scan of a branch other than the
	// one the code index follows (Scan a branch).
	Branch string `json:"branch,omitempty"`
	// Host is "gitlab" or "bitbucket" when the code was read from there
	// (Scan a branch); empty for GitHub and for code indexes.
	Host string `json:"host,omitempty"`
}

// Evidence is redacted runtime evidence (templates and aggregates, never raw lines).
type Evidence struct {
	SignalID   string     `json:"signal_id"`
	Summary    string     `json:"summary"`
	Service    string     `json:"service,omitempty"`
	Version    string     `json:"version,omitempty"`
	Instances  int        `json:"instances,omitempty"`
	FirstSeen  time.Time  `json:"first_seen,omitempty"`
	LastSeen   time.Time  `json:"last_seen,omitempty"`
	LinkMethod LinkMethod `json:"link_method,omitempty"`
	// Confidence of the code link, 0..1.
	Confidence float64 `json:"confidence,omitempty"`
	// Subject names what the signal fired on, e.g. "POST /checkout → payments".
	Subject string `json:"subject,omitempty"`
	// Window is the period the numbers cover, e.g. "last 5m vs previous 60m".
	Window string `json:"window,omitempty"`
	// Stats are the measured values behind the signal (already redacted).
	Stats map[string]any `json:"stats,omitempty"`
	// Status is "active" while the signal fires and "resolved" after.
	Status string `json:"status,omitempty"`
	// LinkDetail says how the code location was reached.
	LinkDetail string `json:"link_detail,omitempty"`
	// Dependency is the kind of dependency a call signal is about: http, db,
	// cache, genai, rpc or messaging ("" when not a call).
	Dependency string `json:"dependency,omitempty"`
}

// Reasoning is the deterministic trail behind a finding.
type Reasoning struct {
	WhatMatched  []string `json:"what_matched"`
	WhyItMatters string   `json:"why_it_matters"`
	WhyThisFix   string   `json:"why_this_fix,omitempty"`
	SafetyChecks []string `json:"safety_checks,omitempty"`
	Ranking      string   `json:"ranking,omitempty"`
	// AISummary is optional and always labeled as model-generated.
	AISummary string `json:"ai_summary,omitempty"`
}

// Fix kinds.
const (
	// FixTemplate is a drop-in change written from the check's template.
	FixTemplate = "template"
	// FixGuidance is written guidance only: no safe drop-in change exists.
	FixGuidance = "guidance"
	// FixAIDraft is a change drafted by the customer's own model. It carries a
	// patch for the reader to review, but it is never a drop-in: DropIn is
	// false for it, so nothing can apply it without a person doing so.
	FixAIDraft = "ai-draft"
)

// FallbackName names a finding when its rule's name is not at hand: its
// title, or for a finding Tomosu Agent found, "Found by Tomosu Agent";
// never a bare "ai.21".
func FallbackName(f Finding) string {
	if f.Title != "" {
		return f.Title
	}
	if f.AISuggested() {
		return "Found by " + Agent()
	}
	return f.CheckID
}

// AICheckPrefix starts the CheckID of every finding that a model suggested
// instead of a rule: "ai.<category id>". No rule uses this prefix.
const AICheckPrefix = "ai."

// Fix is a proposed change or written guidance. It is never applied without
// an explicit Accept.
type Fix struct {
	// Kind is "template" (a drop-in change) or "guidance" (words only).
	Kind string `json:"kind"`
	// Guidance is the written remediation, always present.
	Guidance string `json:"guidance,omitempty"`
	// NoDropIn says why there is no drop-in change, for guidance fixes.
	NoDropIn     string `json:"no_drop_in,omitempty"`
	Before       string `json:"before,omitempty"`
	After        string `json:"after,omitempty"`
	BehaviorNote string `json:"behavior_note,omitempty"`
	// Patch is a unified diff of the change (template fixes).
	Patch string `json:"patch,omitempty"`
	// Edits are the insertions, 1-based line and byte column in the
	// original file (template fixes).
	Edits []TextEdit `json:"edits,omitempty"`
	// Safety lists the guarantees checked automatically.
	Safety []string `json:"safety,omitempty"`
	// Verified is true only once the project's own build and tests have
	// passed with the fix; until then the fix is labeled unverified.
	Verified bool `json:"verified"`
}

// TextEdit is one insertion.
type TextEdit struct {
	Line int    `json:"line"`
	Col  int    `json:"col"`
	Text string `json:"text"`
}

// AISuggested reports whether a model, not a rule, raised this finding.
func (f Finding) AISuggested() bool { return strings.HasPrefix(f.CheckID, AICheckPrefix) }

// DropIn reports whether the fix carries a code change.
func (f *Fix) DropIn() bool { return f != nil && f.Kind == FixTemplate && f.Patch != "" }

// HasChange reports whether accepting the fix changes code: a rule's
// drop-in fix, or a fix drafted by the agent.
func (f *Fix) HasChange() bool {
	return f.DropIn() || (f != nil && f.Kind == FixAIDraft && f.Patch != "")
}

// Finding is one recommendation.
type Finding struct {
	ID      string `json:"id"`
	CheckID string `json:"check_id"`
	// Title is a short name for findings a model suggested (rule findings are
	// named by their check). Empty for rule findings.
	Title        string   `json:"title,omitempty"`
	CheckVersion int      `json:"check_version"`
	Category     string   `json:"category"`
	Origin       Origin   `json:"origin"`
	Risk         string   `json:"risk"`
	Location     Location `json:"location"`
	Fix          *Fix     `json:"fix,omitempty"`
	Weight       float64  `json:"weight"`
	// Severity is Critical, High or Low (see SeverityOf).
	Severity     string     `json:"severity,omitempty"`
	Evidence     []Evidence `json:"evidence,omitempty"`
	Reasoning    Reasoning  `json:"reasoning"`
	RulesVersion string     `json:"rules_version"`
	CreatedAt    time.Time  `json:"created_at"`
	// Dependencies are the kinds of dependency the flagged code calls (http,
	// db, cache, genai), used to match it with production signals.
	Dependencies []string `json:"dependencies,omitempty"`
	// ThirdParty marks findings in code the repository does not own:
	// "vendored" or "generated". Empty for its own code.
	ThirdParty string `json:"third_party,omitempty"`
	// Model is what the customer's own model did with this finding. Nil
	// when model assist is off or was not asked.
	Model *ModelNote `json:"model,omitempty"`
	// Investigation is how a runtime signal was traced to its likely cause. Nil on
	// findings no runtime signal is about.
	Investigation *Investigation `json:"investigation,omitempty"`
	// Review is what the Pro CI/CD check said about this finding's fix when
	// it held the pull request back: why, and a corrected fix. Nil when the
	// check never blocked it.
	Review *GateReview `json:"review,omitempty"`
}

// GateReview is the CI/CD check's answer about one finding's change.
type GateReview struct {
	// Score is the whole batch's ready score, 0-100, and Threshold what it
	// needed.
	Score     int    `json:"score"`
	Threshold int    `json:"threshold"`
	Summary   string `json:"summary,omitempty"`
	// Issues are the problems found in this finding's change.
	Issues []GateReviewIssue `json:"issues,omitempty"`
	// CorrectedPatch is a unified diff that replaces the fix, written by the
	// check. CorrectedChecked says it was tried on the file as it was and
	// still parsed; CorrectedNote says why not when it was not.
	CorrectedPatch   string   `json:"corrected_patch,omitempty"`
	CorrectedChecked bool     `json:"corrected_checked,omitempty"`
	CorrectedNote    string   `json:"corrected_note,omitempty"`
	CorrectedSafety  []string `json:"corrected_safety,omitempty"`
	// Chosen is true once the person chose the corrected fix: from then on
	// the finding's fix is the corrected one.
	Chosen bool      `json:"chosen,omitempty"`
	At     time.Time `json:"at"`
}

// GateReviewIssue is one problem in a change.
type GateReviewIssue struct {
	File           string `json:"file"`
	Line           int    `json:"line,omitempty"`
	Severity       string `json:"severity"`
	Category       string `json:"category"`
	Problem        string `json:"problem"`
	Recommendation string `json:"recommendation,omitempty"`
}

// Investigation is the deterministic search for the code causing a runtime
// signal: what the production data points at, which functions are suspects
// and why, and, on a finding the signal was routed to, why this code.
type Investigation struct {
	// Clues are the places in code the production data points at.
	Clues []Clue `json:"clues,omitempty"`
	// Errors are the exceptions production shows, as redacted templates with
	// their counts, most frequent first. The model reads them with the code.
	Errors []string `json:"errors,omitempty"`
	// Suspects are the functions ranked as likely causes, best first.
	Suspects []Suspect `json:"suspects,omitempty"`
	// Changes says what changed since the previous deploy, or that there was
	// nothing to compare with.
	Changes string `json:"changes,omitempty"`
	// Cause, on a finding a signal was routed to, says why this code is
	// taken as the cause ("rank 1 of 3 suspects: raised the exception…").
	Cause string `json:"cause,omitempty"`
	// Signals are the runtime signals routed to this finding.
	Signals []string `json:"signals,omitempty"`
	// AlsoHere, on a runtime finding no related rule explains, lists rule
	// findings in the same suspect code that are about something else: worth
	// knowing, never taken as this signal's cause.
	AlsoHere []AlsoHere `json:"also_here,omitempty"`
	// Agent says what Tomosu Agent did with this production problem, or why
	// it did not look ("no source folder for acme/shop: set run.sources").
	Agent string `json:"agent,omitempty"`
}

// AlsoHere is a rule finding in a signal's suspect code that does not
// explain the signal.
type AlsoHere struct {
	FindingID string `json:"finding_id"`
	CheckID   string `json:"check_id"`
	File      string `json:"file"`
	Line      int    `json:"line,omitempty"`
	Symbol    string `json:"symbol,omitempty"`
}

// Clue kinds.
const (
	ClueLinked    = "linked"    // where the signal's subject is in code
	ClueException = "exception" // an exception raised on the operation, by stack frame
	ClueLog       = "log"       // a warning or error log statement
	ClueCall      = "call"      // an outbound call made while serving the request
	ClueChanged   = "changed"   // changed since the previous deploy
)

// Clue is one place in code the production data points at.
type Clue struct {
	Kind   string `json:"kind"`
	Repo   string `json:"repo,omitempty"`
	Commit string `json:"commit,omitempty"`
	File   string `json:"file"`
	Line   int    `json:"line,omitempty"`
	Symbol string `json:"symbol,omitempty"`
	// Weight is how strongly it points there, 0..1 (link confidence times
	// the share of the problem it accounts for).
	Weight float64 `json:"weight"`
	Detail string  `json:"detail,omitempty"`
}

// Method is how a clue's code location was found.
func (c Clue) Method() LinkMethod {
	switch c.Kind {
	case ClueException:
		return LinkStackTrace
	case ClueLog:
		return LinkLogTemplate
	case ClueChanged:
		return LinkTimeWindow
	}
	return LinkTraceSpan
}

// Suspect is a function ranked as a likely cause.
type Suspect struct {
	File   string  `json:"file"`
	Line   int     `json:"line,omitempty"`
	Symbol string  `json:"symbol,omitempty"`
	Score  float64 `json:"score"`
	// Why lists the evidence behind the score.
	Why []string `json:"why,omitempty"`
}

// Model verdicts on a rule finding.
const (
	VerdictConfirmed     = "confirmed"
	VerdictDoubtful      = "doubtful"
	VerdictFixUnsuitable = "fix-unsuitable"
)

// ModelNote records the model's work on one finding. It never changes what
// the rule found or its template fix: a doubt only lowers the ranking.
type ModelNote struct {
	// Verdict is confirmed, doubtful or fix-unsuitable (rule findings only).
	Verdict string `json:"verdict,omitempty"`
	Reason  string `json:"reason,omitempty"`
	// Steps are the agent's steps in order, shown by `explain`.
	Steps []string `json:"steps,omitempty"`
	// DraftAttempts counts drafts made, including repairs.
	DraftAttempts int `json:"draft_attempts,omitempty"`
	// AlternativeFix is an AI-drafted fix offered when the model judged the
	// template fix unsuitable. The template fix in Fix is left as it was.
	AlternativeFix *Fix `json:"alternative_fix,omitempty"`
	// Grounding lists the index facts that support an AI-suggested finding.
	Grounding []string `json:"grounding,omitempty"`
	// Provider names who answered (for example "openai gpt-x").
	Provider string `json:"provider,omitempty"`
}

// doubtPenalty is how far a doubted rule finding drops in ranking.
const doubtPenalty = 0.25

// RankWeight is the weight used for ordering: the check's weight, lowered
// when the model doubted the finding. Without a model it equals Weight.
func (f Finding) RankWeight() float64 {
	if f.Model != nil && f.Model.Verdict == VerdictDoubtful {
		return f.Weight - doubtPenalty
	}
	return f.Weight
}

// Severities, most urgent first.
const (
	SeverityCritical = "Critical"
	SeverityHigh     = "High"
	SeverityLow      = "Low"
)

// SeverityOf ranks a finding for people: Critical when the problem is seen
// in production on code the matrix weighs as risky (or the check itself is
// among the riskiest), High when either is true, Low otherwise. It depends
// only on the check's weight and the origin label, so the same finding has
// the same severity in every surface.
func SeverityOf(f Finding) string {
	prod := f.Origin == OriginBoth || f.Origin == OriginRuntime
	switch {
	case f.Weight >= 0.9 || (prod && f.Weight >= 0.7):
		return SeverityCritical
	case f.Weight >= 0.75 || prod:
		return SeverityHigh
	}
	return SeverityLow
}

// SetSeverity fills Severity on every finding.
func SetSeverity(fs []Finding) {
	for i := range fs {
		fs[i].Severity = SeverityOf(fs[i])
	}
}

// SeverityRank orders severities: 0 Critical, 1 High, 2 Low.
func SeverityRank(s string) int {
	switch s {
	case SeverityCritical:
		return 0
	case SeverityHigh:
		return 1
	}
	return 2
}
