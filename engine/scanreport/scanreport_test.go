// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package scanreport

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/finding"
)

func sample() Input {
	at := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	fs := []finding.Finding{
		{ID: "f1", CheckID: "22.retry-repeats-one-time-action", CheckVersion: 2, Category: "22", Origin: finding.OriginPreMerge, Weight: 0.9,
			Risk:     "A POST is retried without an idempotency key.",
			Location: finding.Location{File: "app.py", StartLine: 67, Symbol: "checkout"},
			Fix: &finding.Fix{Kind: finding.FixTemplate, Guidance: "Send one idempotency key on every attempt.", BehaviorNote: "The payment service sees the same key on retries.",
				Patch: "--- a/app.py\n+++ b/app.py\n@@ -64,3 +64,4 @@\n def checkout(order):\n+    key = str(uuid.uuid4())  # tomosu: 22\n     for attempt in range(3):\n-        r = requests.post(URL, json=order)\n+        r = requests.post(URL, json=order, headers={'Idempotency-Key': key})\n"},
			Reasoning: finding.Reasoning{WhatMatched: []string{"for loop retrying [requests.post]"}, WhyItMatters: "Charges twice."}},
		{ID: "f2", CheckID: "01.external-call-timeouts", CheckVersion: 3, Category: "01", Origin: finding.OriginPreMerge, Weight: 0.8,
			Risk:      "This outbound call can wait forever.",
			Location:  finding.Location{File: "app.py", StartLine: 40, Symbol: "price"},
			Fix:       &finding.Fix{Kind: finding.FixTemplate, Patch: "--- a\n+++ b\n", Before: "x", After: "y"},
			Reasoning: finding.Reasoning{WhatMatched: []string{"call to requests.get with no keyword arguments"}}},
		{ID: "f3", CheckID: "24.pro-stampede", CheckVersion: 1, Category: "24", Origin: finding.OriginPreMerge, Weight: 0.5,
			Risk:      "Popular cache entries expire together.",
			Location:  finding.Location{File: "services/catalogue/cache.py", StartLine: 12, Symbol: "get_product"},
			Fix:       &finding.Fix{Kind: finding.FixGuidance, Guidance: "Add a lock."},
			Reasoning: finding.Reasoning{WhatMatched: []string{"PRO-SECRET-FACTS cache.get then set with ttl"}}},
		{ID: "f4", CheckID: "ai.27", Title: "Fallback emits no signal", Category: "27", Origin: finding.OriginPreMerge, Weight: 0.4,
			Location: finding.Location{File: "worker.py", StartLine: 9, Symbol: "run"},
			Fix:      &finding.Fix{Kind: finding.FixAIDraft, Patch: "@@ -9,2 +9,3 @@\n     except Exception:\n+        log.exception(\"fallback used\")\n         return None\n"},
			Model:    &finding.ModelNote{Grounding: []string{"except without log"}}},
	}
	return Input{
		Product: "Tomosu", Agent: "Tomosu Agent", Repo: "acme/shop", Branch: "feature/checkout → v2", Commit: "0123456789abcdef",
		Visibility: "private", At: at, By: "ada-example", Files: 14, Lines: 2310, Languages: []string{"python"}, Rules: "dev-19f65a3",
		Model: "anthropic claude: 3 confirmed", Findings: fs, Generated: at,
		Detectors: map[string]Rule{
			"22.retry-repeats-one-time-action": {Name: "Retry repeats payments or other one-time actions", Version: 2, Analyzer: "cel", Prevents: "Duplicate charges."},
			"01.external-call-timeouts":        {Name: "External call timeouts", Version: 3, Analyzer: "cel"},
			"24.pro-stampede":                  {Name: "Cache stampede", Version: 1, Analyzer: "go:PRO-SECRET-ANALYZER", Pro: true},
		},
		Categories: map[string]string{"01": "Stability", "22": "Partial Failure & Retry Safety", "24": "Caching Resilience", "27": "Failure-Path Signal Coverage"},
	}
}

