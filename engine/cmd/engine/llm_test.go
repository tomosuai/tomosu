package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// provider is a fake OpenAI-compatible endpoint that records every request.
type provider struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []string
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
	src := cleanSource(t)
	p := fakeProvider(t, 200, "```json\n"+`[
	  {"category":"01","line":2,"title":"Unbounded accumulation","risk":"A very large input keeps a worker busy.","recommendation":"Cap the input size."},
	  {"category":"99","line":2,"title":"Not a category","risk":"x","recommendation":"y"},
	  {"category":"01","line":900,"title":"Outside the function","risk":"x","recommendation":"y"}
	]`+"\n```")
	cfg := configFor(t, src, rulesDir, "", llmOn(p.URL))
	out, err := cli(t, "scan", "--config", cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p.hits() != 2 {
		t.Fatalf("want one request per function up to max_functions (2), got %d", p.hits())
	}
	rep := parseReport(t, out)
	if len(rep.Findings) != 2 {
		t.Fatalf("want the one valid suggestion per reviewed function (same text twice, on different lines):\n%s", out)
	}
	for _, f := range rep.Findings {
		if f.CheckID != "ai.01" || f.Category != "01" || f.Title != "Unbounded accumulation" || f.Fix.Kind != "guidance" || !strings.Contains(f.Fix.Guidance, "Cap the input") {
			t.Errorf("unexpected finding: %+v", f)
		}
	}
	if !strings.Contains(out, "note: model fallback is on") {
		t.Errorf("the user must be told what is sent:\n%s", out)
	}
	// What was sent: the taxonomy from the loaded rules and the function, never logic.
	body := p.body(0)
	for _, want := range []string{"01 Stability", "def total(items)", "1: def"} {
		if !strings.Contains(body, want) && !strings.Contains(p.body(1), want) {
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

func TestADropInFixNeedsNoModel(t *testing.T) {
	rulesDir, src, _ := fixFixture(t)
	p := fakeProvider(t, 200, "unused")
	cfg := configFor(t, src, rulesDir, "", llmOn(p.URL))
	if out, err := cli(t, "scan", "--config", cfg); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p.hits() != 0 {
		t.Fatal("a finding with a template fix must not be sent to a model")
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

func TestMaxCallsBoundsTheRequests(t *testing.T) {
	rulesDir, _ := scanFixture(t)
	p := fakeProvider(t, 200, "[]")
	cfg := configFor(t, cleanSource(t), rulesDir, "", "  enabled: true\n  provider: openai-compatible\n  model: m\n  base_url: "+p.URL+"\n  max_functions: 10\n  max_calls: 1\n")
	if _, err := cli(t, "scan", "--config", cfg); err != nil {
		t.Fatal(err)
	}
	if p.hits() != 1 {
		t.Fatalf("max_calls: 1 allows one request, got %d", p.hits())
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
