// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
	"github.com/tomosuai/tomosu/engine/models"
)

func gateItem(id, file, patch string) *book.Item {
	return &book.Item{Name: "Call without a timeout", Finding: finding.Finding{ID: id, CheckID: "01.timeout", Severity: "High",
		Location: finding.Location{File: file}, Fix: &finding.Fix{Kind: finding.FixTemplate, Patch: patch, Edits: []finding.TextEdit{{Line: 1, Col: 1, Text: "x"}}}}}
}

// fakeGate is a CI/CD check with a settings object and a model that answers
// as told.
type fakeGate struct {
	set     config.CIGate
	pro     bool
	verdict models.GateVerdict
	err     error
	calls   int
	input   models.GateInput
}

func (f *fakeGate) gate() *ciGate {
	g := newCIGate(func() (config.CIGate, models.Config) { return f.set, models.Config{} }, func() bool { return f.pro })
	g.check = func(ctx context.Context, cfg models.Config, in models.GateInput) (models.GateVerdict, error) {
		f.calls++
		f.input = in
		return f.verdict, f.err
	}
	return g
}

func TestCIGateReviewDoesNothingUnlessOnAndPro(t *testing.T) {
	items := []*book.Item{gateItem("f1", "a.py", "@@\n-x\n+y\n")}
	for name, f := range map[string]*fakeGate{
		"off":     {set: config.CIGate{Enabled: false}, pro: true},
		"not pro": {set: config.CIGate{Enabled: true}, pro: false},
	} {
		if err := f.gate().review(context.Background(), items, nil); err != nil || f.calls != 0 {
			t.Errorf("%s: err %v, model calls %d (want none)", name, err, f.calls)
		}
	}
	if err := (*ciGate)(nil).review(context.Background(), items, nil); err != nil {
		t.Fatalf("no gate: %v", err)
	}
}

func TestCIGateReviewSkipsFindingsWithNoChange(t *testing.T) {
	f := &fakeGate{set: config.CIGate{Enabled: true}, pro: true, verdict: models.GateVerdict{Ready: true, Score: 100}}
	guidance := &book.Item{Finding: finding.Finding{ID: "g1", Fix: &finding.Fix{Kind: finding.FixGuidance, Guidance: "words only"}}}
	if err := f.gate().review(context.Background(), []*book.Item{guidance, {}}, nil); err != nil || f.calls != 0 {
		t.Fatalf("nothing to check, nothing to ask: err %v calls %d", err, f.calls)
	}
	if err := f.gate().review(context.Background(), []*book.Item{guidance, gateItem("f1", "a.py", "@@\n-x\n+y\n")}, nil); err != nil {
		t.Fatal(err)
	}
	if f.calls != 1 || len(f.input.Changes) != 1 || f.input.Changes[0].ID != "f1" {
		t.Fatalf("one call with the one change: %d %+v", f.calls, f.input)
	}
}

func TestCIGateReviewAsksOnceForTheWholeBatch(t *testing.T) {
	f := &fakeGate{set: config.CIGate{Enabled: true}, pro: true, verdict: models.GateVerdict{Ready: true, Score: models.GateThreshold}}
	items := []*book.Item{gateItem("f1", "a.py", "@@\n-x\n+y\n"), gateItem("f2", "b.js", "@@\n-1\n+2\n")}
	if err := f.gate().review(context.Background(), items, nil); err != nil {
		t.Fatalf("the pass mark itself is a pass: %v", err)
	}
	if f.calls != 1 || len(f.input.Changes) != 2 {
		t.Fatalf("one request for both changes: %d calls, %d changes", f.calls, len(f.input.Changes))
	}
	if c := f.input.Changes[1]; c.File != "b.js" || c.Language != "js" || c.Diff == "" || c.Title != "Call without a timeout" || c.Severity != "High" {
		t.Fatalf("what the model is told about a change: %+v", c)
	}
}

func TestCIGateReviewUsesThePersonsPromptOnlyInCustomMode(t *testing.T) {
	items := []*book.Item{gateItem("f1", "a.py", "@@\n-x\n+y\n")}
	f := &fakeGate{set: config.CIGate{Enabled: true, Mode: config.GateModeCustom, Prompt: "No auth changes."}, pro: true, verdict: models.GateVerdict{Ready: true, Score: 100}}
	_ = f.gate().review(context.Background(), items, nil)
	if f.input.Custom != "No auth changes." {
		t.Fatalf("custom mode sends the prompt: %q", f.input.Custom)
	}
	// Tomosu's own review: a saved prompt is left out.
	f = &fakeGate{set: config.CIGate{Enabled: true, Mode: config.GateModeTomosu, Prompt: "No auth changes."}, pro: true, verdict: models.GateVerdict{Ready: true, Score: 100}}
	_ = f.gate().review(context.Background(), items, nil)
	if f.input.Custom != "" {
		t.Fatalf("Tomosu mode must not send the custom prompt: %q", f.input.Custom)
	}
	// Custom mode with an empty prompt is Tomosu's own review.
	f = &fakeGate{set: config.CIGate{Enabled: true, Mode: config.GateModeCustom, Prompt: "  "}, pro: true, verdict: models.GateVerdict{Ready: true, Score: 100}}
	_ = f.gate().review(context.Background(), items, nil)
	if f.input.Custom != "" {
		t.Fatalf("an empty prompt is Tomosu's own review: %q", f.input.Custom)
	}
}