// text is the PDF's page text, inflated, for searching.
func text(t *testing.T, pdf []byte) string {
	t.Helper()
	var out strings.Builder
	re := regexp.MustCompile(`(?s)stream\r?\n(.*?)\r?\nendstream`)
	for _, m := range re.FindAllSubmatch(pdf, -1) {
		r, err := zlib.NewReader(bytes.NewReader(m[1]))
		if err != nil {
			out.Write(m[1])
			continue
		}
		b, _ := io.ReadAll(r)
		out.Write(b)
	}
	return out.String()
}

func TestWritesAPDFWithEverySection(t *testing.T) {
	var b bytes.Buffer
	if err := Write(&b, sample()); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b.Bytes(), []byte("%PDF-")) {
		t.Fatal("not a PDF")
	}
	if os.Getenv("SCANREPORT_OUT") != "" {
		_ = os.WriteFile(os.Getenv("SCANREPORT_OUT"), b.Bytes(), 0o644)
	}
	txt := text(t, b.Bytes())
	for _, want := range []string{"Pre-merge reliability report", "acme/shop", "At a glance", "Findings by severity",
		"Findings by problem category", "Problem categories", "Pattern detectors that fired", "How the rules decide", "Findings",
		"Retry repeats payments", "Partial Failure & Retry Safety", "New rule discovered by Tomosu Agent", "feature/checkout -> v2"} {
		if !strings.Contains(txt, want) {
			t.Errorf("report lacks %q", want)
		}
	}
}

// Pro detection logic, and the facts a Pro detector matched, never appear.
func TestNoProDetectionLogic(t *testing.T) {
	var b bytes.Buffer
	if err := Write(&b, sample()); err != nil {
		t.Fatal(err)
	}
	txt := text(t, b.Bytes())
	for _, secret := range []string{"PRO-SECRET-ANALYZER", "PRO-SECRET-FACTS"} {
		if strings.Contains(txt, secret) || bytes.Contains(b.Bytes(), []byte(secret)) {
			t.Errorf("report contains Pro detection detail %q", secret)
		}
	}
	if !strings.Contains(txt, "detection logic is protected") {
		t.Error("a Pro detector is not described as protected")
	}
	// The example match of a community detector is shown.
	if !strings.Contains(txt, "requests.get with no keyword arguments") {
		t.Error("community example match missing")
	}
}

// Recommended fixes come after the findings, grouped by how each fix was
// made in a fixed order, with the change itself; the explanation of how
// the rules decide is the appendix, last.
func TestRecommendedFixesAndAppendix(t *testing.T) {
	var b bytes.Buffer
	if err := Write(&b, sample()); err != nil {
		t.Fatal(err)
	}
	txt := text(t, b.Bytes())
	order := []string{"Pattern detectors that fired", "(Findings)", "(Recommended fixes)", "(Rule Passed with Code Fix)", "(Rule Passed with Guidance)", "(New rule discovered by Tomosu Agent)", "(How the rules decide)"}
	at := -1
	for _, w := range order {
		i := strings.Index(txt[max(at, 0):], strings.Trim(w, "()"))
		if strings.HasPrefix(w, "(") {
			i = strings.Index(txt[max(at, 0):], w)
		}
		if i < 0 {
			t.Fatalf("%q missing or out of order", w)
		}
		at = max(at, 0) + i + 1
	}
	for _, want := range []string{"Idempotency-Key", "Send one idempotency key", "Note: The payment service", "fallback used", "Add a lock.", "Appendix"} {
		if !strings.Contains(txt, want) {
			t.Errorf("report lacks %q", want)
		}
	}
	// An empty route shows in the tiles (as 0) but gets no section: the
	// sample has no fix drafted by the agent for a rule.
	if n := strings.Count(txt, "(Rule updated by "); n != 1 {
		t.Errorf("an empty route appears %d times, want only its tile", n)
	}
}

func TestEmptyScan(t *testing.T) {
	in := sample()
	in.Findings = nil
	var b bytes.Buffer
	if err := Write(&b, in); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text(t, b.Bytes()), "No reliability problems were found") {
		t.Error("an empty scan does not say so")
	}
}

