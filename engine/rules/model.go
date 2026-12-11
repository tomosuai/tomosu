// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package rules defines the rules-matrix check model, loads checks from YAML
// (both the full check format and the v1 catalogue files) and validates them.
package rules

import (
	"fmt"

	"github.com/tomosuai/tomosu/engine/fixspec"
)

// Kind says where a check runs.
type Kind string

const (
	KindPreMerge  Kind = "pre-merge"  // runs on code, before merge
	KindRuntime   Kind = "runtime"    // runs on production signals
	KindErrorCode Kind = "error-code" // catalogue row; expands to one pre-merge and one runtime check
)

// Tier decides which distribution channel carries a check.
type Tier string

const (
	TierUnassigned Tier = "unassigned" // not yet placed in a channel; maintainers set the tier
	TierCommunity  Tier = "community"  // open, in this repository
	TierPro        Tier = "pro"        // delivered by Tomosu cloud, not in this repository
)

// Status is the lifecycle stage.
type Status string

const (
	StatusCandidate Status = "candidate" // written, not yet evaluated or scored
	StatusShadow    Status = "shadow"    // evaluated, findings counted but not shown
	StatusActive    Status = "active"    // findings are shown
	StatusTrusted   Status = "trusted"   // active with a proven precision record
	StatusRetired   Status = "retired"   // no longer evaluated
	StatusDeferred  Status = "deferred"  // not applicable to v1 (language or data not available)
)

// Detect describes how a check is evaluated. Exactly one of Condition (CEL) or
// an analyzer name ("go:<name>") is used.
type Detect struct {
	// Analyzer is "cel" or "go:<registered-analyzer-name>".
	Analyzer string `yaml:"analyzer" json:"analyzer"`
	// Target is the fact unit the condition is evaluated against
	// (e.g. "call", "function", "file" for pre-merge; "window" for runtime).
	Target string `yaml:"target,omitempty" json:"target,omitempty"`
	// Condition is a CEL expression returning bool.
	Condition string `yaml:"condition,omitempty" json:"condition,omitempty"`
	// Applies is an optional CEL expression returning bool: the half of the
	// rule that says the code contains the thing the rule is about (for a
	// timeout rule, an outbound call that can take one), without the half
	// that says it is done wrongly. It sees the same site, code and params as
	// Condition. A rule applies to code that has at least one site where it
	// is true, whether that site passes or fails. Rules without it apply when
	// the code has a site of the rule's target kind. It is how a score counts
	// only the rules that had something to check.
	Applies string `yaml:"applies,omitempty" json:"applies,omitempty"`
	// Params are constants made available to the condition as `params`.
	Params map[string]any `yaml:"params,omitempty" json:"params,omitempty"`
}

// Remediation is the fix template and any behaviour change, stated plainly.
type Remediation struct {
	Summary      string `yaml:"summary,omitempty" json:"summary,omitempty"`
	Template     string `yaml:"template,omitempty" json:"template,omitempty"`
	BehaviorNote string `yaml:"behavior_note,omitempty" json:"behavior_note,omitempty"`
	// Fix is the drop-in fix template. Without one, findings carry the
	// written guidance only.
	Fix *fixspec.Spec `yaml:"fix,omitempty" json:"fix,omitempty"`
}

// Scope limits where a check applies.
type Scope struct {
	Languages  []string `yaml:"languages,omitempty" json:"languages,omitempty"`
	Frameworks []string `yaml:"frameworks,omitempty" json:"frameworks,omitempty"`
}

// Check is one entry of the rules matrix: a pre-merge check or a runtime signal.
type Check struct {
	ID          string      `yaml:"id" json:"id"`
	Category    string      `yaml:"category" json:"category"`
	Kind        Kind        `yaml:"kind" json:"kind"`
	Name        string      `yaml:"name" json:"name"`
	Version     int         `yaml:"version" json:"version"`
	Tier        Tier        `yaml:"tier" json:"tier"`
	ProOnly     bool        `yaml:"pro_only,omitempty" json:"pro_only,omitempty"`
	Status      Status      `yaml:"status" json:"status"`
	Contributor string      `yaml:"contributor,omitempty" json:"contributor,omitempty"`
	PairsWith   []string    `yaml:"pairs_with,omitempty" json:"pairs_with,omitempty"`
	Scope       Scope       `yaml:"scope,omitempty" json:"scope,omitempty"`
	Detect      *Detect     `yaml:"detect,omitempty" json:"detect,omitempty"`
	Risk        string      `yaml:"risk,omitempty" json:"risk,omitempty"`
	Prevents    string      `yaml:"prevents,omitempty" json:"prevents,omitempty"`
	Remediation Remediation `yaml:"remediation,omitempty" json:"remediation,omitempty"`
	Weight      float64     `yaml:"weight,omitempty" json:"weight,omitempty"`
	Inputs      []string    `yaml:"inputs,omitempty" json:"inputs,omitempty"`
	Notes       string      `yaml:"notes,omitempty" json:"notes,omitempty"`
	// Fallback marks a broad runtime signal that catches any failure of its
	// kind (any database error, say) so nothing goes unseen; when a more
	// specific signal fires on the same subject, the fallback is not shown.
	Fallback bool `yaml:"fallback,omitempty" json:"fallback,omitempty"`
	// Investigates lists the pre-merge categories whose checks can explain
	// this runtime signal. When set it narrows its category's (or error-code
	// family's) list: a duplicate key is explained by error handling and
	// retry safety, not by every database rule.
	Investigates []string `yaml:"investigates,omitempty" json:"investigates,omitempty"`
	// Source records which file the check came from (not serialized into bundles).
	Source string `yaml:"-" json:"-"`
	// Sources are every file that contributed to the check, in the order
	// they were applied: its catalogue entry, its own folder, overlays.
	Sources []string `yaml:"-" json:"-"`
	// Overrides lets a check in one rules folder replace a check with the
	// same id from another (your own folder over the community rules, say).
	// Without it, defining an id that another folder already has is an
	// error, so a rule can never silently change another (review R2).
	Overrides bool `yaml:"overrides,omitempty" json:"overrides,omitempty"`
}

// Implemented reports whether the check has detection logic.
func (c *Check) Implemented() bool { return c.Detect != nil }

// Scored reports whether findings from this check count toward results.
// Candidate, shadow, deferred and retired checks are never shown to users.
func (c *Check) Scored() bool {
	return c.Implemented() && (c.Status == StatusActive || c.Status == StatusTrusted)
}

func (c *Check) String() string { return fmt.Sprintf("%s (%s, %s)", c.ID, c.Kind, c.Status) }
