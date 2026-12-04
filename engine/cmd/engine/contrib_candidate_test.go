// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/rules"
	"gopkg.in/yaml.v3"
)

// A pattern the model found, and a person accepted, is contributed as a
// rule: the same check.yaml shape a rule contribution has, with the parts
// that can be known filled in and the detection logic left as an explicit
// TODO rather than a guess.
func TestCandidateRuleDraftIsARuleInYAML(t *testing.T) {
	f := finding.Finding{
		ID: "f-1", CheckID: finding.AICheckPrefix + "cache-stampede", Title: "Cache stampede on expiry",
		Category: "24", Risk: "Every caller recomputes the value at once when it expires.",
		Location: finding.Location{Repo: "o/r", File: "app/cache.py", StartLine: 10},
		Fix:      &finding.Fix{Kind: finding.FixAIDraft, Patch: "--- a\n+++ b\n", Guidance: "Take a lock around the refill."},
		Model:    &finding.ModelNote{Grounding: []string{"cache.get followed by a compute with no lock"}},
	}
	d := candidateRuleDraft(f, "# example\nvalue = cache.get(k)\n", "bundle")

	if d.Kind != "candidate-rule" || !strings.HasPrefix(d.Title, "New rule: ") {
		t.Errorf("draft = %q / %q, want a new-rule contribution", d.Kind, d.Title)
	}
	var yamlPath, examplePath string
	for p := range d.Files {
		switch {
		case strings.HasSuffix(p, "check.yaml"):
			yamlPath = p
		case strings.Contains(p, "tests/positive/"):
			examplePath = p
		}
	}
	if yamlPath == "" || examplePath == "" {
		t.Fatalf("a rule contribution needs a check.yaml and an example, got %v", keysOf(d.Files))
	}
	if !strings.HasSuffix(examplePath, ".py") {
		t.Errorf("the example keeps the language's extension, got %q", examplePath)
	}

	// It parses as a rule, and says the right things about itself.
	var doc struct {
		Checks []rules.Check `yaml:"checks"`
	}
	if err := yaml.Unmarshal([]byte(d.Files[yamlPath]), &doc); err != nil {
		t.Fatalf("check.yaml does not parse: %v\n%s", err, d.Files[yamlPath])
	}
	if len(doc.Checks) != 1 {
		t.Fatalf("want one check, got %d", len(doc.Checks))
	}
	c := doc.Checks[0]
	if c.Status != rules.StatusCandidate || c.Tier != rules.TierUnassigned {
		t.Errorf("a proposal starts as a candidate with no tier, got %q/%q", c.Status, c.Tier)
	}
	if c.Category != "24" || c.Risk != f.Risk {
		t.Errorf("category and risk must come from the finding, got %q / %q", c.Category, c.Risk)
	}
	if len(c.Scope.Languages) == 0 || c.Scope.Languages[0] != "python" {
		t.Errorf("scope must follow the file, got %v", c.Scope.Languages)
	}
	if c.Detect == nil || !strings.Contains(c.Detect.Condition, "TODO") {
		t.Error("the detection logic must be left as an explicit TODO, not guessed")
	}
	if c.Remediation.Summary != "Take a lock around the refill." {
		t.Errorf("the remediation carries the finding's guidance, got %q", c.Remediation.Summary)
	}
	if !strings.Contains(c.ID, "24.") {
		t.Errorf("the id sorts with its category, got %q", c.ID)
	}
	// The body says what is left to do, and carries the evidence.
	for _, want := range []string{"detect.condition", "negative example", "Grounded in these indexed facts"} {
		if !strings.Contains(d.Body, want) {
			t.Errorf("the description must mention %q:\n%s", want, d.Body)
		}
	}
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestProposedRuleIDIsReadable(t *testing.T) {
	for _, tc := range []struct{ title, category, want string }{
		{"Cache stampede on expiry", "24", "24.cache-stampede-on-expiry"},
		{"N+1 query!!", "13", "13.n1-query"},
		{"", "", "proposed"},
	} {
		got := proposedRuleID(finding.Finding{Title: tc.title, Category: tc.category})
		if got != tc.want {
			t.Errorf("proposedRuleID(%q, %q) = %q, want %q", tc.title, tc.category, got, tc.want)
		}
	}
}