// Many findings: the list is capped and says so; the report stays a few pages.
func TestManyFindings(t *testing.T) {
	in := sample()
	base := in.Findings[0]
	for i := 0; i < 200; i++ {
		f := base
		f.ID = "x" + string(rune('a'+i%26))
		f.Location.StartLine = i + 1
		in.Findings = append(in.Findings, f)
	}
	var b bytes.Buffer
	if err := Write(&b, in); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text(t, b.Bytes()), "most urgent of 204") {
		t.Error("capped list does not say how many there are")
	}
}

// The demo's real findings, when a scan's JSON is given, render too (a
// manual check: SCANREPORT_JSON=scan.json SCANREPORT_OUT=x.pdf go test).
func TestFromScanJSON(t *testing.T) {
	p := os.Getenv("SCANREPORT_JSON")
	if p == "" {
		t.Skip("SCANREPORT_JSON not set")
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Findings []finding.Finding `json:"findings"`
		Rules    string            `json:"rules_version"`
		Repo     string            `json:"repo"`
		Commit   string            `json:"commit"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	in := sample()
	in.Findings, in.Rules, in.Repo, in.Commit, in.Model, in.Detectors = s.Findings, s.Rules, s.Repo, s.Commit, "", nil
	in.Branch = "main"
	var b bytes.Buffer
	if err := Write(&b, in); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(os.Getenv("SCANREPORT_OUT"), b.Bytes(), 0o644)
}

// A runtime report describes one service as production shows it, in the
// same sections, and says where its fixes go.
func TestRuntimeReport(t *testing.T) {
	in := sample()
	in.Runtime = &Runtime{Service: "prod / shop-api", Window: "the last 15 minutes", Versions: []string{"c1"}, Instances: 2,
		Requests: 1200, ErrorRate: 0.042, P95Ms: 880, Endpoints: 5, Linked: 4, Index: "acme/shop@0123456 (commit)"}
	var b bytes.Buffer
	if err := Write(&b, in); err != nil {
		t.Fatal(err)
	}
	txt := text(t, b.Bytes())
	for _, want := range []string{"Runtime reliability report", "prod / shop-api", "4 of 5 endpoints linked to code",
		"acme/shop@0123456", "the last 15 minutes", "Recommended fixes", "default branch", "Investigate"} {
		if !strings.Contains(txt, want) {
			t.Errorf("runtime report lacks %q", want)
		}
	}
	for _, not := range []string{"Pre-merge reliability report", "PRE-MERGE SCAN", "before merging", "deleted when the scan ended"} {
		if strings.Contains(txt, not) {
			t.Errorf("runtime report says %q", not)
		}
	}
	in.Findings = nil
	b.Reset()
	if err := Write(&b, in); err != nil {
		t.Fatal(err)
	}
	if txt := text(t, b.Bytes()); !strings.Contains(txt, "Nothing production shows on this service needs a code change") {
		t.Error("an empty runtime report does not say so")
	}
}

// Text outside plain ASCII (dashes, arrows, ellipses, accents, superscripts)
// in a rule's risk or prevents line, or in a fix's explanation, must not
// break the report: measuring wrapped text used to read the font-encoded
// bytes back as UTF-8 and crash (index out of range [65533]).
func TestNonASCIITextDoesNotBreakTheReport(t *testing.T) {
	in := sample()
	odd := "Retries – with no backoff → O(n²) load… café “quoted” ‘single’ • bullet"
	for i := range in.Findings {
		in.Findings[i].Risk = odd
		in.Findings[i].Reasoning.WhyItMatters = odd
		in.Findings[i].Reasoning.WhyThisFix = odd
	}
	r := in.Detectors["22.retry-repeats-one-time-action"]
	r.Risk, r.Prevents = odd, odd
	in.Detectors["22.retry-repeats-one-time-action"] = r
	var b bytes.Buffer
	if err := Write(&b, in); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text(t, b.Bytes()), "Retries") {
		t.Error("the report lacks the rule's text")
	}
}
