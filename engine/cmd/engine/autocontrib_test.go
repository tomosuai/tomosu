// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"net/url"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/ui"
)

func TestNeutraliseCleansExamplesForOpenSource(t *testing.T) {
	code := `# talks to the billing team's API
import requests
API_KEY = "sk-live-9f8a7b6c5d4e3f2a1b0c9d8e7f6a5b4c"
def charge_acme_customer(order):
    # call Acme payments
    return requests.post("https://payments.acme.internal/v1/charge", json={"email": "jane@acme.com"}, data=open("/srv/acme/secrets/conf.json").read())
`
	out, ok := neutralise(code)
	if !ok {
		t.Fatal("cleanable")
	}
	for _, bad := range []string{"acme", "billing", "jane@", "sk-live", "/srv/", "charge_acme_customer"} {
		if strings.Contains(strings.ToLower(out), bad) {
			t.Errorf("still holds %q:\n%s", bad, out)
		}
	}
	for _, keep := range []string{"requests.post", "example_function_1", "https://example.invalid"} {
		if !strings.Contains(out, keep) {
			t.Errorf("lost %q:\n%s", keep, out)
		}
	}
}

func TestProposeBatchBuildsOneProposalAndRemembersWhatWasSent(t *testing.T) {
	c := &console{dataDir: t.TempDir()}
	ds := []ui.ContributionDraft{
		{Source: "finding:f-1", Kind: "negative-example", Title: "False positive: 01.timeout", Body: "safe", Files: map[string]string{"contributions/01.timeout/tests/negative/f-1.py": "import requests\nrequests.get(\"https://x.acme.io\", timeout=3)\n"}},
		{Source: "rule:22.retry.custom", Kind: "rule", Title: "Rule: retry with key", Body: "b", Files: map[string]string{"contributions/22.retry.custom/check.yaml": "id: 22.retry.custom\ntier: pro\n"}},
	}
	if _, err := c.ProposeBatch(ds, "not a sign-off", "dev"); err == nil {
		t.Fatal("a sign-off is required")
	}
	parts, err := c.ProposeBatch(ds, "Dev One <dev@example.com>", "dev")
	if err != nil || len(parts) != 1 || parts[0].Items != 2 {
		t.Fatalf("parts %+v %v", parts, err)
	}
	u, _ := url.Parse(parts[0].URL)
	q := u.Query()
	body := q.Get("value")
	if !strings.HasPrefix(q.Get("filename"), "contributions/auto-") || !strings.Contains(q.Get("message"), "Signed-off-by: Dev One <dev@example.com>") {
		t.Fatalf("link: %s", parts[0].URL)
	}
	for _, want := range []string{"## Index", "False positive: 01.timeout", "Rule: retry with key", "tier: unassigned", "rules/v1/pre-merge/"} {
		if !strings.Contains(body, want) {
			t.Errorf("proposal lacks %q", want)
		}
	}
	if strings.Contains(body, "acme") || strings.Contains(body, "tier: pro") {
		t.Error("examples are cleaned and tiers left unassigned")
	}
	if c.SavedSignOff() != "Dev One <dev@example.com>" {
		t.Error("the sign-off is remembered")
	}
	c.RememberContributor("Dev", "Dev One <dev@example.com>")
	if cr, so := c.SavedContributor(); cr != "Dev" || so != "Dev One <dev@example.com>" {
		t.Fatalf("contributor not kept: %q %q", cr, so)
	}
	c.RememberContributor("x", "not a sign-off")
	if _, so := c.SavedContributor(); so != "Dev One <dev@example.com>" {
		t.Fatal("an invalid sign-off must not replace the kept one")
	}
	cs := c.Contributions()
	if len(cs) != 1 || cs[0].Kind != "auto" || len(cs[0].Sources) != 2 || !strings.HasPrefix(cs[0].Status, "pull request started") {
		t.Fatalf("recorded: %+v", cs)
	}
}
