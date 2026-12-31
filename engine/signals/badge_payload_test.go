// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package signals

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/badge"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/pri"
	"github.com/tomosuai/tomosu/engine/rules"
)

// The PRI badge is the one channel that names a repository (docs/PRIVACY.md).
// Its payload may carry the repository's own name and nothing else that
// names anything: no file, function, finding, rule of the customer's own, or
// person.
func TestBadgePayloadHoldsNothingForbidden(t *testing.T) {
	checks := []*rules.Check{
		{ID: "acme.internal-payments-check", Kind: rules.KindPreMerge, Category: "acme", Status: rules.StatusActive, Weight: 2,
			Detect: &rules.Detect{Analyzer: "cel", Target: "call", Applies: "true", Condition: "true"}},
	}
	f := finding.Finding{CheckID: "acme.internal-payments-check", Title: "Retry repeats payments for jane@acme.com",
		Location: finding.Location{Repo: "acme/payments-secret", File: "app/payments.py", StartLine: 7, Symbol: "def charge"}}
	m := pri.Collect(pri.Input{Kind: pri.KindRepo, Name: "acme/payments-secret", Scanned: true, Findings: []finding.Finding{f},
		Checks: checks, CategoryName: func(string) string { return "Billing secrets" }, Files: 9})
	p, err := badge.Build(m, badge.Checkout{Repo: "Acme/payments-secret", Commit: strings.Repeat("c", 40), Branch: "main"}, "v1", "local:001", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(p)
	rest := strings.ToLower(strings.Replace(string(b), `"repository":"Acme/payments-secret"`, "", 1))
	for _, bad := range []string{"payments", "acme", "jane", "@", "app/", ".py", "def charge", "internal", "retry repeats", "https://"} {
		if strings.Contains(rest, bad) {
			t.Errorf("badge payload holds %q:\n%s", bad, b)
		}
	}
	if p.Target.Dev == nil || len(p.Target.Dev.RecFiles) != 1 || p.Target.Dev.RecFiles[0] == "" {
		t.Fatalf("the finding is not counted: %s", b)
	}
}

// "PRI if merged" (app run on a pull request) sends the same nameless facts
// for the merge base and the head, with the repository's name and nothing
// else: no commit, branch, file, function, finding or person.
func TestBadgePreviewPayloadHoldsNothingForbidden(t *testing.T) {
	checks := []*rules.Check{
		{ID: "acme.internal-payments-check", Kind: rules.KindPreMerge, Category: "acme", Status: rules.StatusActive, Weight: 2,
			Detect: &rules.Detect{Analyzer: "cel", Target: "call", Applies: "true", Condition: "true"}},
	}
	measure := func(fs ...finding.Finding) pri.TargetPayload {
		m := pri.Collect(pri.Input{Kind: pri.KindRepo, Name: "acme/payments-secret", Scanned: true, Findings: fs,
			Checks: checks, CategoryName: func(string) string { return "Billing secrets" }, Files: 9})
		tp, err := badge.Target(m)
		if err != nil {
			t.Fatal(err)
		}
		return tp
	}
	f := finding.Finding{ID: "f-0123456789ab", CheckID: "acme.internal-payments-check", Title: "Retry repeats payments for jane@acme.com",
		Location: finding.Location{Repo: "acme/payments-secret", Commit: strings.Repeat("c", 40), File: "app/payments.py", StartLine: 7,
			Symbol: "def charge", Branch: "feature/refund-retry"}}
	base := measure()
	p := badge.Preview("Acme/payments-secret", &base, measure(f))
	b, _ := json.Marshal(p)
	rest := strings.ToLower(strings.Replace(string(b), `"repository":"Acme/payments-secret"`, "", 1))
	for _, bad := range []string{"payments", "acme", "jane", "@", "app/", ".py", "def charge", "internal", "retry", "refund",
		"f-0123456789ab", "cccccccc", "feature", "https://", "commit", "branch"} {
		if strings.Contains(rest, bad) {
			t.Errorf("preview payload holds %q:\n%s", bad, b)
		}
	}
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(b, &keys)
	if len(keys) != 3 || keys["base"] == nil || keys["head"] == nil || keys["repository"] == nil {
		t.Errorf("preview payload keys: %s", b)
	}
	if p.Head.Dev == nil || len(p.Head.Dev.RecFiles) != 1 || p.Head.Handle == base.Handle {
		t.Fatalf("the head's finding is not counted, or the two sides share a handle: %s", b)
	}
	// No base: null, never left out (the cloud tells "no base" from a mistake).
	b, _ = json.Marshal(badge.Preview("Acme/payments-secret", nil, measure(f)))
	if !strings.Contains(string(b), `"base":null`) {
		t.Errorf("no base: %s", b)
	}
}
