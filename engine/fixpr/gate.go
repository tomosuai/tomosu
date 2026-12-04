// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixpr

import (
	"context"
	"fmt"
	"strings"
)

// GateIssue is one problem the CI/CD check found in the changes.
type GateIssue struct {
	// ID is the finding the change belongs to.
	ID             string `json:"id"`
	File           string `json:"file"`
	Line           int    `json:"line,omitempty"`
	Severity       string `json:"severity"` // critical, high, medium or low
	Category       string `json:"category"` // security, behaviour, scope, correctness or criteria
	Problem        string `json:"problem"`
	Recommendation string `json:"recommendation,omitempty"`
}

// GateFix is a corrected version of a blocked change: a unified diff against
// the same file, offered in place of the fix that was checked.
type GateFix struct {
	// ID is the finding the corrected fix replaces the fix of.
	ID   string `json:"id"`
	File string `json:"file"`
	Diff string `json:"diff"`
	// Checked is true when the diff was applied to the file as it is now and
	// the result still parses with every function signature unchanged. False
	// means it could not be checked against the file (Note says why); a diff
	// that failed the check is never offered.
	Checked bool   `json:"checked"`
	Note    string `json:"note,omitempty"`
	// Safety lists what the check found, for the finding's page.
	Safety []string `json:"safety,omitempty"`
}

// GateBlocked says the CI/CD check did not let the pull request open. Nothing
// was created: no branch, no commit, no pull request.
type GateBlocked struct {
	// ID is where the console keeps this result, for the buttons on its banner.
	ID string `json:"id,omitempty"`
	// Checked is true when the check ran and judged the changes not ready;
	// false when it could not run (Reason says why).
	Checked bool `json:"checked"`
	// Score is the ready score, 0-100, and Threshold what it needed.
	Score     int    `json:"score,omitempty"`
	Threshold int    `json:"threshold"`
	Summary   string `json:"summary,omitempty"`
	// Reason, when the check could not run, says why and what to do.
	Reason string      `json:"reason,omitempty"`
	Issues []GateIssue `json:"issues,omitempty"`
	// Fixes are corrected versions of the changes that had issues, offered
	// instead of them.
	Fixes []GateFix `json:"fixes,omitempty"`
	// Findings is how many findings' changes were in the check, IDs which
	// ones, and Repo the repository they are in.
	Findings int      `json:"findings"`
	IDs      []string `json:"ids,omitempty"`
	Repo     string   `json:"repo,omitempty"`
}

// FixFor returns the corrected fix for a finding, or nil.
func (g *GateBlocked) FixFor(id string) *GateFix {
	for i := range g.Fixes {
		if g.Fixes[i].ID == id {
			return &g.Fixes[i]
		}
	}
	return nil
}

// Error is the one-line version shown where there is no room for the list.
func (g *GateBlocked) Error() string {
	if !g.Checked {
		return "the CI/CD check could not run, so no pull request was opened: " + g.Reason
	}
	return fmt.Sprintf("the CI/CD check scored the changes %d%% (they need %d%%), so no pull request was opened", g.Score, g.Threshold)
}

// Headline is the title of the blocked notice.
func (g *GateBlocked) Headline() string {
	if !g.Checked {
		return "Not opened: the CI/CD check could not run"
	}
	return fmt.Sprintf("Not opened: the CI/CD check scored %d%% (it needs %d%%)", g.Score, g.Threshold)
}

// Lines are the recommendations as plain lines, for places that cannot show a
// list (a task's note).
func (g *GateBlocked) Lines() []string {
	var out []string
	for _, i := range g.Issues {
		where := i.File
		if i.Line > 0 {
			where = fmt.Sprintf("%s:%d", i.File, i.Line)
		}
		l := fmt.Sprintf("%s (%s): %s", where, i.Severity, i.Problem)
		if r := strings.TrimSpace(i.Recommendation); r != "" {
			l += " Fix: " + r
		}
		out = append(out, l)
	}
	return out
}

type gateCheckedKey struct{}

// WithGateChecked marks a context whose changes the CI/CD check already
// judged as one set, so opening each of them does not ask the model again.
func WithGateChecked(ctx context.Context) context.Context {
	return context.WithValue(ctx, gateCheckedKey{}, true)
}

// GateChecked reports whether the CI/CD check already ran for this context.
func GateChecked(ctx context.Context) bool {
	v, _ := ctx.Value(gateCheckedKey{}).(bool)
	return v
}
