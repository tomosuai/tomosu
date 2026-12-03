// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package rules

import (
	"sort"
)

// CoverageLanguages are the languages the indexer reads.
var CoverageLanguages = []string{"python", "javascript", "typescript", "go", "rust"}

// CategoryCoverage summarises one category of pre-merge checks: how many are
// in scope, how many have detection logic, at which status, and for which
// languages.
type CategoryCoverage struct {
	Category    string         `json:"category"`
	InScope     int            `json:"in_scope"`    // catalogue checks not deferred or retired
	Implemented int            `json:"implemented"` // with detection logic in at least one language
	Active      int            `json:"active"`      // shown to users (active or trusted)
	Shadow      int            `json:"shadow"`      // run and counted, not shown
	ByLanguage  map[string]int `json:"by_language"` // checks with a detector covering the language
	Missing     []string       `json:"missing,omitempty"`
}

// Coverage reports detection coverage of the pre-merge catalogue by
// category and language. Language variants (<id>.js, .go, .rs) count toward
// the catalogue check they vary.
func Coverage(s *Set) []CategoryCoverage {
	type agg struct {
		status   Status // best status among the check and its variants
		langs    map[string]bool
		category string
		inScope  bool
		impl     bool
	}
	rank := map[Status]int{StatusCandidate: 0, StatusShadow: 1, StatusActive: 2, StatusTrusted: 3}
	byBase := map[string]*agg{}
	get := func(id string) *agg {
		if byBase[id] == nil {
			byBase[id] = &agg{langs: map[string]bool{}}
		}
		return byBase[id]
	}
	for _, c := range s.Checks {
		if c.Kind != KindPreMerge {
			continue
		}
		base, isVariant := VariantBase(c.ID)
		if !isVariant {
			base = c.ID
		}
		a := get(base)
		if !isVariant {
			a.category = c.Category
			a.inScope = c.Status != StatusDeferred && c.Status != StatusRetired
		} else if a.category == "" {
			a.category = c.Category
		}
		if !c.Implemented() || c.Status == StatusRetired || c.Status == StatusDeferred {
			continue
		}
		a.impl = true
		if rank[c.Status] > rank[a.status] {
			a.status = c.Status
		}
		langs := c.Scope.Languages
		if len(langs) == 0 {
			langs = []string{"python"}
		}
		for _, l := range langs {
			a.langs[l] = true
		}
	}
	cats := map[string]*CategoryCoverage{}
	for id, a := range byBase {
		if !a.inScope && !a.impl {
			continue
		}
		cc := cats[a.category]
		if cc == nil {
			cc = &CategoryCoverage{Category: a.category, ByLanguage: map[string]int{}}
			for _, l := range CoverageLanguages {
				cc.ByLanguage[l] = 0
			}
			cats[a.category] = cc
		}
		cc.InScope++
		if !a.impl {
			cc.Missing = append(cc.Missing, id)
			continue
		}
		cc.Implemented++
		switch a.status {
		case StatusActive, StatusTrusted:
			cc.Active++
		case StatusShadow:
			cc.Shadow++
		}
		for l := range a.langs {
			cc.ByLanguage[l]++
		}
	}
	out := make([]CategoryCoverage, 0, len(cats))
	for _, c := range cats {
		sort.Strings(c.Missing)
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Category < out[j].Category })
	return out
}