func TestCIGateReviewBlocksBelowTheMarkWithRecommendations(t *testing.T) {
	items := []*book.Item{gateItem("f1", "a.py", "@@\n-x\n+y\n")}
	issue := models.GateIssue{ID: "f1", File: "a.py", Line: 4, Severity: "high", Category: "security", Problem: "adds a secret", Recommendation: "read it from the environment"}
	for name, v := range map[string]models.GateVerdict{
		"just below": {Ready: true, Score: models.GateThreshold - 1, Summary: "close", Issues: []models.GateIssue{issue}},
		"not ready":  {Ready: false, Score: 95, Summary: "no", Issues: []models.GateIssue{issue}},
		"score zero": {Ready: true, Score: 0},
	} {
		f := &fakeGate{set: config.CIGate{Enabled: true}, pro: true, verdict: v}
		err := f.gate().review(context.Background(), items, nil)
		var gb *fixpr.GateBlocked
		if !errors.As(err, &gb) || !gb.Checked || gb.Threshold != models.GateThreshold || gb.Findings != 1 {
			t.Fatalf("%s: want a blocked verdict, got %v", name, err)
		}
		if len(v.Issues) > 0 && (len(gb.Issues) != 1 || gb.Issues[0].Recommendation != "read it from the environment" || gb.Issues[0].Line != 4) {
			t.Fatalf("%s: the recommendations must reach the person: %+v", name, gb.Issues)
		}
	}
}

func TestCIGateThatCannotRunNeverLetsAPullRequestThrough(t *testing.T) {
	items := []*book.Item{gateItem("f1", "a.py", "@@\n-x\n+y\n")}
	for err, want := range map[error]string{
		models.ErrNoTomosuAccount:   "sign in",
		models.ErrNotPro:            "Pro feature",
		models.ErrGateTooLarge:      "fewer findings",
		context.DeadlineExceeded:    "in time",
		errors.New("provider down"): "provider down",
	} {
		f := &fakeGate{set: config.CIGate{Enabled: true}, pro: true, err: err}
		got := f.gate().review(context.Background(), items, nil)
		var gb *fixpr.GateBlocked
		if !errors.As(got, &gb) || gb.Checked || !strings.Contains(gb.Reason, want) {
			t.Errorf("%v: want an unchecked block saying %q, got %v", err, want, got)
		}
	}
}

func TestCIGateDiffFallsBackToBeforeAndAfter(t *testing.T) {
	d := gateDiff(&finding.Fix{Before: "a = 1\nb = 2\n", After: "a = 1\nb = 3\n"})
	if !strings.Contains(d, "-b = 2") || !strings.Contains(d, "+b = 3") {
		t.Fatalf("a fix with no patch is shown as before and after: %q", d)
	}
}

