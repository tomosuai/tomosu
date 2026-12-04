// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package report

import (
	"fmt"
	"github.com/tomosuai/tomosu/engine/finding"
	"strings"
)

// ModelSummary counts what the customer's own model did during a run.
// It is nil when model assist is off, so a report without
// a model is exactly what it was before.
type ModelSummary struct {
	Provider string `json:"provider"`
	// Case 1: verdicts on rule findings that have a template fix.
	Confirmed     int `json:"confirmed"`
	Doubted       int `json:"doubted"`
	FixUnsuitable int `json:"fix_unsuitable,omitempty"`
	// Reused counts verdicts taken from local memory instead of a request.
	Reused int `json:"reused,omitempty"`
	// HiddenDoubted counts doubted findings hidden because llm.hide_doubted is on.
	HiddenDoubted int `json:"hidden_doubted,omitempty"`
	// Cases 2 and 3: drafts that passed verification, and those that did not.
	FixesDrafted int `json:"fixes_drafted"`
	DraftsFailed int `json:"drafts_failed,omitempty"`
	Repairs      int `json:"repairs,omitempty"`
	// Case 3: AI-suggested patterns kept after grounding; Shadow of them are
	// not shown (kept for evaluation); Ungrounded were dropped.
	NewPatterns int `json:"new_patterns"`
	Shadow      int `json:"shadow,omitempty"`
	Ungrounded  int `json:"ungrounded,omitempty"`
	// Budget used.
	Requests       int    `json:"requests"`
	RequestBudget  int    `json:"request_budget"`
	TokensEstimate int    `json:"tokens_estimate"`
	Stopped        string `json:"stopped,omitempty"` // why model work ended early, if it did
	// SummaryLine is Line(), for surfaces that render the JSON (PR comments).
	SummaryLine string `json:"summary_line"`
}

// Line is the one-line closing summary shown in every surface.
func (m *ModelSummary) Line() string {
	if m == nil {
		return ""
	}
	parts := []string{
		fmt.Sprintf("%d confirmed", m.Confirmed),
		fmt.Sprintf("%d doubted", m.Doubted),
		fmt.Sprintf("%d %s drafted", m.FixesDrafted, map[bool]string{true: "fix", false: "fixes"}[m.FixesDrafted == 1]),
	}
	np := plural(m.NewPatterns, "new pattern")
	if m.Shadow > 0 {
		np += fmt.Sprintf(" (%d in shadow)", m.Shadow)
	}
	parts = append(parts, np, fmt.Sprintf("%d of %d requests used", m.Requests, m.RequestBudget))
	line := finding.Agent() + " (" + m.Provider + "): " + strings.Join(parts, ", ")
	if m.Stopped != "" {
		line += "; stopped early: " + m.Stopped
	}
	return line
}
