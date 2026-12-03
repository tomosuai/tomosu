// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"net/url"
	"testing"
)

// The picker counts every repository, keeps the filters already chosen, and
// drops the ones that would make no sense in another repository.
func TestRepoPickerKeepsTheRestOfTheFilters(t *testing.T) {
	q := url.Values{"view": {"open"}, "sev": {"high"}, "how": {"rule-fix"},
		"repo": {"o/a"}, "page": {"3"}, "done": {"scanned"}}
	p := newRepoPicker("/findings", "o/a", "findings", map[string]int{"o/a": 5, "o/b": 9, "": 2}, q)

	if got := p.Keep.Get("sev"); got != "high" {
		t.Errorf("severity must survive changing repository, got %q", got)
	}
	if got := p.Keep.Get("how"); got != "rule-fix" {
		t.Errorf("the route filter must survive, got %q", got)
	}
	for _, k := range []string{"repo", "page", "done"} {
		if p.Keep.Has(k) {
			t.Errorf("%q must not be carried over", k)
		}
	}
	// All first with the total, then repositories, most findings first.
	if len(p.Choices) != 3 {
		t.Fatalf("choices = %d, want All plus two repositories", len(p.Choices))
	}
	if p.Choices[0].Name != "" || p.Choices[0].N != 16 {
		t.Errorf("first choice = %+v, want All with 16", p.Choices[0])
	}
	if p.Choices[1].Name != "o/b" || p.Choices[2].Name != "o/a" {
		t.Errorf("repositories must be ordered by size, got %q then %q", p.Choices[1].Name, p.Choices[2].Name)
	}
	if !p.Choices[2].On || !p.Chosen() {
		t.Error("the chosen repository must be marked")
	}
	if p.NoRepo != 2 {
		t.Errorf("NoRepo = %d, want the 2 findings with no repository", p.NoRepo)
	}
}

// With one repository and nothing outside it there is nothing to choose, so
// the picker stays off the page.
func TestRepoPickerHidesWhenThereIsNoChoice(t *testing.T) {
	one := newRepoPicker("/findings", "", "findings", map[string]int{"o/a": 5}, url.Values{})
	if one.Many() {
		t.Error("one repository needs no picker")
	}
	withRuntime := newRepoPicker("/findings", "", "findings", map[string]int{"o/a": 5, "": 1}, url.Values{})
	if !withRuntime.Many() {
		t.Error("findings outside the repository make the picker worth showing")
	}
	two := newRepoPicker("/findings", "", "findings", map[string]int{"o/a": 5, "o/b": 1}, url.Values{})
	if !two.Many() {
		t.Error("two repositories need a picker")
	}
}