func TestConsoleKeepsTheCICDPromptAndNeedsNoRestart(t *testing.T) {
	e := startConsole(t, "")
	// Free text with line breaks (a browser sends CRLF) is saved as written.
	prompt := "Reject any change that touches authentication.\r\nEvery new network call needs a timeout."
	code, out := e.post(t, "/api/settings", url.Values{"set.ci_gate.mode": {"custom"}, "set.ci_gate.prompt": {prompt}})
	if code != 200 {
		t.Fatalf("save: %d %v", code, out)
	}
	if out["restart"] != false {
		t.Fatalf("the CI/CD check is read when it is used: no restart needed, got %v", out["restart"])
	}
	cfg, err := config.Load(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CIGate.Mode != config.GateModeCustom || cfg.CIGate.Prompt != "Reject any change that touches authentication.\nEvery new network call needs a timeout." {
		t.Fatalf("saved: %+v", cfg.CIGate)
	}
	b, _ := os.ReadFile(e.cfg)
	if !strings.Contains(string(b), "# test config") {
		t.Fatalf("the file's comments are kept:\n%s", b)
	}
	// Saving the same text again (the browser sends CRLF again) is no change.
	if _, out := e.post(t, "/api/settings", url.Values{"set.ci_gate.prompt": {prompt}}); out["saved"] != nil {
		t.Fatalf("the same prompt is not a change: %v", out["saved"])
	}
	// Other settings still say a restart is needed.
	if _, out := e.post(t, "/api/settings", url.Values{"set.llm.max_calls": {"9"}}); out["restart"] != true {
		t.Fatalf("a model setting still needs a restart: %v", out["restart"])
	}
	// The limits are checked before anything is saved.
	if code, _ := e.post(t, "/api/settings", url.Values{"set.ci_gate.mode": {"sometimes"}}); code != 400 {
		t.Fatalf("an unknown mode must be refused, got %d", code)
	}
	if code, _ := e.post(t, "/api/settings", url.Values{"set.ci_gate.prompt": {strings.Repeat("x", config.MaxGatePrompt+1)}}); code != 400 {
		t.Fatalf("a prompt over the limit must be refused, got %d", code)
	}
	// Without a Pro plan the check cannot be turned on.
	if code, _ := e.post(t, "/api/settings", url.Values{"set.ci_gate.enabled": {"true"}}); code != 403 {
		t.Fatalf("turning the check on without Pro must be refused, got %d", code)
	}
}

const gateSrc = "import requests\n\n\ndef fetch(u):\n    r = requests.get(u)\n    return r.text\n"

func gateFixOf(diff string) models.GateFix {
	return models.GateFix{ID: "f1", File: "app/pay.py", Diff: diff}
}

func gateFileItem() *book.Item {
	return &book.Item{Name: "Call without a timeout", Finding: finding.Finding{ID: "f1", CheckID: "01.timeout",
		Location: finding.Location{Repo: "acme/shop", File: "app/pay.py"}}}
}

func TestCIGateFixThatAppliesAndParsesIsChecked(t *testing.T) {
	g := (&fakeGate{}).gate()
	diff := "@@ -3,4 +3,4 @@\n \n \n def fetch(u):\n-    r = requests.get(u)\n+    r = requests.get(u, timeout=5)\n     return r.text\n"
	files := func(ctx context.Context, it *book.Item) ([]byte, error) { return []byte(gateSrc), nil }
	got, ok := g.verifyFix(context.Background(), gateFileItem(), gateFixOf(diff), files)
	if !ok || !got.Checked || got.Note != "" || len(got.Safety) == 0 {
		t.Fatalf("a corrected fix that applies and parses is checked: %+v ok=%v", got, ok)
	}
	if got.ID != "f1" || got.Diff != diff {
		t.Fatalf("it is the same diff: %+v", got)
	}
}

func TestCIGateFixThatCannotBeTrustedIsDropped(t *testing.T) {
	g := (&fakeGate{}).gate()
	files := func(ctx context.Context, it *book.Item) ([]byte, error) { return []byte(gateSrc), nil }
	for name, diff := range map[string]string{
		"does not apply":      "@@ -3,3 +3,3 @@\n def other(u):\n-    r = something_else(u)\n+    r = requests.get(u, timeout=5)\n     return r.text\n",
		"breaks syntax":       "@@ -3,4 +3,4 @@\n \n \n def fetch(u):\n-    r = requests.get(u)\n+    r = requests.get(u, timeout=\n     return r.text\n",
		"changes a signature": "@@ -3,4 +3,4 @@\n \n \n-def fetch(u):\n+def fetch(u, extra):\n     r = requests.get(u)\n     return r.text\n",
	} {
		if got, ok := g.verifyFix(context.Background(), gateFileItem(), gateFixOf(diff), files); ok {
			t.Errorf("%s: must be dropped, got %+v", name, got)
		}
	}
	if _, ok := g.verifyFix(context.Background(), nil, gateFixOf("@@\n-a\n+b\n"), files); ok {
		t.Error("a fix for a finding that is not in the batch is dropped")
	}
}

func TestCIGateFixThatCannotBeTriedIsOfferedAndLabelled(t *testing.T) {
	g := (&fakeGate{}).gate()
	diff := "@@ -3,4 +3,4 @@\n \n \n def fetch(u):\n-    r = requests.get(u)\n+    r = requests.get(u, timeout=5)\n     return r.text\n"
	// No way to read the file (a code host the engine has no token for).
	got, ok := g.verifyFix(context.Background(), gateFileItem(), gateFixOf(diff), nil)
	if !ok || got.Checked || !strings.Contains(got.Note, "not checked against the file") {
		t.Fatalf("offered, labelled not checked: %+v ok=%v", got, ok)
	}
	// The file could not be read now.
	got, ok = g.verifyFix(context.Background(), gateFileItem(), gateFixOf(diff), func(ctx context.Context, it *book.Item) ([]byte, error) { return nil, errors.New("404") })
	if !ok || got.Checked || !strings.Contains(got.Note, "could not be read") {
		t.Fatalf("an unreadable file is not a reason to hide the fix: %+v ok=%v", got, ok)
	}
	// A language the engine does not index: it applies, its syntax is not checked.
	it := gateFileItem()
	it.Location.File = "notes.txt"
	got, ok = g.verifyFix(context.Background(), it, gateFixOf("@@ -1 +1 @@\n-old\n+new\n"), func(ctx context.Context, it *book.Item) ([]byte, error) { return []byte("old\n"), nil })
	if !ok || !got.Checked || !strings.Contains(got.Note, "syntax was not checked") {
		t.Fatalf("applies but unparsed: %+v ok=%v", got, ok)
	}
}

func TestCIGateReviewReturnsTheCorrectedFixAndWhatWasChecked(t *testing.T) {
	diff := "@@ -3,4 +3,4 @@\n \n \n def fetch(u):\n-    r = requests.get(u)\n+    r = requests.get(u, timeout=5)\n     return r.text\n"
	f := &fakeGate{set: config.CIGate{Enabled: true}, pro: true, verdict: models.GateVerdict{Ready: false, Score: 40, Summary: "no",
		Issues: []models.GateIssue{{ID: "f1", File: "app/pay.py", Line: 5, Severity: "high", Problem: "p", Recommendation: "r"}},
		Fixes:  []models.GateFix{{ID: "f1", File: "app/pay.py", Diff: diff}}}}
	files := func(ctx context.Context, it *book.Item) ([]byte, error) { return []byte(gateSrc), nil }
	it := gateFileItem()
	it.Fix = &finding.Fix{Kind: finding.FixTemplate, Patch: "@@ -5 +5 @@\n-    r = requests.get(u)\n+    r = requests.get(u, timeout=1)\n", Edits: []finding.TextEdit{{Line: 5, Col: 1, Text: "x"}}}
	err := f.gate().review(context.Background(), []*book.Item{it}, files)
	var gb *fixpr.GateBlocked
	if !errors.As(err, &gb) || len(gb.Fixes) != 1 || !gb.Fixes[0].Checked || gb.FixFor("f1") == nil || gb.FixFor("nope") != nil {
		t.Fatalf("the blocked result carries the checked corrected fix: %+v (%v)", gb, err)
	}
	if gb.Repo != "acme/shop" || len(gb.IDs) != 1 || gb.IDs[0] != "f1" {
		t.Fatalf("it says which findings and repository were checked: %+v", gb)
	}
}

func TestServiceKeepsTheChecksAnswerOnTheFindingAndClearsItOnAPass(t *testing.T) {
	b, _, _ := booktest.Setup(t, "../../..", true)
	ctx := context.Background()
	all, err := b.List(ctx, book.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	var it *book.Item
	for i := range all {
		if all[i].CheckID == "01.retry-backoff" && all[i].Location.Symbol == "checkout" {
			it = &all[i]
		}
	}
	if it == nil || !it.Fix.HasChange() {
		t.Fatal("the demo's checkout finding with a fix is needed")
	}
	src, _ := os.ReadFile("../../../demo/shop/app.py")
	files := func(ctx context.Context, x *book.Item) ([]byte, error) { return src, nil }
	// A corrected fix that applies to the demo file: the rule's own patch.
	f := &fakeGate{set: config.CIGate{Enabled: true}, pro: true, verdict: models.GateVerdict{Ready: false, Score: 40, Summary: "no",
		Issues: []models.GateIssue{{ID: it.ID, File: it.Location.File, Line: 3, Severity: "high", Category: "security", Problem: "p", Recommendation: "r"}},
		Fixes:  []models.GateFix{{ID: it.ID, File: it.Location.File, Diff: it.Fix.Patch}}}}
	s := &fixPRService{recs: b, gate: f.gate()}

	err = s.check(ctx, []*book.Item{it}, files)
	var gb *fixpr.GateBlocked
	if !errors.As(err, &gb) {
		t.Fatalf("blocked: %v", err)
	}
	got, _ := b.Get(ctx, it.ID)
	if got.Review == nil || got.Review.Score != 40 || len(got.Review.Issues) != 1 || got.Review.CorrectedPatch != it.Fix.Patch || !got.Review.CorrectedChecked {
		t.Fatalf("the finding keeps what the check said and the corrected fix: %+v", got.Review)
	}

	// A pass clears what was offered.
	f.verdict = models.GateVerdict{Ready: true, Score: 100}
	if err := s.check(ctx, []*book.Item{it}, files); err != nil {
		t.Fatalf("passes: %v", err)
	}
	if got, _ := b.Get(ctx, it.ID); got.Review != nil {
		t.Fatalf("an offered answer is cleared once the change passes: %+v", got.Review)
	}

	// A check that could not run stores nothing.
	f.err = models.ErrNoTomosuAccount
	if err := s.check(ctx, []*book.Item{it}, files); err == nil {
		t.Fatal("not checked: no pull request")
	}
	if got, _ := b.Get(ctx, it.ID); got.Review != nil {
		t.Fatal("a check that could not run says nothing about the findings")
	}
}
