// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"encoding/json"
	"fmt"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/rules"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/config"
)

// provider is a fake OpenAI-compatible endpoint that records every request.
type provider struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []string
	// inFlight and peak count requests being answered at once.
	inFlight, peak int
}

// maxInFlight is the most requests the provider was answering at the same time.
func (p *provider) maxInFlight() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.peak
}

func (p *provider) hits() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.bodies)
}

func (p *provider) body(i int) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.bodies[i]
}

// fakeProvider answers every request with status and content (the text of
// the model's message).
func fakeProvider(t *testing.T, status int, content string) *provider {
	t.Helper()
	return fakeProviderHook(t, status, content, nil)
}

// fakeProviderHook is fakeProvider that also runs hook (when set) on every
// request, before answering.
func fakeProviderHook(t *testing.T, status int, content string, hook func()) *provider {
	t.Helper()
	p := &provider{}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.inFlight++
		p.peak = max(p.peak, p.inFlight)
		p.mu.Unlock()
		defer func() { p.mu.Lock(); p.inFlight--; p.mu.Unlock() }()
		if hook != nil {
			hook()
		}
		b, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.bodies = append(p.bodies, string(b))
		p.mu.Unlock()
		if status != http.StatusOK {
			http.Error(w, "boom", status)
			return
		}
		reply, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": content}}}})
		w.Write(reply)
	}))
	t.Cleanup(p.Close)
	return p
}

// fakeProviderSeq answers each request with reply(body).
func fakeProviderSeq(t *testing.T, reply func(body string) string) *provider {
	t.Helper()
	p := &provider{}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.bodies = append(p.bodies, string(b))
		p.mu.Unlock()
		out, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": reply(string(b))}}}})
		w.Write(out)
	}))
	t.Cleanup(p.Close)
	return p
}

