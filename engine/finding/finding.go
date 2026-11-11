// Package finding defines the recommendation the engine produces (CLAUDE.md §6.3–§6.4a).
package finding

import "time"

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
	LinkTraceSpan   LinkMethod = "trace-span"
	LinkStackTrace  LinkMethod = "stack-trace"
	LinkLogTemplate LinkMethod = "log-template"
	LinkTimeWindow  LinkMethod = "time-window"
)

// Location identifies code at a specific commit.
type Location struct {
	Repo      string `json:"repo,omitempty"`
	Commit    string `json:"commit,omitempty"`
	File      string `json:"file"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line,omitempty"`
	Symbol    string `json:"symbol,omitempty"`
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
}

// Reasoning is the deterministic trail behind a finding (§6.4a).
type Reasoning struct {
	WhatMatched  []string `json:"what_matched"`
	WhyItMatters string   `json:"why_it_matters"`
	WhyThisFix   string   `json:"why_this_fix,omitempty"`
	SafetyChecks []string `json:"safety_checks,omitempty"`
	Ranking      string   `json:"ranking,omitempty"`
	// AISummary is optional and always labeled as model-generated.
	AISummary string `json:"ai_summary,omitempty"`
}

// Fix is a proposed drop-in change. It is never applied automatically.
type Fix struct {
	Before       string `json:"before,omitempty"`
	After        string `json:"after,omitempty"`
	BehaviorNote string `json:"behavior_note,omitempty"`
	Verified     bool   `json:"verified"`
}

// Finding is one recommendation.
type Finding struct {
	ID           string     `json:"id"`
	CheckID      string     `json:"check_id"`
	CheckVersion int        `json:"check_version"`
	Category     string     `json:"category"`
	Origin       Origin     `json:"origin"`
	Risk         string     `json:"risk"`
	Location     Location   `json:"location"`
	Fix          *Fix       `json:"fix,omitempty"`
	Weight       float64    `json:"weight"`
	Evidence     []Evidence `json:"evidence,omitempty"`
	Reasoning    Reasoning  `json:"reasoning"`
	RulesVersion string     `json:"rules_version"`
	CreatedAt    time.Time  `json:"created_at"`
}
