// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package correlate

import (
	"math"
	"testing"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/rules"
)

var checks = map[string]*rules.Check{
	"01.retry-backoff":                 {ID: "01.retry-backoff", PairsWith: []string{"R11.retry-amplification"}},
	"22.retry-repeats-one-time-action": {ID: "22.retry-repeats-one-time-action", PairsWith: []string{"R11.retry-amplification"}},
	"01.external-call-timeouts":        {ID: "01.external-call-timeouts", PairsWith: []string{"R11.calls-timing-out"}},
	"13.n-plus-one":                    {ID: "13.n-plus-one"},
	"R08.repeated-query-per-request":   {ID: "R08.repeated-query-per-request", PairsWith: []string{"13.n-plus-one"}},
	"R11.retry-amplification":          {ID: "R11.retry-amplification"},
	"R11.dependency-error-share":       {ID: "R11.dependency-error-share"},
}

func pre(id, file, symbol string, weight float64, deps ...string) finding.Finding {
	return finding.Finding{ID: "f-" + id + symbol, CheckID: id, Weight: weight, Dependencies: deps,
		Location: finding.Location{Repo: "shop", File: file, Symbol: symbol}}
}

func run(id, file, symbol, dep string, conf float64) finding.Finding {
	return finding.Finding{ID: "r-" + id + symbol, CheckID: id, Weight: 0.5,
		Location: finding.Location{Repo: "shop", File: file, Symbol: symbol},
		Evidence: []finding.Evidence{{SignalID: id, Subject: symbol + " → " + dep, Dependency: dep, Confidence: conf}}}
}

func byID(fs []finding.Finding) map[string]finding.Finding {
	m := map[string]finding.Finding{}
	for _, f := range fs {
		m[f.ID] = f
	}
	return m
}

func TestPairedSignalOnTheSameFunctionUpgradesTheFinding(t *testing.T) {
	out := Join(
		[]finding.Finding{pre("01.retry-backoff", "app.py", "checkout", 0.7, "http"), pre("22.retry-repeats-one-time-action", "app.py", "checkout", 0.9, "http")},
		[]finding.Finding{run("R11.retry-amplification", "app.py", "checkout", "http", 0.9), run("R11.dependency-error-share", "app.py", "checkout", "http", 0.9)},
		checks)
	m := byID(out)
	for _, id := range []string{"f-01.retry-backoffcheckout", "f-22.retry-repeats-one-time-actioncheckout"} {
		f := m[id]
		if f.Origin != finding.OriginBoth || len(f.Evidence) != 1 || f.Evidence[0].Confidence != 0.9 {
			t.Fatalf("%s: %+v", id, f)
		}
	}
	if _, ok := m["r-R11.retry-amplificationcheckout"]; ok {
		t.Fatal("an absorbed runtime finding must not also be listed on its own")
	}
	if f := m["r-R11.dependency-error-sharecheckout"]; f.Origin != finding.OriginRuntime {
		t.Fatalf("an unpaired signal stays Runtime: %+v", f)
	}
	if out[0].Origin != finding.OriginBoth || out[len(out)-1].Origin != finding.OriginRuntime {
		t.Fatalf("Pre-merge + Runtime ranks first: %v", out)
	}
}

func TestPairingWorksInEitherDirectionAndForErrorCodeRows(t *testing.T) {
	if !Paired("13.n-plus-one", "R08.repeated-query-per-request", checks) {
		t.Fatal("pairs_with on the runtime side must count")
	}
	if !Paired("E18.openai-429-rate.pre-merge", "E18.openai-429-rate.runtime", checks) {
		t.Fatal("the two halves of an error-code row are paired")
	}
	if Paired("01.external-call-timeouts", "R11.retry-amplification", checks) {
		t.Fatal("unrelated checks are not paired")
	}
}

func TestDifferentKindsOfCallDoNotJoin(t *testing.T) {
	out := Join([]finding.Finding{pre("01.retry-backoff", "app.py", "summarize", 0.7, "genai")},
		[]finding.Finding{run("R11.retry-amplification", "app.py", "summarize", "db", 0.9)}, checks)
	for _, f := range out {
		if f.Origin == finding.OriginBoth {
			t.Fatal("a database signal must not join an AI-provider retry loop")
		}
	}
}

func TestHTTPViewOfAnAIProviderCallJoinsAtFunctionLevel(t *testing.T) {
	out := Join([]finding.Finding{pre("01.retry-backoff", "app.py", "summarize", 0.7, "genai")},
		[]finding.Finding{run("R11.retry-amplification", "app.py", "summarize", "genai", 0.9), run("R11.retry-amplification", "app.py", "summarize", "http", 0.9)}, checks)
	if len(out) != 1 || out[0].Origin != finding.OriginBoth || len(out[0].Evidence) != 2 {
		t.Fatalf("both views of the SDK's calls belong to the AI-provider loop: %+v", out)
	}
	if math.Abs(out[0].Evidence[1].Confidence-0.9*FunctionLevel) > 1e-9 {
		t.Fatalf("the HTTP view joins at function level: %v", out[0].Evidence[1].Confidence)
	}
}

func TestFunctionLevelJoinLowersConfidence(t *testing.T) {
	out := Join([]finding.Finding{pre("01.retry-backoff", "app.py", "checkout", 0.7)},
		[]finding.Finding{run("R11.retry-amplification", "app.py", "checkout", "http", 0.9)}, checks)
	f := out[0]
	if f.Origin != finding.OriginBoth || math.Abs(f.Evidence[0].Confidence-0.9*FunctionLevel) > 1e-9 {
		t.Fatalf("%+v", f)
	}
	if f.Evidence[0].LinkDetail != "matched to this code by function" {
		t.Fatalf("detail %q", f.Evidence[0].LinkDetail)
	}
}

func TestOtherFunctionsAndReposDoNotJoin(t *testing.T) {
	r := run("R11.retry-amplification", "app.py", "quote", "http", 0.9)
	other := run("R11.retry-amplification", "app.py", "checkout", "http", 0.9)
	other.Location.Repo = "billing"
	out := Join([]finding.Finding{pre("01.retry-backoff", "app.py", "checkout", 0.7, "http")}, []finding.Finding{r, other}, checks)
	for _, f := range out {
		if f.Origin == finding.OriginBoth {
			t.Fatalf("joined across functions or repositories: %+v", f)
		}
	}
	if len(out) != 3 {
		t.Fatalf("want 3 findings, got %d", len(out))
	}
}

func TestDeployedVersionIsNamedWhenCodeIsNewer(t *testing.T) {
	p := pre("01.retry-backoff", "app.py", "checkout", 0.7, "http")
	p.Location.Commit = "bbbbbbbbbbbbbbbb"
	r := run("R11.retry-amplification", "app.py", "checkout", "http", 0.9)
	r.Location.Commit = "aaaaaaaaaaaaaaaa"
	out := Join([]finding.Finding{p}, []finding.Finding{r}, checks)
	if d := out[0].Evidence[0].LinkDetail; d != "matched to this code by function and kind of call; seen in production on the deployed version (aaaaaaaaaaaa)" {
		t.Fatalf("detail %q", d)
	}
}
