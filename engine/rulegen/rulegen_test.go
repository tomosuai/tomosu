// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package rulegen

import (
	"strings"
	"testing"
)

func TestBuildMissingArg(t *testing.T) {
	s := Spec{Name: "HTTP calls without a timeout", Category: "01", Severity: "Critical", Pattern: MissingArg, Calls: "requests.get, httpx.*",
		Arg: "timeout", ArgValue: "10", Risk: "Waits forever.", Fix: "Pass timeout=10.", Bad: "import requests\nrequests.get(u)\n"}
	y, files, err := Build(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"id: 01.http-calls-without-a-timeout", "status: shadow", "tier: unassigned", "weight: 0.9", `!("timeout" in site.kwargs)`, "action: add-kwarg", `^(httpx\.[A-Za-z0-9_.]+|requests\.get)$`} {
		if !strings.Contains(y, want) {
			t.Errorf("yaml lacks %q:\n%s", want, y)
		}
	}
	if files["tests/positive/example.py"] == "" {
		t.Fatal("bad example missing")
	}
	if got := MarkBad("a\nb\n", []int{2}); got != "a\nb  # expect-finding\n" {
		t.Fatalf("mark: %q", got)
	}
}

func TestCheckExplains(t *testing.T) {
	p := Spec{Pattern: MissingArg, Calls: "not a name!"}.Check()
	joined := strings.Join(p, "; ")
	for _, want := range []string{"name", "category", "risk", "fix", "function name", "argument", "example"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in %s", want, joined)
		}
	}
}
