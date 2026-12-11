// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package rules

import (
	"fmt"
	"sort"
	"strings"
)

// Problem is one validation finding.
type Problem struct {
	CheckID string
	Error   bool // false = warning
	Msg     string
}

func (p Problem) String() string {
	lvl := "warning"
	if p.Error {
		lvl = "error"
	}
	if p.CheckID == "" {
		return fmt.Sprintf("%s: %s", lvl, p.Msg)
	}
	return fmt.Sprintf("%s: %s: %s", lvl, p.CheckID, p.Msg)
}

// Validate checks the whole set for structural and referential problems and
// compiles every implemented condition. It never mutates the set.
func Validate(s *Set, ev *Evaluator) []Problem {
	var ps []Problem
	errf := func(id, f string, a ...any) { ps = append(ps, Problem{id, true, fmt.Sprintf(f, a...)}) }
	warnf := func(id, f string, a ...any) { ps = append(ps, Problem{id, false, fmt.Sprintf(f, a...)}) }
	if len(s.Checks) > MaxChecks {
		errf("", "the rule set has %d checks, more than %d", len(s.Checks), MaxChecks)
	}

	// A runtime category's investigates list names categories that exist.
	var catIDs []string
	for id := range s.Categories {
		catIDs = append(catIDs, id)
	}
	sort.Strings(catIDs)
	for _, id := range catIDs {
		for _, inv := range s.Categories[id].Investigates {
			if _, ok := s.Categories[inv]; !ok {
				errf("category "+id, "investigates unknown category %q", inv)
			}
		}
	}

	for _, c := range s.Sorted() {
		for _, inv := range c.Investigates {
			if _, ok := s.Categories[inv]; !ok {
				errf(c.ID, "investigates unknown category %q", inv)
			}
		}
		if c.Investigates != nil && c.Kind != KindRuntime {
			errf(c.ID, "investigates is for runtime signals")
		}
		if c.ID == "" {
			errf("", "check without id in %s", c.Source)
			continue
		}
		if strings.ContainsAny(c.ID, " \t\n") {
			errf(c.ID, "id must not contain whitespace")
		}
		switch c.Kind {
		case KindPreMerge, KindRuntime:
		default:
			errf(c.ID, "kind must be pre-merge or runtime, got %q", c.Kind)
		}
		switch c.Tier {
		case TierUnassigned, TierCommunity, TierPro:
		default:
			errf(c.ID, "tier must be unassigned, community or pro, got %q", c.Tier)
		}
		switch c.Status {
		case StatusCandidate, StatusShadow, StatusActive, StatusTrusted, StatusRetired, StatusDeferred:
		default:
			errf(c.ID, "unknown status %q", c.Status)
		}
		if c.Category == "" {
			errf(c.ID, "category is required")
		} else if len(s.Categories) > 0 {
			if _, ok := s.Categories[c.Category]; !ok {
				errf(c.ID, "unknown category %q", c.Category)
			}
		}
		if c.Name == "" {
			errf(c.ID, "name is required")
		}
		if c.Weight < 0 || c.Weight > 1 {
			errf(c.ID, "weight must be between 0 and 1, got %v", c.Weight)
		}
		if c.ProOnly && c.Tier == TierCommunity {
			errf(c.ID, "pro_only check cannot be tier community")
		}
		for _, p := range c.PairsWith {
			t, ok := s.Checks[p]
			switch {
			case !ok:
				errf(c.ID, "pairs_with references unknown check %q", p)
			case c.Kind == KindPreMerge && t.Kind != KindRuntime:
				errf(c.ID, "pre-merge check may only pair with runtime signals; %q is %s", p, t.Kind)
			case c.Kind == KindRuntime && t.Kind != KindPreMerge:
				errf(c.ID, "runtime signal may only pair with pre-merge checks; %q is %s", p, t.Kind)
			}
		}
		if c.Status == StatusActive || c.Status == StatusTrusted || c.Status == StatusShadow {
			if c.Detect == nil {
				errf(c.ID, "status %s requires detect", c.Status)
			}
		}
		if c.Detect != nil {
			if c.Detect.Target == "" {
				errf(c.ID, "detect.target is required")
			}
			if err := ev.Compile(c); err != nil {
				errf(c.ID, "%v", err)
			}
			if c.Kind == KindPreMerge && c.Remediation.Summary == "" && c.Remediation.Template == "" {
				warnf(c.ID, "implemented pre-merge check has no remediation")
			}
		}
		if c.Remediation.Fix != nil {
			if c.Kind != KindPreMerge {
				errf(c.ID, "remediation.fix is only for pre-merge checks")
			} else if err := c.Remediation.Fix.Validate(); err != nil {
				errf(c.ID, "%v", err)
			}
		}
	}
	sort.SliceStable(ps, func(i, j int) bool { return ps[i].Error && !ps[j].Error })
	return ps
}

// HasErrors reports whether any problem is an error.
func HasErrors(ps []Problem) bool {
	for _, p := range ps {
		if p.Error {
			return true
		}
	}
	return false
}

// Stats summarizes a set for reporting.
type Stats struct {
	Total, PreMerge, Runtime, Implemented, Scored int
	ByStatus                                      map[Status]int
	ByTier                                        map[Tier]int
	PreMergePaired                                int
}

// Summarize computes Stats.
func Summarize(s *Set) Stats {
	st := Stats{ByStatus: map[Status]int{}, ByTier: map[Tier]int{}}
	for _, c := range s.Checks {
		st.Total++
		st.ByStatus[c.Status]++
		st.ByTier[c.Tier]++
		if c.Kind == KindPreMerge {
			st.PreMerge++
			if len(c.PairsWith) > 0 {
				st.PreMergePaired++
			}
		} else {
			st.Runtime++
		}
		if c.Implemented() {
			st.Implemented++
		}
		if c.Scored() {
			st.Scored++
		}
	}
	return st
}