// configFor writes a config.yaml for a scan of src with the given rules, and
// returns its path. llmYAML is the body of the llm: section.
func configFor(t *testing.T, src, rulesDir, extra, llmYAML string) string {
	t.Helper()
	dir := t.TempDir()
	body := fmt.Sprintf("version: 1\npath: %s\nrules: %s\ndata_dir: %s\nformat: json\n%s\nllm:\n%s", src, rulesDir, t.TempDir(), extra, llmYAML)
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func llmOn(url string) string {
	return fmt.Sprintf("  enabled: true\n  provider: openai-compatible\n  model: test-model\n  base_url: %s\n  max_functions: 2\n", url)
}

// cleanSource has functions the rules do not flag.
func cleanSource(t *testing.T) string {
	t.Helper()
	src := t.TempDir()
	code := "def total(items):\n    result = 0\n    for i in items:\n        result += i\n    return result\n\n\ndef label(name):\n    prefix = 'user-'\n    return prefix + name\n"
	if err := os.WriteFile(filepath.Join(src, "mod.py"), []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	return src
}

type jsonReport struct {
	Findings []struct {
		ID       string
		CheckID  string `json:"check_id"`
		Title    string
		Category string
		Risk     string
		Location struct {
			File      string
			StartLine int `json:"start_line"`
		}
		Fix struct{ Kind, Guidance, Patch string }
	}
}

// decodeFirst decodes the JSON report at the start of out, ignoring the
// notes printed after it.
func decodeFirst(t *testing.T, out string, v any) {
	t.Helper()
	i := strings.Index(out, "{")
	if i < 0 {
		t.Fatalf("no JSON in:\n%s", out)
	}
	if err := json.NewDecoder(strings.NewReader(out[i:])).Decode(v); err != nil {
		t.Fatalf("bad JSON: %v\n%s", err, out)
	}
}

func parseReport(t *testing.T, out string) jsonReport {
	t.Helper()
	var rep jsonReport
	start := strings.Index(out, "{")
	if start < 0 {
		t.Fatalf("no JSON report in:\n%s", out)
	}
	dec := json.NewDecoder(strings.NewReader(out[start:]))
	if err := dec.Decode(&rep); err != nil {
		t.Fatalf("bad JSON report: %v\n%s", err, out)
	}
	return rep
}

func TestScanTakesEverythingFromTheConfig(t *testing.T) {
	rulesDir, src := scanFixture(t)
	cfg := configFor(t, src, rulesDir, "", "  enabled: false\n")
	out, err := cli(t, "scan", "--config", cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	rep := parseReport(t, out)
	if len(rep.Findings) != 1 || rep.Findings[0].Location.File != "svc/client.py" {
		t.Fatalf("want the one finding from the configured path:\n%s", out)
	}
}

func TestScanWithoutAPathOrConfigSaysHowToSetUp(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("TOMOSU_CONFIG", "")
	_, err := cli(t, "scan")
	var ce codeError
	if exitCode(err) != exitScanError || !asCode(err, &ce) || !strings.Contains(ce.msg, "config init") || !strings.Contains(ce.msg, "scan <path>") {
		t.Fatalf("want exit %d with setup advice, got %v", exitScanError, err)
	}
}

func asCode(err error, ce *codeError) bool {
	for e := err; e != nil; {
		if c, ok := e.(codeError); ok {
			*ce = c
			return true
		}
		u, ok := e.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		e = u.Unwrap()
	}
	return false
}

func TestAStaleConfigIsReportedWhenItIsNeeded(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("TOMOSU_CONFIG", "")
	os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("version: 0\npath: .\n"), 0o600)
	_, err := cli(t, "scan")
	var ce codeError
	if exitCode(err) != exitScanError || !asCode(err, &ce) || !strings.Contains(ce.msg, "config.yaml") || !strings.Contains(ce.msg, "out of date") {
		t.Fatalf("want an out-of-date message naming the file, got %v", err)
	}
	// With a path on the command line the config is not needed: warn, carry on.
	rulesDir, src := scanFixture(t)
	out, err := cli(t, "scan", src, "--rules", rulesDir, "--format", "json")
	if err != nil || !strings.Contains(out, "warning: ignoring the config file") || len(parseReport(t, out).Findings) != 1 {
		t.Fatalf("a stale default config must only warn when a path is given: %v\n%s", err, out)
	}
	// A config the user named must always be valid.
	if _, err := cli(t, "scan", src, "--rules", rulesDir, "--config", filepath.Join(dir, "config.yaml")); exitCode(err) != exitScanError {
		t.Fatalf("a named stale config must fail, got %v", err)
	}
}

func TestTheCommandLineBeatsTheConfig(t *testing.T) {
	rulesDir, src := scanFixture(t)
	empty := t.TempDir()
	cfg := configFor(t, empty, rulesDir, "", "  enabled: false\n")
	out, err := cli(t, "scan", src, "--config", cfg, "--format", "text")
	if err != nil || !strings.Contains(out, "[Pre-merge review] Marker check") || strings.HasPrefix(strings.TrimSpace(out), "{") {
		t.Fatalf("the path and --format given on the command line must win:\n%v\n%s", err, out)
	}
}

func TestTheFallbackOffNeverCallsAModel(t *testing.T) {
	rulesDir, src := scanFixture(t)
	for name, source := range map[string]string{"zero findings": cleanSource(t), "guidance-only finding": src} {
		p := fakeProvider(t, 200, "[]")
		cfg := configFor(t, source, rulesDir, "", fmt.Sprintf("  enabled: false\n  provider: openai-compatible\n  model: m\n  base_url: %s\n  api_key: sk-never-sent-1234567890abcdef\n", p.URL))
		if out, err := cli(t, "scan", "--config", cfg); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		if p.hits() != 0 {
			t.Errorf("%s: a request was sent although llm.enabled is false", name)
		}
	}
}

func TestZeroMatchesAskTheModelToReviewTheCode(t *testing.T) {
	rulesDir, _ := scanFixture(t)
	src := cleanSource(t) // two functions: total (5 lines) and label (3 lines)
	p := fakeProvider(t, 200, "```json\n"+`[
	  {"function":1,"category":"01","line":2,"title":"Unbounded accumulation","risk":"A very large input keeps a worker busy.","recommendation":"Cap the input size."},
	  {"function":2,"category":"01","line":2,"title":"Unbounded accumulation","risk":"Same words, other function.","recommendation":"Cap the input size."},
	  {"function":1,"category":"99","line":2,"title":"Not a category","risk":"x","recommendation":"y"},
	  {"function":1,"category":"01","line":900,"title":"Outside the function","risk":"x","recommendation":"y"},
	  {"function":2,"category":"01","line":4,"title":"Past the end of function 2","risk":"x","recommendation":"y"},
	  {"function":7,"category":"01","line":1,"title":"No such function","risk":"x","recommendation":"y"}
	]`+"\n```")
	// draft: false keeps this test to the review request alone.
	cfg := configFor(t, src, rulesDir, "", llmOn(p.URL)+"  draft: false\n")
	out, err := cli(t, "scan", "--config", cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p.hits() != 1 {
		t.Fatalf("both functions fit one request, got %d requests", p.hits())
	}
	rep := parseReport(t, out)
	if len(rep.Findings) != 2 {
		t.Fatalf("want exactly the two valid suggestions, one per function:\n%s", out)
	}
	for _, f := range rep.Findings {
		if f.CheckID != "ai.01" || f.Category != "01" || f.Title != "Unbounded accumulation" || f.Fix.Kind != "guidance" || !strings.Contains(f.Fix.Guidance, "Cap the input") {
			t.Errorf("unexpected finding: %+v", f)
		}
	}
	if !strings.Contains(out, "Making 1 request(s) with 2 function(s)") {
		t.Errorf("the user must be told what is sent:\n%s", out)
	}
	// What was sent: the taxonomy from the loaded rules and both functions,
	// never logic.
	body := p.body(0)
	for _, want := range []string{"01 Stability", "### FUNCTION 1", "### FUNCTION 2", "def total(items)", "def label(name)"} {
		if !strings.Contains(body, want) {
			t.Errorf("the request lacks %q:\n%s", want, body)
		}
	}
	for _, banned := range []string{"LOGICMARKER", "site.callee", "weight"} {
		if strings.Contains(body, banned) {
			t.Errorf("the request carried %q", banned)
		}
	}
}

func TestReviewOnlyFilesWhatTheLoadedRulesNameAsCategories(t *testing.T) {
	rulesDir, _ := scanFixture(t)
	p := fakeProvider(t, 200, "[]")
	cfg := configFor(t, cleanSource(t), rulesDir, "", llmOn(p.URL))
	if _, err := cli(t, "scan", "--config", cfg); err != nil {
		t.Fatal(err)
	}
	if p.hits() == 0 || !strings.Contains(p.body(0), "- 01 Stability") || strings.Contains(p.body(0), "- 13 ") {
		t.Fatalf("the prompt must list exactly the loaded rules' categories:\n%s", p.body(0))
	}
}

func TestAFindingWithoutADropInFixGetsAModelDraft(t *testing.T) {
	rulesDir, src := scanFixture(t)
	file := filepath.Join(src, "svc", "client.py")
	before, _ := os.ReadFile(file)
	p := fakeProvider(t, 200, "```python\ndef fetch(u):\n    return requests.get(u, timeout=10)\n```")
	cfg := configFor(t, src, rulesDir, "", llmOn(p.URL))
	out, err := cli(t, "scan", "--config", cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p.hits() != 1 {
		t.Fatalf("want exactly one draft request, got %d", p.hits())
	}
	rep := parseReport(t, out)
	if len(rep.Findings) != 1 || rep.Findings[0].CheckID != "01.marker" || rep.Findings[0].Fix.Kind != "ai-draft" || !strings.Contains(rep.Findings[0].Fix.Patch, "timeout=10") {
		t.Fatalf("the rule finding must carry the model's verified draft:\n%s", out)
	}
	if !strings.Contains(p.body(0), "Category: 01 Stability") {
		t.Errorf("the draft prompt should name the category:\n%s", p.body(0))
	}
	if after, _ := os.ReadFile(file); string(after) != string(before) {
		t.Fatal("a model draft was written to the checkout")
	}
}

func TestADropInFixIsValidatedButNeverChanged(t *testing.T) {
	rulesDir, src, _ := fixFixture(t)
	// Case 1: the model doubts the finding. It stays, with its template fix.
	p := fakeProvider(t, 200, `[{"function":1,"problem":1,"verdict":"doubtful","reason":"a session default timeout is set elsewhere"}]`)
	cfg := configFor(t, src, rulesDir, "", llmOn(p.URL)+"  review: false\n")
	out, err := cli(t, "scan", "--config", cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p.hits() != 1 || !strings.Contains(p.body(0), "Proposed fix") || !strings.Contains(p.body(0), "timeout=5") {
		t.Fatalf("one validate request showing the template fix, got %d", p.hits())
	}
	var rep struct {
		Findings []struct {
			Fix   struct{ Kind, Patch string }
			Model struct{ Verdict, Reason string }
		}
		Model struct{ Confirmed, Doubted, Requests int }
	}
	decodeFirst(t, out, &rep)
	if len(rep.Findings) != 1 || rep.Findings[0].Fix.Kind != "template" || !strings.Contains(rep.Findings[0].Fix.Patch, "timeout=5") {
		t.Fatalf("the rule finding and its template fix must be unchanged:\n%s", out)
	}
	if rep.Findings[0].Model.Verdict != "doubtful" || rep.Model.Doubted != 1 || rep.Model.Requests != 1 {
		t.Fatalf("the verdict must be recorded and counted:\n%s", out)
	}
	if !strings.Contains(out, finding.Agent()+" (") || !strings.Contains(out, "1 doubted") {
		t.Errorf("the closing summary line is missing:\n%s", out)
	}

	// hide_doubted hides it; validate: false never asks.
	p = fakeProvider(t, 200, `[{"function":1,"problem":1,"verdict":"doubtful","reason":"handled elsewhere"}]`)
	out, _ = cli(t, "scan", "--config", configFor(t, src, rulesDir, "", llmOn(p.URL)+"  review: false\n  hide_doubted: true\n"))
	if n := len(parseReport(t, out).Findings); n != 0 {
		t.Errorf("hide_doubted must hide the doubted finding, got %d", n)
	}
	p = fakeProvider(t, 200, "unused")
	if out, err := cli(t, "scan", "--config", configFor(t, src, rulesDir, "", llmOn(p.URL)+"  validate: false\n  review: false\n")); err != nil || p.hits() != 0 {
		t.Fatalf("validate: false must not ask: %d %v\n%s", p.hits(), err, out)
	}
}

func TestAnUnsuitableTemplateFixGetsAnAlternativeDraft(t *testing.T) {
	rulesDir, src, _ := fixFixture(t)
	var n int
	var mu sync.Mutex
	p := fakeProviderSeq(t, func(body string) string {
		mu.Lock()
		defer mu.Unlock()
		n++
		if n == 1 {
			return `[{"function":1,"problem":1,"verdict":"fix-unsuitable","reason":"the call needs a connect and read timeout"}]`
		}
		return "=== FUNCTION 1 ===\n```python\ndef fetch(u):\n    return requests.get(u, timeout=(3, 10))\n```"
	})
	out, err := cli(t, "scan", "--config", configFor(t, src, rulesDir, "", llmOn(p.URL)+"  review: false\n"))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var rep struct {
		Findings []struct {
			Fix   struct{ Kind, Patch string }
			Model struct {
				Verdict        string
				Steps          []string
				AlternativeFix *struct{ Kind, Patch string } `json:"alternative_fix"`
			}
		}
	}
	decodeFirst(t, out, &rep)
	f := rep.Findings[0]
	if f.Fix.Kind != "template" || !strings.Contains(f.Fix.Patch, "timeout=5") {
		t.Fatalf("the template fix must not change:\n%s", out)
	}
	if f.Model.Verdict != "fix-unsuitable" || f.Model.AlternativeFix == nil || !strings.Contains(f.Model.AlternativeFix.Patch, "timeout=(3, 10)") {
		t.Fatalf("want an alternative AI draft next to the template fix:\n%s", out)
	}
	if len(f.Model.Steps) < 2 {
		t.Errorf("every agent step must be recorded: %v", f.Model.Steps)
	}
}

func TestAFailedDraftIsRepairedWithTheReason(t *testing.T) {
	rulesDir, src := scanFixture(t)
	var n int
	var mu sync.Mutex
	p := fakeProviderSeq(t, func(body string) string {
		mu.Lock()
		defer mu.Unlock()
		n++
		if n == 1 { // changes the signature: rejected
			return "VERDICT 1: confirmed\n```python\ndef fetch(u, retries=3):\n    return requests.get(u, timeout=10)\n```"
		}
		if !strings.Contains(body, "rejected by automatic verification") {
			return "no feedback was sent"
		}
		return "```python\ndef fetch(u):\n    return requests.get(u, timeout=10)\n```"
	})
	out, err := cli(t, "scan", "--config", configFor(t, src, rulesDir, "", llmOn(p.URL)+"  review: false\n"))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p.hits() != 2 {
		t.Fatalf("want the draft and one repair, got %d requests", p.hits())
	}
	f := parseReport(t, out).Findings
	if len(f) != 1 || f[0].Fix.Kind != "ai-draft" || strings.Contains(f[0].Fix.Patch, "retries") {
		t.Fatalf("the repaired draft must be attached:\n%s", out)
	}
	if !strings.Contains(out, `"verdict": "confirmed"`) {
		t.Errorf("case 2 carries a verdict from the same request:\n%s", out)
	}
}

// AI-suggested findings next to rule findings are shown by default, and `show_suggested: false` keeps them in shadow.
func TestSuggestionsNextToRuleFindingsShownUnlessTurnedOff(t *testing.T) {
	rulesDir, src := scanFixture(t)
	other := "\n\ndef total(items):\n    result = 0\n    for i in items:\n        result += i\n    return result\n"
	f, _ := os.OpenFile(filepath.Join(src, "svc", "client.py"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(other)
	f.Close()
	p := fakeProviderSeq(t, func(body string) string {
		if strings.Contains(body, "production-reliability reviewer") {
			return `[{"function":1,"category":"01","line":2,"end_line":2,"quote":"result = 0","title":"Unbounded","risk":"r","recommendation":"x"}]`
		}
		return "nothing"
	})
	out, err := cli(t, "scan", "--config", configFor(t, src, rulesDir, "", llmOn(p.URL)+"  show_suggested: false\n"))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, f := range parseReport(t, out).Findings {
		if strings.HasPrefix(f.CheckID, "ai.") {
			t.Fatalf("show_suggested: false must keep AI-suggested findings in shadow:\n%s", out)
		}
	}
	if !strings.Contains(out, "1 new pattern (1 in shadow)") {
		t.Errorf("the shadow suggestion must be counted:\n%s", out)
	}
	out, _ = cli(t, "scan", "--config", configFor(t, src, rulesDir, "", llmOn(p.URL)))
	var ai, rule int
	for i, f := range parseReport(t, out).Findings {
		if strings.HasPrefix(f.CheckID, "ai.") {
			ai = i + 1
		} else if rule == 0 {
			rule = i + 1
		}
	}
	if ai == 0 {
		t.Fatalf("by default the AI-suggested finding is shown next to rule findings:\n%s", out)
	}
	if rule == 0 || ai < rule {
		t.Errorf("AI-suggested findings rank below rule findings:\n%s", out)
	}
}

func TestUngroundedClaimsAreDropped(t *testing.T) {
	rulesDir, _ := scanFixture(t)
	src := cleanSource(t)
	p := fakeProvider(t, 200, `[
	  {"function":1,"category":"01","line":2,"quote":"this code is not there","title":"Wrong quote","risk":"r","recommendation":"x"},
	  {"function":1,"category":"01","line":2,"quote":"result = 0","title":"Right quote","risk":"r","recommendation":"x"}
	]`)
	out, err := cli(t, "scan", "--config", configFor(t, src, rulesDir, "", llmOn(p.URL)+"  draft: false\n"))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	fs := parseReport(t, out).Findings
	if len(fs) != 1 || fs[0].Title != "Right quote" {
		t.Fatalf("only the grounded claim may be kept:\n%s", out)
	}
	if !strings.Contains(out, `"ungrounded": 1`) {
		t.Errorf("the dropped claim must be counted:\n%s", out)
	}
}

func TestModelOffOrFailingLeavesFindingsIdentical(t *testing.T) {
	rulesDir, src, _ := fixFixture(t)
	data := t.TempDir()
	base, err := cli(t, "scan", src, "--rules", rulesDir, "--data-dir", data, "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	strip := func(s string) string {
		var rep map[string]any
		decodeFirst(t, s, &rep)
		delete(rep, "model")
		for _, f := range rep["findings"].([]any) {
			delete(f.(map[string]any), "created_at")
		}
		b, _ := json.Marshal(rep)
		return string(b)
	}
	for name, status := range map[string]int{"failing": 500, "slow": 200} {
		hook := func() {}
		llm := ""
		if name == "slow" {
			hook = func() { time.Sleep(2 * time.Second) }
			llm = "  max_run_time: 300ms\n"
		}
		p := fakeProviderHook(t, status, "[]", hook)
		cfg := configFor(t, src, rulesDir, "", llmOn(p.URL)+llm)
		out, err := cli(t, "scan", "--config", cfg)
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		if strip(out) != strip(base) {
			t.Errorf("%s provider changed the findings:\n%s\nvs\n%s", name, strip(out), strip(base))
		}
	}
}

func TestADraftThatFailsVerificationLeavesTheGuidance(t *testing.T) {
	rulesDir, src := scanFixture(t)
	p := fakeProvider(t, 200, "```python\ndef fetch(u, retries=3):\n    return requests.get(u, timeout=10)\n```")
	cfg := configFor(t, src, rulesDir, "", llmOn(p.URL))
	out, err := cli(t, "scan", "--config", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if f := parseReport(t, out).Findings; len(f) != 1 || f[0].Fix.Kind != "guidance" || f[0].Fix.Patch != "" {
		t.Fatalf("an unsafe draft must be dropped:\n%s", out)
	}
}

func TestAFailingProviderNeverChangesTheFindings(t *testing.T) {
	rulesDir, src := scanFixture(t)
	key := "sk-live-key-1234567890abcdefghijkl"
	p := fakeProvider(t, 500, "")
	cfg := configFor(t, src, rulesDir, "", fmt.Sprintf("  enabled: true\n  provider: openai\n  model: m\n  base_url: %s\n  api_key: %s\n", p.URL, key))
	out, err := cli(t, "scan", "--config", cfg, "--exit-code")
	if exitCode(err) != exitFindings {
		t.Fatalf("the exit code must depend on the findings only, got %v\n%s", err, out)
	}
	if f := parseReport(t, out).Findings; len(f) != 1 || f[0].CheckID != "01.marker" || f[0].Fix.Kind != "guidance" {
		t.Fatalf("the rule finding must be unchanged:\n%s", out)
	}
	if !strings.Contains(out, "model fallback stopped") {
		t.Errorf("a failure must be reported once:\n%s", out)
	}
	if strings.Contains(out, key) || strings.Contains(p.body(0), key) {
		t.Fatal("the API key leaked into the output or the request body")
	}
	if p.hits() != 1 {
		t.Errorf("a provider failure should stop further requests, got %d", p.hits())
	}
}

func TestACleanRepoStaysCleanWhenTheModelFindsNothing(t *testing.T) {
	rulesDir, _ := scanFixture(t)
	p := fakeProvider(t, 200, "[]")
	cfg := configFor(t, cleanSource(t), rulesDir, "", llmOn(p.URL))
	out, err := cli(t, "scan", "--config", cfg, "--exit-code")
	if err != nil || len(parseReport(t, out).Findings) != 0 {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestConfigInitAndCheck(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("TOMOSU_CONFIG", "")
	if _, err := cli(t, "config", "check"); exitCode(err) != exitScanError {
		t.Fatalf("check without a file must fail, got %v", err)
	}
	if out, err := cli(t, "config", "init"); err != nil || !strings.Contains(out, "wrote config.yaml") {
		t.Fatalf("%v\n%s", err, out)
	}
	if st, err := os.Stat("config.yaml"); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("the file may hold a key and must be private: %v %v", st, err)
	}
	if _, err := cli(t, "config", "init"); exitCode(err) != exitScanError {
		t.Fatalf("init must not overwrite an existing file, got %v", err)
	}
	os.WriteFile("config.yaml", []byte("custom"), 0o600)
	if _, err := cli(t, "config", "init", "--force"); err != nil {
		t.Fatal(err)
	}
	if out, err := cli(t, "config", "check"); err != nil || !strings.Contains(out, "is OK") || !strings.Contains(out, "model fallback: off") {
		t.Fatalf("a fresh example must pass its own check: %v\n%s", err, out)
	}
}

func TestIndexAndRunReadTheConfig(t *testing.T) {
	_, src := scanFixture(t)
	out := filepath.Join(t.TempDir(), "idx.json")
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(cfg, []byte(fmt.Sprintf("version: 1\npath: %s\nrepo: from-config\nindex:\n  out: %s\n", src, out)), 0o600)
	if o, err := cli(t, "index", "--config", cfg); err != nil || !strings.Contains(o, "indexed") {
		t.Fatalf("%v\n%s", err, o)
	}
	b, err := os.ReadFile(out)
	if err != nil || !strings.Contains(string(b), `"repo":"from-config"`) {
		t.Fatalf("index must use the configured repo and output file: %v", err)
	}
	// A flag still wins.
	other := filepath.Join(t.TempDir(), "other.json")
	if _, err := cli(t, "index", "--config", cfg, "--out", other, "--repo", "flag-repo"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(other); !strings.Contains(string(b), `"repo":"flag-repo"`) {
		t.Fatal("--repo must beat the config")
	}
}

// A finding id printed by `scan` must be found by the commands that act on
// it. Ids depend on the repository name, so if the config names the repo,
// `explain` and `fix` have to use it too.
func TestFindingCommandsUseTheSameConfigAsScan(t *testing.T) {
	rulesDir, src, _ := fixFixture(t)
	cfg := configFor(t, src, rulesDir, "repo: named-in-config\n", "  enabled: false\n")
	out, err := cli(t, "scan", "--config", cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	id := parseReport(t, out).Findings[0].ID

	// Without the config the repo name differs, so the id is unknown.
	if _, err := cli(t, "fix", "accept", id, src, "--rules", rulesDir, "--data-dir", t.TempDir(), "--dry-run"); exitCode(err) != exitScanError {
		t.Fatalf("an id from another repo name must not be found, got %v", err)
	}
	// With it, the id resolves, with or without a path on the command line.
	for name, args := range map[string][]string{
		"explicit path":    {"fix", "accept", id, src, "--config", cfg, "--dry-run"},
		"path from config": {"fix", "accept", id, "--config", cfg, "--dry-run"},
	} {
		if out, err := cli(t, args...); err != nil || !strings.Contains(out, "timeout=5") {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
	if out, err := cli(t, "explain", id, "--config", cfg); err != nil || !strings.Contains(out, "What matched") {
		t.Errorf("explain: %v\n%s", err, out)
	}
	// A flag still wins over the file.
	if _, err := cli(t, "explain", id, src, "--config", cfg, "--repo", "other"); exitCode(err) != exitScanError {
		t.Errorf("--repo must beat the config, got %v", err)
	}
}

// fix draft takes its model from the config when the fallback is on.
func TestFixDraftUsesTheConfigsModel(t *testing.T) {
	rulesDir, src := scanFixture(t)
	p := fakeProvider(t, 200, "```python\ndef fetch(u):\n    return requests.get(u, timeout=10)\n```")
	cfg := configFor(t, src, rulesDir, "", llmOn(p.URL))
	out, err := cli(t, "scan", "--config", cfg)
	if err != nil {
		t.Fatal(err)
	}
	id := parseReport(t, out).Findings[0].ID
	hitsAfterScan := p.hits()
	out, err = cli(t, "fix", "draft", id, "--config", cfg)
	if err != nil || !strings.Contains(out, "AI-drafted fix") || p.hits() != hitsAfterScan+1 {
		t.Fatalf("fix draft should use the configured provider: %v hits=%d\n%s", err, p.hits(), out)
	}
}

// --- fix accept with the model ---

const goodDraft = "```python\ndef fetch(u):\n    return requests.get(u, timeout=10)\n```"

// answers makes the next confirmation prompt read the given text.
func answers(t *testing.T, text string) {
	t.Helper()
	confirmInput = strings.NewReader(text)
	t.Cleanup(func() { confirmInput = nil })
}

// guidanceFinding scans the marker fixture with the model off and returns
// the id of its one guidance-only finding.
func guidanceFinding(t *testing.T, rulesDir, src string) string {
	t.Helper()
	off := configFor(t, src, rulesDir, "", "  enabled: false\n")
	out, err := cli(t, "scan", "--config", off)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return parseReport(t, out).Findings[0].ID
}

func TestAcceptWithTheModelWritesOnlyAfterConfirmation(t *testing.T) {
	rulesDir, src := scanFixture(t)
	file := filepath.Join(src, "svc", "client.py")
	original, _ := os.ReadFile(file)
	id := guidanceFinding(t, rulesDir, src)

	read := func() string { b, _ := os.ReadFile(file); return string(b) }
	reset := func() { os.WriteFile(file, original, 0o644) }

	type step struct {
		name    string
		args    []string
		answer  string
		written bool
		errHas  string
		outHas  string
	}
	for _, tc := range []step{
		{"dry run shows the patch and writes nothing", []string{"--dry-run"}, "", false, "", "timeout=10"},
		{"no terminal and no --yes: refuses", nil, "", false, "--yes", ""},
		{"answering no changes nothing", nil, "n\n", false, "", "nothing was changed"},
		{"an empty answer is a no", nil, "\n", false, "", "nothing was changed"},
		{"answering yes writes the change", nil, "y\n", true, "", "applied to"},
		{"--yes writes without asking", []string{"--yes"}, "", true, "", "AI-drafted and unverified"},
	} {
		reset()
		p := fakeProvider(t, 200, goodDraft)
		cfg := configFor(t, src, rulesDir, "", llmOn(p.URL))
		if tc.answer != "" {
			answers(t, tc.answer)
		} else {
			confirmInput = nil
		}
		out, err := cli(t, append([]string{"fix", "accept", id, "--config", cfg}, tc.args...)...)
		if tc.errHas != "" {
			if err == nil || !strings.Contains(err.Error(), tc.errHas) {
				t.Errorf("%s: want an error containing %q, got %v\n%s", tc.name, tc.errHas, err, out)
			}
		} else if err != nil {
			t.Errorf("%s: %v\n%s", tc.name, err, out)
		}
		if tc.outHas != "" && !strings.Contains(out, tc.outHas) {
			t.Errorf("%s: output lacks %q:\n%s", tc.name, tc.outHas, out)
		}
		if changed := read() != string(original); changed != tc.written {
			t.Errorf("%s: file changed=%v, want %v", tc.name, changed, tc.written)
		}
		if tc.written && !strings.Contains(read(), "timeout=10") {
			t.Errorf("%s: the draft is not in the file:\n%s", tc.name, read())
		}
		if p.hits() != 1 {
			t.Errorf("%s: want one model request, got %d", tc.name, p.hits())
		}
	}
}

func TestAcceptNeverAsksTheModelWhenItIsOffOrSkipped(t *testing.T) {
	rulesDir, src := scanFixture(t)
	id := guidanceFinding(t, rulesDir, src)
	p := fakeProvider(t, 200, goodDraft)
	on := configFor(t, src, rulesDir, "", llmOn(p.URL))
	off := configFor(t, src, rulesDir, "", "  enabled: false\n  provider: openai-compatible\n  model: m\n  base_url: "+p.URL+"\n")
	for name, args := range map[string][]string{
		"--no-model":       {"fix", "accept", id, "--config", on, "--no-model"},
		"llm disabled":     {"fix", "accept", id, "--config", off},
		"no config at all": {"fix", "accept", id, src, "--rules", rulesDir, "--data-dir", t.TempDir()},
	} {
		t.Setenv("TOMOSU_MODELS_PROVIDER", "")
		out, err := cli(t, args...)
		if err != nil || !strings.Contains(out, "no drop-in change") || !strings.Contains(out, "accepted") {
			t.Errorf("%s: want the guidance and 'accepted': %v\n%s", name, err, out)
		}
	}
	if p.hits() != 0 {
		t.Fatalf("a model was contacted %d time(s) although it was off or skipped", p.hits())
	}
}

func TestAcceptRejectsAnUnsafeDraftAndWritesNothing(t *testing.T) {
	rulesDir, src := scanFixture(t)
	file := filepath.Join(src, "svc", "client.py")
	original, _ := os.ReadFile(file)
	id := guidanceFinding(t, rulesDir, src)
	p := fakeProvider(t, 200, "```python\ndef fetch(u, retries=3):\n    return requests.get(u, timeout=10)\n```")
	answers(t, "y\n")
	out, err := cli(t, "fix", "accept", id, "--config", configFor(t, src, rulesDir, "", llmOn(p.URL)), "--yes")
	if err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("want the draft rejected: %v\n%s", err, out)
	}
	if after, _ := os.ReadFile(file); string(after) != string(original) {
		t.Fatal("an unsafe draft was written")
	}
}

func TestAcceptRefusesToWriteOverAFileThatChanged(t *testing.T) {
	rulesDir, src := scanFixture(t)
	file := filepath.Join(src, "svc", "client.py")
	id := guidanceFinding(t, rulesDir, src)
	// The file is edited while the model is thinking.
	edited := ""
	p := fakeProviderHook(t, 200, goodDraft, func() {
		b, _ := os.ReadFile(file)
		edited = string(b) + "\n# edited meanwhile\n"
		os.WriteFile(file, []byte(edited), 0o644)
	})
	out, err := cli(t, "fix", "accept", id, "--config", configFor(t, src, rulesDir, "", llmOn(p.URL)), "--yes")
	if err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("want a refusal because the file changed: %v\n%s", err, out)
	}
	if after, _ := os.ReadFile(file); string(after) != edited {
		t.Fatal("the edit made meanwhile was overwritten")
	}
}

// The model sees placeholders instead of secrets. Applying its answer must
// never turn a real value into a placeholder.
func TestAcceptKeepsTheRealSecretWhenTheModelEchoesThePlaceholder(t *testing.T) {
	rulesDir, _ := scanFixture(t)
	src := t.TempDir()
	file := filepath.Join(src, "client.py")
	code := "import requests\n\n\ndef fetch(u):\n    api_key = \"real-secret-value-123\"\n    return requests.get(u, headers={\"k\": api_key})\n"
	os.WriteFile(file, []byte(code), 0o644)
	id := guidanceFinding(t, rulesDir, src)
	var seen string
	p := fakeProviderHook(t, 200, "```python\ndef fetch(u):\n    api_key = \"<redacted:1>\"\n    return requests.get(u, headers={\"k\": api_key}, timeout=10)\n```", nil)
	out, err := cli(t, "fix", "accept", id, "--config", configFor(t, src, rulesDir, "", llmOn(p.URL)), "--yes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	seen = p.body(0)
	if strings.Contains(seen, "real-secret-value-123") {
		t.Fatal("the secret was sent to the model")
	}
	b, _ := os.ReadFile(file)
	if !strings.Contains(string(b), "real-secret-value-123") || strings.Contains(string(b), "<redacted") || !strings.Contains(string(b), "timeout=10") {
		t.Fatalf("the secret must survive and the fix must be applied:\n%s", b)
	}
	if strings.Contains(out, "<redacted") {
		t.Errorf("the shown patch must carry the real value, not a placeholder:\n%s", out)
	}
}

// --- batching ---

// bigFunctions writes n functions of about 300 estimated tokens each, so that
// a small max_batch_tokens forces them into separate requests.
func bigFunctions(t *testing.T, n int) string {
	t.Helper()
	src := t.TempDir()
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "def work%d(items):\n", i)
		for j := 0; j < 14; j++ {
			fmt.Fprintf(&b, "    value_%d = len(items) + %d  # step %d of function %d\n", j, j, j, i)
		}
		b.WriteString("    return value_0\n\n\n")
	}
	if err := os.WriteFile(filepath.Join(src, "mod.py"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return src
}

func llmBatch(url, extra string) string {
	return fmt.Sprintf("  enabled: true\n  provider: openai-compatible\n  model: m\n  base_url: %s\n%s", url, extra)
}

// functionsIn lists which "### FUNCTION n" blocks a review request carried.
func functionsIn(body string) []string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(body, `\n`, "\n"), "\n") {
		if i := strings.Index(l, "### FUNCTION "); i >= 0 {
			out = append(out, strings.TrimSpace(l[i+len("### FUNCTION "):]))
		}
	}
	return out
}

func TestManyFunctionsShareOneRequestUntilTheBudgetIsReached(t *testing.T) {
	rulesDir, _ := scanFixture(t)
	src := bigFunctions(t, 4)

	// A large budget: all four functions in one request.
	p := fakeProvider(t, 200, "[]")
	cfg := configFor(t, src, rulesDir, "", llmBatch(p.URL, "  max_functions: 10\n  max_batch_tokens: 50000\n"))
	out, err := cli(t, "scan", "--config", cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p.hits() != 1 || len(functionsIn(p.body(0))) != 4 {
		t.Fatalf("a big budget must send all four in one request: hits=%d functions=%v", p.hits(), functionsIn(p.body(0)))
	}
	if !strings.Contains(out, "Making 1 request(s) with 4 function(s)") {
		t.Errorf("notice:\n%s", out)
	}

	// A small budget: new requests are started, and every function is sent
	// exactly once, in order.
	p = fakeProvider(t, 200, "[]")
	cfg = configFor(t, src, rulesDir, "", llmBatch(p.URL, "  max_functions: 10\n  max_batch_tokens: 1100\n  concurrency: 1\n"))
	out, err = cli(t, "scan", "--config", cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p.hits() < 2 {
		t.Fatalf("a small budget must split the functions over several requests, got %d", p.hits())
	}
	var sent []string
	for i := 0; i < p.hits(); i++ {
		sent = append(sent, functionsIn(p.body(i))...)
	}
	if len(sent) != 4 {
		t.Fatalf("every function must be sent exactly once, got %v", sent)
	}
	for i, n := range sent {
		if n != fmt.Sprint(i+1) {
			t.Errorf("functions must keep their order, got %v", sent)
			break
		}
	}
	if !strings.Contains(out, fmt.Sprintf("Making %d request(s) with 4 function(s)", p.hits())) {
		t.Errorf("notice must count the requests:\n%s", out)
	}
}

func TestMaxCallsCountsRequestsNotFunctions(t *testing.T) {
	rulesDir, _ := scanFixture(t)
	src := bigFunctions(t, 4)
	p := fakeProvider(t, 200, "[]")
	cfg := configFor(t, src, rulesDir, "", llmBatch(p.URL, "  max_functions: 10\n  max_batch_tokens: 1100\n  max_calls: 1\n"))
	out, err := cli(t, "scan", "--config", cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p.hits() != 1 {
		t.Fatalf("max_calls: 1 allows one request, got %d", p.hits())
	}
	if !strings.Contains(out, "llm.max_calls (1) was reached") {
		t.Errorf("the functions that were left out must be reported:\n%s", out)
	}
}

func TestAFunctionTooLargeForTheBudgetIsSkippedAndSaid(t *testing.T) {
	rulesDir, _ := scanFixture(t)
	src := t.TempDir()
	var b strings.Builder
	b.WriteString("def huge(items):\n")
	for j := 0; j < 150; j++ {
		fmt.Fprintf(&b, "    value_%d = len(items) + %d  # a long line that adds tokens to the function\n", j, j)
	}
	b.WriteString("    return value_0\n")
	os.WriteFile(filepath.Join(src, "mod.py"), []byte(b.String()), 0o644)
	p := fakeProvider(t, 200, "[]")
	cfg := configFor(t, src, rulesDir, "", llmBatch(p.URL, "  max_batch_tokens: 1100\n"))
	out, err := cli(t, "scan", "--config", cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p.hits() != 0 || !strings.Contains(out, "too large for llm.max_batch_tokens") {
		t.Fatalf("a function that cannot fit must not be sent and must be reported; hits=%d\n%s", p.hits(), out)
	}
}

func TestAProviderFailureStopsTheRemainingBatches(t *testing.T) {
	rulesDir, _ := scanFixture(t)
	p := fakeProvider(t, 500, "")
	cfg := configFor(t, bigFunctions(t, 4), rulesDir, "", llmBatch(p.URL, "  max_functions: 10\n  max_batch_tokens: 1100\n  concurrency: 1\n"))
	out, err := cli(t, "scan", "--config", cfg)
	if err != nil || !strings.Contains(out, "model fallback stopped") {
		t.Fatalf("want one warning and a normal exit: %v\n%s", err, out)
	}
	if p.hits() != 1 {
		t.Fatalf("after a failure no further request may be sent, got %d", p.hits())
	}
}

// sameFunction has one function with two flagged calls and two functions
// with one each, so there are four findings in three functions.
func sameFunctionFixture(t *testing.T) (rulesDir, src string) {
	t.Helper()
	rulesDir, src = scanFixture(t)
	code := "import requests\n\n\ndef one(u):\n    return requests.get(u)\n\n\ndef two(u):\n    a = requests.get(u)\n    b = requests.get(u + '/x')\n    return a, b\n\n\ndef three(u):\n    return requests.get(u)\n"
	os.WriteFile(filepath.Join(src, "svc", "client.py"), []byte(code), 0o644)
	return rulesDir, src
}

const threeDrafts = "=== FUNCTION 1 ===\n```python\ndef one(u):\n    return requests.get(u, timeout=10)\n```\n" +
	"=== FUNCTION 2 ===\n```python\ndef two(u):\n    a = requests.get(u, timeout=10)\n    b = requests.get(u + '/x', timeout=10)\n    return a, b\n```\n" +
	"=== FUNCTION 3 ===\n```python\ndef three(u):\n    return requests.get(u, timeout=10)\n```\n"

func TestFindingsInOneFunctionAreSentOnceAndDraftsAreVerifiedPerFinding(t *testing.T) {
	rulesDir, src := sameFunctionFixture(t)
	p := fakeProvider(t, 200, threeDrafts)
	cfg := configFor(t, src, rulesDir, "", llmOn(p.URL))
	out, err := cli(t, "scan", "--config", cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p.hits() != 1 {
		t.Fatalf("three functions fit one request, got %d", p.hits())
	}
	body := p.body(0)
	if strings.Count(body, "def two(u)") != 1 || strings.Count(body, "=== FUNCTION") < 3 {
		t.Errorf("the function with two findings must appear once:\n%s", body)
	}
	if !strings.Contains(body, `\n2. `) {
		t.Errorf("its two problems must be listed under it:\n%s", body)
	}
	rep := parseReport(t, out)
	if len(rep.Findings) != 4 {
		t.Fatalf("want 4 findings:\n%s", out)
	}
	for _, f := range rep.Findings {
		if f.Fix.Kind != "ai-draft" || !strings.Contains(f.Fix.Patch, "timeout=10") {
			t.Errorf("every finding must carry its function's verified draft: %+v", f)
		}
	}
}

func TestAFunctionTheModelSkippedKeepsItsGuidance(t *testing.T) {
	rulesDir, src := sameFunctionFixture(t)
	// The answer has no block for function 2.
	reply := strings.Replace(threeDrafts, threeDrafts[strings.Index(threeDrafts, "=== FUNCTION 2"):strings.Index(threeDrafts, "=== FUNCTION 3")], "", 1)
	p := fakeProvider(t, 200, reply)
	out, err := cli(t, "scan", "--config", configFor(t, src, rulesDir, "", llmOn(p.URL)))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	kinds := map[int]string{}
	for _, f := range parseReport(t, out).Findings {
		kinds[f.Location.StartLine] = f.Fix.Kind
	}
	if kinds[5] != "ai-draft" || kinds[15] != "ai-draft" {
		t.Errorf("functions one and three were answered: %v", kinds)
	}
	if kinds[9] != "guidance" || kinds[10] != "guidance" {
		t.Errorf("the unanswered function keeps its guidance: %v", kinds)
	}
	if !strings.Contains(out, "returned no usable fix") {
		t.Errorf("the gap must be reported:\n%s", out)
	}
}

func TestDraftsAreBatchedByTokenBudgetToo(t *testing.T) {
	rulesDir, _ := scanFixture(t)
	src := t.TempDir()
	var b strings.Builder
	b.WriteString("import requests\n\n\n")
	for i := 1; i <= 3; i++ {
		fmt.Fprintf(&b, "def work%d(u):\n", i)
		for j := 0; j < 8; j++ {
			fmt.Fprintf(&b, "    note_%d = len(u) + %d  # padding line %d of function %d\n", j, j, j, i)
		}
		b.WriteString("    return requests.get(u)\n\n\n")
	}
	os.WriteFile(filepath.Join(src, "mod.py"), []byte(b.String()), 0o644)
	p := fakeProvider(t, 200, "no usable blocks")
	out, err := cli(t, "scan", "--config", configFor(t, src, rulesDir, "", llmBatch(p.URL, "  max_batch_tokens: 1100\n")))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p.hits() < 2 {
		t.Fatalf("drafts count twice (the reply repeats the code), so three functions need several requests; got %d\n%s", p.hits(), out)
	}
	if n := len(parseReport(t, out).Findings); n != 3 {
		t.Fatalf("an unusable answer must leave the three findings as they were, got %d", n)
	}
}

func TestTheSkippedNoteSaysWhenTheInstructionsAloneDoNotFit(t *testing.T) {
	var out strings.Builder
	s := &llmStage{cfg: &config.Config{LLM: config.LLM{MaxBatchTokens: 1000, MaxCalls: 5}}, errw: &out}
	s.reportSkipped(3, 0, 1889)
	if !strings.Contains(out.String(), "smaller than the fixed instructions") || !strings.Contains(out.String(), "1889") {
		t.Errorf("want the budget-below-instructions note:\n%s", out.String())
	}
	out.Reset()
	s.reportSkipped(2, 0, 400)
	if !strings.Contains(out.String(), "2 function(s) are too large") {
		t.Errorf("want the too-large note:\n%s", out.String())
	}
	out.Reset()
	s.reportSkipped(0, 4, 400)
	if !strings.Contains(out.String(), "llm.max_calls (5) was reached, so 4 function(s)") {
		t.Errorf("want the max_calls note:\n%s", out.String())
	}
	out.Reset()
	s.reportSkipped(0, 0, 400)
	if out.Len() != 0 {
		t.Errorf("nothing skipped, nothing said:\n%s", out.String())
	}
}

func TestMemoryReusesVerdictsAndFeedsExplainAndDigest(t *testing.T) {
	rulesDir, src, _ := fixFixture(t)
	data := t.TempDir()
	p := fakeProvider(t, 200, `[{"function":1,"problem":1,"verdict":"confirmed"}]`)
	body := fmt.Sprintf("version: 1\npath: %s\nrules: %s\ndata_dir: %s\nformat: json\nllm:\n%s  review: false\n", src, rulesDir, data, llmOn(p.URL))
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(cfg, []byte(body), 0o600)

	out, err := cli(t, "scan", "--config", cfg)
	if err != nil || p.hits() != 1 {
		t.Fatalf("first scan asks once: %d %v\n%s", p.hits(), err, out)
	}
	id := parseReport(t, out).Findings[0].ID
	out, err = cli(t, "scan", "--config", cfg)
	if err != nil || p.hits() != 1 {
		t.Fatalf("the second scan must reuse the remembered verdict without a request: %d %v\n%s", p.hits(), err, out)
	}
	if !strings.Contains(out, "reused from local memory") || !strings.Contains(out, `"reused": 1`) {
		t.Errorf("reuse must be visible:\n%s", out)
	}
	exp, err := cli(t, "explain", id, "--config", cfg)
	if err != nil || !strings.Contains(exp, finding.Agent()) || !strings.Contains(exp, "Verified: "+finding.Agent()+" agrees") {
		t.Fatalf("explain must show the agent steps: %v\n%s", err, exp)
	}
	dg, err := cli(t, "digest", "--config", cfg)
	if err != nil || !strings.Contains(dg, "runs: 2") || !strings.Contains(dg, "2 confirmed") {
		t.Fatalf("digest: %v\n%s", err, dg)
	}
	var d struct{ Runs, Requests int }
	decodeFirst(t, mustCLI(t, "digest", "--config", cfg, "--json"), &d)
	if d.Runs != 2 || d.Requests != 1 {
		t.Errorf("digest numbers must match the runs: %+v", d)
	}
	if ms, _ := cli(t, "memory", "show", "--config", cfg); !strings.Contains(ms, "confirmed") {
		t.Errorf("memory show:\n%s", ms)
	}
	if _, err := cli(t, "memory", "reset", "--config", cfg); exitCode(err) != exitScanError {
		t.Errorf("reset needs --yes")
	}
	if _, err := cli(t, "memory", "reset", "--yes", "--config", cfg); err != nil {
		t.Fatal(err)
	}
	cli(t, "scan", "--config", cfg)
	if p.hits() != 2 {
		t.Errorf("after a reset the verdict is asked again, hits=%d", p.hits())
	}
}

func mustCLI(t *testing.T, args ...string) string {
	t.Helper()
	out, err := cli(t, args...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return out
}

func TestAgentFindingsAreWeightedByTheirCategory(t *testing.T) {
	src := &ruleSource{checks: []*rules.Check{{ID: "22.a", Category: "22", Weight: 0.9}, {ID: "22.b", Category: "22", Weight: 0.6}, {ID: "14.a", Category: "14", Weight: 0.5}}}
	for _, c := range []struct {
		cat     string
		checked bool
		want    float64
		sev     string
	}{
		{"22", true, 0.85, finding.SeverityHigh}, // capped below the riskiest rules
		{"22", false, 0.8, finding.SeverityHigh},
		{"14", true, 0.5, finding.SeverityLow},
		{"99", false, 0.5, finding.SeverityLow}, // no weighted rules: the default, one step lower
	} {
		w := src.agentWeight(c.cat, c.checked)
		if w != c.want {
			t.Errorf("%s checked=%v: weight %.2f, want %.2f", c.cat, c.checked, w, c.want)
		}
		if s := finding.SeverityOf(finding.Finding{Weight: w, Origin: finding.OriginPreMerge}); s != c.sev {
			t.Errorf("%s checked=%v: severity %s, want %s", c.cat, c.checked, s, c.sev)
		}
	}
	// Production evidence can still make one Critical.
	if s := finding.SeverityOf(finding.Finding{Weight: src.agentWeight("22", true), Origin: finding.OriginBoth}); s != finding.SeverityCritical {
		t.Errorf("seen in production: %s", s)
	}
}

func TestAgentSeverityRatingDecidesWhenGiven(t *testing.T) {
	src := &ruleSource{} // no weighted rules for these categories
	for _, c := range []struct {
		sev     string
		checked bool
		want    string
	}{
		{"critical", true, finding.SeverityCritical},
		{"critical", false, finding.SeverityHigh}, // one step lower until a fix is checked
		{"high", true, finding.SeverityHigh},
		{"low", true, finding.SeverityLow},
		{"", true, finding.SeverityLow}, // no rating, no weighted rules: the default
	} {
		w := src.agentWeightRated("08", c.sev, c.checked)
		if got := finding.SeverityOf(finding.Finding{Weight: w, Origin: finding.OriginPreMerge}); got != c.want {
			t.Errorf("rated %q checked=%v: weight %.2f is %s, want %s", c.sev, c.checked, w, got, c.want)
		}
	}
}

// A run that is out of time keeps what the model had finished and says how
// many requests it made, instead of discarding both.
func TestARunOutOfTimeKeepsItsRequestCount(t *testing.T) {
	rulesDir, _ := scanFixture(t)
	p := fakeProviderHook(t, 200, "[]", func() { time.Sleep(400 * time.Millisecond) })
	cfg := configFor(t, bigFunctions(t, 4), rulesDir, "", llmBatch(p.URL,
		"  max_functions: 10\n  max_batch_tokens: 1100\n  concurrency: 1\n  max_run_time: 700ms\n"))
	out, err := cli(t, "scan", "--config", cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var rep struct {
		Model *struct {
			Requests int
			Stopped  string
		}
	}
	decodeFirst(t, out, &rep)
	m := rep.Model
	if m == nil || !strings.Contains(m.Stopped, "llm.max_run_time") || !strings.Contains(m.Stopped, "kept") {
		t.Fatalf("the summary must say the time ran out and what was kept: %+v", m)
	}
	if m.Requests < 2 {
		t.Fatalf("the requests made before the time ran out must be counted, got %d", m.Requests)
	}
}

// Requests of one kind go out together: while one batch's 300ms request is
// being answered, the others are already in flight. Counting requests in
// flight, not timing the scan, keeps the test independent of runner speed.
func TestBatchesAreSentInParallel(t *testing.T) {
	rulesDir, _ := scanFixture(t)
	p := fakeProviderHook(t, 200, "[]", func() { time.Sleep(300 * time.Millisecond) })
	cfg := configFor(t, bigFunctions(t, 4), rulesDir, "", llmBatch(p.URL,
		"  max_functions: 10\n  max_batch_tokens: 1100\n  concurrency: 4\n"))
	out, err := cli(t, "scan", "--config", cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p.hits() < 3 {
		t.Fatalf("expected several requests, got %d", p.hits())
	}
	if n := p.maxInFlight(); n < 2 {
		t.Fatalf("%d requests were sent one by one (at most %d in flight at once)", p.hits(), n)
	}
}

// A finding inside a function too large to send whole still gets a code fix:
// only the part around it is sent, and the answer replaces just that part.
func TestAFindingInAHugeFunctionStillGetsACodeFix(t *testing.T) {
	rulesDir, _ := scanFixture(t)
	src := t.TempDir()
	var b strings.Builder
	b.WriteString("import requests\n\n\ndef huge(u, items):\n")
	for j := 0; j < 150; j++ {
		fmt.Fprintf(&b, "    value_%d = len(items) + %d  # a long line that adds tokens to the function\n", j, j)
	}
	b.WriteString("    resp = requests.get(u)\n")
	for j := 150; j < 300; j++ {
		fmt.Fprintf(&b, "    value_%d = len(items) + %d  # a long line that adds tokens to the function\n", j, j)
	}
	b.WriteString("    return resp\n")
	file := filepath.Join(src, "mod.py")
	os.WriteFile(file, []byte(b.String()), 0o644)
	excerpt := regexp.MustCompile("(?s)The code to fix is (lines [^;]+);.*?```\n(.*?)\n```")
	p := fakeProviderSeq(t, func(body string) string {
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		json.Unmarshal([]byte(body), &req)
		user := req.Messages[len(req.Messages)-1].Content
		m := excerpt.FindStringSubmatch(user)
		if m == nil {
			return "no excerpt"
		}
		return "=== FUNCTION 1 ===\n```python\n" + strings.Replace(m[2], "requests.get(u)", "requests.get(u, timeout=10)", 1) + "\n```"
	})
	cfg := configFor(t, src, rulesDir, "", llmBatch(p.URL, "  max_batch_tokens: 3000\n  review: false\n  validate: false\n"))
	out, err := cli(t, "scan", "--config", cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p.hits() != 1 {
		t.Fatalf("want one draft request, got %d\n%s", p.hits(), out)
	}
	rep := parseReport(t, out)
	if len(rep.Findings) != 1 || rep.Findings[0].Fix.Kind != "ai-draft" || !strings.Contains(rep.Findings[0].Fix.Patch, "timeout=10") {
		t.Fatalf("the finding must carry a verified draft of the part around it:\n%s", out)
	}
	if strings.Count(rep.Findings[0].Fix.Patch, "\n+") > 2 {
		t.Errorf("the patch should change only the flagged line:\n%s", rep.Findings[0].Fix.Patch)
	}
	if !strings.Contains(out, "too large to send whole, so only lines") {
		t.Errorf("the finding's steps should say only part of the function was sent:\n%s", out[:min(len(out), 3000)])
	}
	if strings.Contains(p.body(0), "value_0 =") && strings.Contains(p.body(0), "value_299 =") {
		t.Error("the whole function was sent")
	}
}
