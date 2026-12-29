// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/finding"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/ui"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

type consoleEnv struct {
	ui, data, cfg, rules, src string
	stop                      func()
	// wait returns what the engine run returned, once it has ended.
	wait func() error
}

const consoleToken = "console-test-token-123456"

func startConsole(t *testing.T, extraCfg string) *consoleEnv {
	t.Helper()
	rulesDir, src := scanFixture(t)
	data := t.TempDir()
	if _, err := cli(t, "index", src, "--repo", "acme/svc", "--commit", "c1", "--out", filepath.Join(data, "indexes", "svc.json")); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(cfg, []byte("# test config\nversion: 1\nllm:\n  enabled: false\n  max_calls: 5\n"+extraCfg), 0o600)
	t.Setenv(envName("UI_TOKEN"), consoleToken)
	t.Setenv(envName("CONFIG"), "")
	t.Chdir(t.TempDir())
	hp, gp, up := freePort(t), freePort(t), freePort(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	logs := &syncBuf{}
	go func() {
		done <- runEngineCtx(ctx, []string{"--config", cfg, "--data-dir", data, "--rules", rulesDir, "--source", "acme/svc=" + src,
			"--otlp-http-port", hp, "--otlp-grpc-port", gp, "--ui", "127.0.0.1:" + up, "--trust", "/nonexistent"}, logs, io.Discard)
	}()
	e := &consoleEnv{ui: "http://127.0.0.1:" + up, data: data, cfg: cfg, rules: rulesDir, src: src}
	var once sync.Once
	var res error
	e.wait = func() error { once.Do(func() { res = <-done }); return res }
	e.stop = func() { cancel(); e.wait() }
	t.Cleanup(e.stop)
	probe := &http.Client{Timeout: 2 * time.Second}
	waitFor(t, func() bool {
		// An engine that stopped (a port taken meanwhile, say) never comes up: say why now.
		select {
		case err := <-done:
			once.Do(func() { res = err })
			t.Fatalf("engine stopped before the console came up: %v\n%s", err, logs)
		default:
		}
		r, err := probe.Get(e.ui + "/api/runtime/status")
		if err != nil {
			return false
		}
		r.Body.Close()
		return r.StatusCode == 200
	})
	return e
}

func (e *consoleEnv) get(t *testing.T, path string) string {
	t.Helper()
	r, err := http.Get(e.ui + path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	if r.StatusCode != 200 {
		t.Fatalf("GET %s: %d\n%s", path, r.StatusCode, b)
	}
	return string(b)
}

func (e *consoleEnv) post(t *testing.T, path string, form url.Values) (int, map[string]any) {
	t.Helper()
	if form.Get("token") == "" {
		form.Set("token", consoleToken)
	}
	r, err := http.PostForm(e.ui+path, form)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var out map[string]any
	json.NewDecoder(r.Body).Decode(&out)
	return r.StatusCode, out
}

func TestConsolePagesAndDashboard(t *testing.T) {
	e := startConsole(t, "")
	for _, p := range []string{"/dashboard", "/findings", "/", "/rules/catalog", "/agent", "/contributions", "/integrations", "/indexes", "/settings", "/health", "/rules"} {
		page := e.get(t, p)
		if !strings.Contains(page, "Keep open") || !strings.Contains(page, `class="side"`) {
			t.Errorf("%s lacks the left menu", p)
		}
	}
	if fav := e.get(t, "/favicon.svg"); !strings.Contains(fav, "<svg") || !strings.Contains(fav, "prefers-color-scheme") {
		t.Errorf("favicon: %s", fav)
	}
	if js := e.get(t, "/static/charts.js"); !strings.Contains(js, "window.Charts") {
		t.Error("charts.js not served")
	}
	var d struct {
		Dashboard struct {
			Headline struct{ Open int }
		}
	}
	waitFor(t, func() bool {
		json.Unmarshal([]byte(e.get(t, "/api/dashboard")), &d)
		return d.Dashboard.Headline.Open > 0
	})
	if !strings.Contains(e.get(t, "/indexes"), "acme/svc") {
		t.Error("indexes page lacks the loaded index")
	}
	var h struct {
		Checks []struct{ Name, Status string }
	}
	json.Unmarshal([]byte(e.get(t, "/api/health")), &h)
	if len(h.Checks) < 5 {
		t.Errorf("health: %+v", h)
	}
}

func TestConsoleSettingsSaveValidateAndAudit(t *testing.T) {
	e := startConsole(t, "")
	t.Cleanup(func() { os.Unsetenv(envName("INTEGRATIONS_GITHUB_TOKEN")) })
	if code, _ := e.post(t, "/api/settings", url.Values{"set.llm.max_calls": {"7"}, "token": {"wrong-token-wrong-token"}}); code != 401 {
		t.Fatalf("a wrong token must be refused, got %d", code)
	}
	if code, out := e.post(t, "/api/settings", url.Values{"set.llm.max_calls": {"lots"}}); code != 400 {
		t.Fatalf("an invalid value must be refused: %d %v", code, out)
	}
	code, out := e.post(t, "/api/settings", url.Values{"set.llm.max_calls": {"7"}, "set.integrations.github.token": {"ghp_secretvalue123"}, "secret.integrations.github.token": {"1"}, "actor": {"Ana"}})
	if code != 200 {
		t.Fatalf("save: %d %v", code, out)
	}
	b, _ := os.ReadFile(e.cfg)
	if !strings.Contains(string(b), "max_calls: 7") || !strings.Contains(string(b), "# test config") || strings.Contains(string(b), "ghp_") {
		t.Errorf("config file:\n%s", b)
	}
	env, _ := os.ReadFile(".env")
	if !strings.Contains(string(env), envName("INTEGRATIONS_GITHUB_TOKEN")+"=ghp_secretvalue123") {
		t.Errorf(".env:\n%s", env)
	}
	if page := e.get(t, "/settings"); strings.Contains(page, "ghp_secretvalue123") {
		t.Error("the settings page shows a secret")
	}
	var evs struct {
		Dashboard struct {
			Recent []struct{ Kind, Detail, Actor string }
		}
	}
	json.Unmarshal([]byte(e.get(t, "/api/dashboard")), &evs)
	found := false
	for _, ev := range evs.Dashboard.Recent {
		found = found || (ev.Kind == "setting" && ev.Detail == "llm.max_calls" && ev.Actor == "Ana")
	}
	if !found {
		t.Errorf("the change must be audited: %+v", evs.Dashboard.Recent)
	}
	t.Setenv(envName("LLM_TIMEOUT"), "90s")
	if code, out := e.post(t, "/api/settings", url.Values{"set.llm.timeout": {"10s"}}); code != 400 || !strings.Contains(fmt.Sprint(out), "environment variable") {
		t.Errorf("a setting from the environment must not be changed here: %d %v", code, out)
	}
}

// A browser unlocked with a key types a name once on the Settings page: it
// is shown there afterwards and recorded next to the key, never instead of it.
func TestConsoleSettingsRemembersTheAuditName(t *testing.T) {
	e := startConsole(t, "")
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	if r, err := c.PostForm(e.ui+"/unlock", url.Values{"key": {consoleToken}, "next": {"/settings"}}); err != nil || r.StatusCode != 200 {
		t.Fatalf("unlock: %v %v", err, r)
	}
	u, _ := url.Parse(e.ui)
	csrf := ""
	for _, ck := range jar.Cookies(u) {
		if ck.Name == "eng_csrf" {
			csrf = ck.Value
		}
	}
	if csrf == "" {
		t.Fatal("the unlocked browser has no csrf cookie")
	}
	r, err := c.PostForm(e.ui+"/api/settings", url.Values{"format": {"html"}, "csrf": {csrf}, "actor": {"Ana"}, "set.llm.max_calls": {"6"}})
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	r, _ = c.Get(e.ui + "/settings")
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	page := string(b)
	if !strings.Contains(page, `name="actor" maxlength="80" value="Ana"`) {
		t.Errorf("the name must be shown after saving:\n%s", between(page, "audit log", "</form>"))
	}
	if !strings.Contains(page, "recorded as <strong>Ana (start-up key)</strong>") {
		t.Errorf("the page must say how changes are recorded:\n%s", between(page, "audit log", "</form>"))
	}
	var evs struct {
		Dashboard struct {
			Recent []struct{ Kind, Detail, Actor string }
		}
	}
	json.Unmarshal([]byte(e.get(t, "/api/dashboard")), &evs)
	found := false
	for _, ev := range evs.Dashboard.Recent {
		found = found || (ev.Kind == "setting" && ev.Detail == "llm.max_calls" && ev.Actor == "Ana (start-up key)")
	}
	if !found {
		t.Errorf("the change must be audited under the name and the key: %+v", evs.Dashboard.Recent)
	}
}

func between(s, a, b string) string {
	i := strings.Index(s, a)
	if i < 0 {
		return s
	}
	s = s[i:]
	if j := strings.Index(s, b); j >= 0 {
		return s[:j]
	}
	return s
}

func TestConsoleRuleCustomizeEditRollback(t *testing.T) {
	e := startConsole(t, "")
	var cat struct{ Rules []struct{ ID, Origin string } }
	json.Unmarshal([]byte(e.get(t, "/api/rules/catalog")), &cat)
	if len(cat.Rules) == 0 || cat.Rules[0].ID != "01.marker" || cat.Rules[0].Origin != "shipped" {
		t.Fatalf("catalog: %+v", cat)
	}
	code, out := e.post(t, "/api/rules/catalog/01.marker/customize", url.Values{})
	if code != 200 || out["id"] != "01.marker.custom" {
		t.Fatalf("customize: %d %v", code, out)
	}
	page := e.get(t, "/rules/catalog/01.marker.custom")
	if !strings.Contains(page, "status: shadow") || !strings.Contains(page, "Test on its examples") {
		t.Fatalf("editor:\n%s", page)
	}
	yamlB, _ := os.ReadFile(filepath.Join(e.data, "custom-rules", "01.marker.custom", "check.yaml"))
	edited := strings.Replace(string(yamlB), "name: Marker check", "name: Marker check (mine)", 1)
	code, out = e.post(t, "/api/rules/catalog/01.marker.custom/test", url.Values{"yaml": {edited}})
	if code != 200 || out["Errors"] != nil || len(out["Matches"].([]any)) == 0 {
		t.Fatalf("test: %d %v", code, out)
	}
	if code, out = e.post(t, "/api/rules/catalog/01.marker.custom/save", url.Values{"yaml": {"checks: [{id: x"}}); code != 400 {
		t.Fatalf("invalid YAML must not be saved: %d %v", code, out)
	}
	if code, out = e.post(t, "/api/rules/catalog/01.marker.custom/save", url.Values{"yaml": {edited}}); code != 200 {
		t.Fatalf("save: %d %v", code, out)
	}
	if !strings.Contains(e.get(t, "/rules/catalog/01.marker.custom"), "Marker check (mine)") {
		t.Error("the saved version is not shown")
	}
	if code, out = e.post(t, "/api/rules/catalog/01.marker.custom/rollback", url.Values{"version": {"1"}}); code != 200 {
		t.Fatalf("rollback: %d %v", code, out)
	}
	if strings.Contains(e.get(t, "/rules/catalog/01.marker.custom"), "name: Marker check (mine)") {
		t.Error("rollback did not restore version 1")
	}
}

func TestConsoleIntegrationsAndContributions(t *testing.T) {
	f := &fakeHost{}
	srv := f.serve(t, "github")
	e := startConsole(t, fmt.Sprintf("integrations:\n  github:\n    api: %s\n    repo: acme/svc\n    token: t\ncontrib:\n  api: %s\n  repo: acme/rules\n  token: t\n", srv.URL, srv.URL))
	page := e.get(t, "/integrations")
	for _, want := range []string{"Connect my personal account", "Production: OpenTelemetry", `href="/health#otel"`} {
		if !strings.Contains(page, want) {
			t.Errorf("integrations page lacks %q", want)
		}
	}
	// The OpenTelemetry setup lives on Setup health now.
	if strings.Contains(page, "sending_queue") {
		t.Error("integrations page still shows the collector exporter")
	}
	health := e.get(t, "/health")
	for _, want := range []string{"Production: OpenTelemetry", `id="otel"`, "How to receive your data", "sending_queue", "OTLP/gRPC", "OTEL_EXPORTER_OTLP_ENDPOINT=http://", "OTEL_RESOURCE_ATTRIBUTES=service.version=", " index . --service ", "Link each service to its code"} {
		if !strings.Contains(health, want) {
			t.Errorf("health page lacks %q", want)
		}
	}
	// CI pull request comments are set up from the command line and docs now.
	for _, gone := range []string{"Pull request comments from CI"} {
		if strings.Contains(page, gone) {
			t.Errorf("integrations page still shows %s", gone)
		}
	}
	// GitLab and Bitbucket connect like GitHub (their own application).
	for _, want := range []string{"Code: GitLab", "Code: Bitbucket", `href="/connect/gitlab"`, `href="/connect/bitbucket"`} {
		if !strings.Contains(page, want) {
			t.Errorf("integrations page lacks %s", want)
		}
	}
	if code, out := e.post(t, "/api/integrations/github/test", url.Values{}); code != 200 || !strings.Contains(fmt.Sprint(out), "acme/shop (private") {
		t.Errorf("test connection: %d %v", code, out)
	}
	e.post(t, "/api/rules/catalog/01.marker/customize", url.Values{})
	code, out := e.post(t, "/api/contributions", url.Values{"source": {"rule:01.marker.custom"}, "kind": {"rule"}, "title": {"t"}, "target": {"bundle"},
		"file.contributions/x/check.yaml": {"checks: []"}, "signoff": {"Ana B <ana@example.com>"}})
	if code != 400 {
		t.Fatalf("without the DCO box nothing is sent: %d %v", code, out)
	}
	code, out = e.post(t, "/api/contributions", url.Values{"source": {"rule:01.marker.custom"}, "kind": {"rule"}, "title": {"t"}, "target": {"bundle"}, "dco": {"1"},
		"file.contributions/x/check.yaml": {"checks: []"}, "signoff": {"Ana B <ana@example.com>"}})
	if code != 200 || out["Status"] != "saved as a bundle" {
		t.Fatalf("bundle: %d %v", code, out)
	}
	if _, err := os.Stat(out["Target"].(string)); err != nil {
		t.Fatalf("bundle file: %v", err)
	}
	code, out = e.post(t, "/api/contributions", url.Values{"source": {"rule:01.marker.custom"}, "kind": {"rule"}, "title": {"t"}, "target": {"acme/rules"}, "dco": {"1"},
		"file.contributions/x/check.yaml": {"checks: []"}, "signoff": {"Ana B <ana@example.com>"}})
	if code != 200 || out["Status"] != "pull request open" {
		t.Fatalf("pull request: %d %v", code, out)
	}
	f.public = true
	code, out = e.post(t, "/api/contributions", url.Values{"source": {"rule:01.marker.custom"}, "kind": {"rule"}, "title": {"t"}, "target": {"acme/rules"}, "dco": {"1"},
		"file.contributions/x/check.yaml": {"checks: []"}, "signoff": {"Ana B <ana@example.com>"}})
	if code != 200 || out["Status"] != "pull request open" {
		t.Fatalf("a public rules repository takes contributions now the community rules are open: %d %v", code, out)
	}
	if list := e.get(t, "/contributions"); !strings.Contains(list, "Saved as a file") || !strings.Contains(list, `pill wait">PR`) || !strings.Contains(list, "/download\">Download</a>") {
		t.Errorf("contributions list:\n%s", list)
	}
	// A proposal the person turned into a pull request shows its number.
	_ = saveContrib(e.data, contribRecord{Contribution: ui.Contribution{ID: "c-pr42", Kind: "rule", Title: "numbered", Status: proposalOpen, Target: "acme/rules",
		URL: "https://github.com/acme/rules/pull/42", PR: 42, At: time.Now()}})
	if list := e.get(t, "/contributions"); !strings.Contains(list, `pill wait">PR #42 open`) || !strings.Contains(list, "Open PR #42 on GitHub") {
		t.Error("a created pull request shows its number")
	}
	draft := e.get(t, "/contributions/new?from=rule:01.marker.custom")
	if !strings.Contains(draft, "contributions/01.marker.custom/check.yaml") || !strings.Contains(draft, "Developer Certificate of Origin") {
		t.Errorf("review page:\n%s", draft)
	}
	// Open a pull request on GitHub: a prefilled link to the rules
	// repository, in the contributor's own account; recorded here.
	if !strings.Contains(draft, "Open a pull request on GitHub") || !strings.Contains(draft, "tomosuai/tomosu") {
		t.Fatal("the review page offers a pull request on GitHub")
	}
	nr := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := nr.PostForm(e.ui+"/api/contributions", url.Values{"format": {"html"}, "how": {"github"}, "source": {"rule:01.marker.custom"}, "kind": {"rule"}, "title": {"New rule"},
		"body": {"Why it matters"}, "dco": {"1"}, "file.contributions/x/check.yaml": {"checks: []"}, "signoff": {"Ana B <ana@example.com>"}, "token": {consoleToken}})
	if err != nil {
		t.Fatal(err)
	}
	loc, _ := url.Parse(r.Header.Get("Location"))
	if r.StatusCode != 303 || loc == nil || loc.Host != "github.com" || loc.Path != "/tomosuai/tomosu/new/main" ||
		!strings.HasPrefix(loc.Query().Get("filename"), "contributions/01.") || strings.Contains(loc.Query().Get("filename"), "custom") ||
		!strings.Contains(loc.Query().Get("value"), "### `rules/v1/pre-merge/python/01.") || !strings.Contains(loc.Query().Get("value"), "/check.yaml`") ||
		!strings.Contains(loc.Query().Get("value"), "Signed-off-by: Ana B <ana@example.com>") {
		t.Fatalf("proposal link: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	if list := e.get(t, "/contributions"); !strings.Contains(list, "Proposed on GitHub") || !strings.Contains(list, "Create PR") {
		t.Error("the proposal is recorded under Sent and saved")
	}
}

func TestRulesContributeCLI(t *testing.T) {
	data := t.TempDir()
	dir := filepath.Join(data, "proposed-rules", "23.proposed-x")
	os.MkdirAll(filepath.Join(dir, "tests", "positive"), 0o755)
	os.WriteFile(filepath.Join(dir, "check.yaml"), []byte("checks:\n  - id: 23.proposed-x\n    category: \"23\"\n    kind: pre-merge\n    name: X\n    status: shadow\n    tier: unassigned\n    risk: r\n    remediation: {summary: s}\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "tests", "positive", "a.py"), []byte("x = 1  # expect-finding\n"), 0o644)
	out := mustCLI(t, "rules", "contribute", "23.proposed-x", "--data-dir", data)
	if !strings.Contains(out, "Nothing was sent") || !strings.Contains(out, "tests/positive/a.py") {
		t.Fatalf("dry run:\n%s", out)
	}
	if _, err := cli(t, "rules", "contribute", "23.proposed-x", "--data-dir", data, "--yes", "--signoff", "nobody"); exitCode(err) != exitScanError {
		t.Fatal("a bad sign-off must be refused")
	}
	out = mustCLI(t, "rules", "contribute", "23.proposed-x", "--data-dir", data, "--yes", "--signoff", "Ana B <ana@example.com>")
	if !strings.Contains(out, "saved as a bundle") {
		t.Fatalf("%s", out)
	}
}

func envName(k string) string { return brand.Env(k) }

// A rule's track record counts every finding it produced: rejecting one adds
// to Rejected and never lowers Shown. The page names categories and carries
// a report card.
func TestRulesPageTrackRecordAndReportCard(t *testing.T) {
	e := startConsole(t, "")
	var fs struct {
		Findings []struct {
			ID      string `json:"id"`
			CheckID string `json:"check_id"`
		} `json:"findings"`
	}
	waitFor(t, func() bool {
		json.Unmarshal([]byte(e.get(t, "/api/findings?view=pre-merge")), &fs)
		return len(fs.Findings) > 0
	})
	target := fs.Findings[0]
	counts := func() (shown, rejected int) {
		var cat struct {
			Rules []struct {
				ID              string
				Shown, Rejected int
				CategoryName    string
			}
		}
		json.Unmarshal([]byte(e.get(t, "/api/rules/catalog")), &cat)
		for _, r := range cat.Rules {
			if r.ID == target.CheckID {
				if r.CategoryName == "" {
					t.Errorf("%s has no category name", r.ID)
				}
				return r.Shown, r.Rejected
			}
		}
		t.Fatalf("%s is not in the catalogue", target.CheckID)
		return
	}
	shown, rejected := counts()
	if shown == 0 {
		t.Fatalf("%s produced a finding but shows 0", target.CheckID)
	}
	if code, out := e.post(t, "/api/findings/"+target.ID+"/reject", url.Values{"reason": {"false-positive"}}); code != 200 {
		t.Fatalf("reject: %d %v", code, out)
	}
	shown2, rejected2 := counts()
	if shown2 != shown || rejected2 != rejected+1 {
		t.Errorf("after rejecting one finding: shown %d→%d (want unchanged), rejected %d→%d (want +1)", shown, shown2, rejected, rejected2)
	}
	page := e.get(t, "/rules/catalog")
	for _, want := range []string{"Report card", "accepted of those reacted to", "Most rejected", `<option value="01">01 · `} {
		if !strings.Contains(page, want) {
			t.Errorf("the rules page lacks %q", want)
		}
	}
	if strings.Contains(page, `<option>01</option>`) {
		t.Error("categories must be shown by name, not a bare number")
	}
}

func TestDashboardRecommendsWhatIsLeftAndConnectShowsStatus(t *testing.T) {
	e := startConsole(t, "")
	page := e.get(t, "/dashboard")
	for _, want := range []string{"Get started · recommended actions", `data-step="github"`, `href="/integrations#github">Connect</a>`, `href="/health#otel"`, "of 4 done", "Production Reliability Index", "See your PRI over time"} {
		if !strings.Contains(page, want) {
			t.Errorf("dashboard lacks %q", want)
		}
	}
	conn := e.get(t, "/integrations")
	for _, want := range []string{`<span class="pill">Not connected</span>`, "Production: OpenTelemetry", "Connect my personal account"} {
		if !strings.Contains(conn, want) {
			t.Errorf("connect page lacks %q", want)
		}
	}
}

func TestSettingsModelFollowsTheProvider(t *testing.T) {
	e := startConsole(t, "")
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	c.PostForm(e.ui+"/unlock", url.Values{"key": {consoleToken}, "next": {"/settings"}})
	u, _ := url.Parse(e.ui)
	csrf := ""
	for _, ck := range jar.Cookies(u) {
		if ck.Name == "eng_csrf" {
			csrf = ck.Value
		}
	}
	page := e.get(t, "/settings")
	for _, want := range []string{`id="llm-provider"`, `data-models="`, `data-info="`, `<input type="text" name="set.llm.model" id="llm-model"`, `list="llm-model-list"`,
		`<option value="tomosu">Tomosu free account</option>`, `<option value="anthropic">Anthropic (Claude)</option>`, `<option value="deepseek">DeepSeek</option>`,
		`<option value="ollama">Ollama (on your machine)</option>`, `<option value="openai-compatible">Other OpenAI-compatible endpoint</option>`,
		`name="set.llm.base_url"`, "gpt-5.6-sol", `id="llm-load-models"`} {
		if !strings.Contains(page, want) {
			t.Errorf("settings lacks %q", want)
		}
	}
	// Every provider can be chosen: none is a disabled "coming soon" entry.
	for _, gone := range []string{"coming soon", "<option disabled"} {
		if strings.Contains(page, gone) {
			t.Errorf("settings must not offer %q", gone)
		}
	}
	// A model of another provider is refused before anything is saved.
	r, _ := c.PostForm(e.ui+"/api/settings", url.Values{"format": {"html"}, "csrf": {csrf}, "set.llm.provider": {"openai"}, "set.llm.model": {"claude-opus-5-5"}})
	if p := r.Request.URL.Query().Get("problem"); !strings.Contains(p, "belongs to anthropic, but the provider is openai") {
		t.Fatalf("mismatch must be refused: %q", p)
	}
	r, _ = c.PostForm(e.ui+"/api/settings", url.Values{"format": {"html"}, "csrf": {csrf}, "set.llm.provider": {"anthropic"}, "set.llm.model": {"claude-opus-5-5"}})
	if p := r.Request.URL.Query().Get("problem"); p != "" {
		t.Fatalf("a matching model saves: %q", p)
	}
	// Load models asks the provider in the form for its list, before saving.
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"data":[{"id":"qwen3-coder"},{"id":"llama3.3"}]}`))
	}))
	defer fake.Close()
	r, _ = c.PostForm(e.ui+"/api/settings/models", url.Values{"csrf": {csrf}, "set.llm.provider": {"ollama"}, "set.llm.base_url": {fake.URL + "/v1"}})
	var listed struct {
		Models []string `json:"models"`
		Error  string   `json:"error"`
	}
	json.NewDecoder(r.Body).Decode(&listed)
	r.Body.Close()
	if strings.Join(listed.Models, ",") != "llama3.3,qwen3-coder" {
		t.Fatalf("load models: %+v", listed)
	}
	// An endpoint belongs to its provider: switching provider without a new
	// one goes back to the new provider's usual endpoint.
	r, _ = c.PostForm(e.ui+"/api/settings", url.Values{"format": {"html"}, "csrf": {csrf}, "set.llm.provider": {"ollama"}, "set.llm.model": {"qwen3-coder"}, "set.llm.base_url": {fake.URL + "/v1"}})
	if p := r.Request.URL.Query().Get("problem"); p != "" {
		t.Fatalf("saving ollama: %q", p)
	}
	if !strings.Contains(e.get(t, "/settings"), `value="`+fake.URL+`/v1"`) {
		t.Fatal("the endpoint was not saved")
	}
	r, _ = c.PostForm(e.ui+"/api/settings", url.Values{"format": {"html"}, "csrf": {csrf}, "set.llm.provider": {"tomosu"}, "set.llm.model": {"azure-ai-foundry"}, "set.llm.base_url": {fake.URL + "/v1"}})
	if p := r.Request.URL.Query().Get("problem"); p != "" {
		t.Fatalf("saving the Tomosu account: %q", p)
	}
	page = e.get(t, "/settings")
	if strings.Contains(page, fake.URL) || !strings.Contains(page, `<option value="tomosu" selected>`) {
		t.Fatal("switching provider must drop the old endpoint and keep the Tomosu account chosen")
	}
	// The free account offers where the request runs, not model names.
	for _, want := range []string{`<select name="set.llm.model" id="llm-model-fixed"`, `<option value="bedrock">Amazon Bedrock</option>`, `<option value="azure-ai-foundry" selected>Azure AI Foundry</option>`, `id="llm-model-free" hidden`} {
		if !strings.Contains(page, want) {
			t.Errorf("free account settings lack %q", want)
		}
	}
	if regexp.MustCompile(`id="llm-model"[^>]*value="azure-ai-foundry"[^>]*>`).MatchString(page) && !strings.Contains(page, `value="azure-ai-foundry" autocomplete="off" spellcheck="false" disabled>`) {
		t.Error("the free model field must be disabled so only the fixed choice is sent")
	}
}

func TestSettingsKeysPerProviderAndRestartFromTheConsole(t *testing.T) {
	// Saving a secret also sets it in this process; restore it afterwards.
	t.Setenv(envName("LLM_OPENAI_API_KEY"), "")
	e := startConsole(t, "")
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	c.PostForm(e.ui+"/unlock", url.Values{"key": {consoleToken}, "next": {"/settings"}})
	u, _ := url.Parse(e.ui)
	csrf := ""
	for _, ck := range jar.Cookies(u) {
		if ck.Name == "eng_csrf" {
			csrf = ck.Value
		}
	}
	page := e.get(t, "/settings")
	for _, want := range []string{`name="set.llm.anthropic_api_key"`, `name="set.llm.openai_api_key"`} {
		if !strings.Contains(page, want) {
			t.Errorf("settings lacks %s", want)
		}
	}
	// The shared key is for the other providers: its row is hidden while
	// a provider with a key of its own is chosen.
	if !regexp.MustCompile(`<tr data-providers="[^"]*deepseek[^"]*" hidden><td><strong>llm.api_key</strong>`).MatchString(page) {
		t.Error("the shared key row is not limited to the providers without a key of their own")
	}
	me := func() map[string]any {
		r, _ := c.Get(e.ui + "/api/auth/me")
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		r.Body.Close()
		return m
	}
	if m := me(); m["restart_needed"] != false || m["can_restart"] != true {
		t.Fatalf("nothing pending yet, and an admin may restart: %v", m)
	}
	r, _ := c.PostForm(e.ui+"/api/settings", url.Values{"format": {"html"}, "csrf": {csrf}, "set.llm.openai_api_key": {"sk-test-openai"}, "secret.llm.openai_api_key": {"1"}})
	if p := r.Request.URL.Query().Get("problem"); p != "" {
		t.Fatalf("saving the OpenAI key: %s", p)
	}
	if m := me(); m["restart_needed"] != true {
		t.Fatalf("a saved setting waits for a restart: %v", m)
	}
	// Restart: the page answers, then the engine shuts down cleanly and
	// asks to be started again.
	r, err := c.PostForm(e.ui+"/api/engine/restart", url.Values{"format": {"html"}, "csrf": {csrf}, "back": {"/settings"}})
	if err != nil {
		t.Fatal(err)
	}
	if page := readBody(r); !strings.Contains(page, "data-restart-wait=\"/settings\"") {
		t.Fatalf("the restarting page waits and goes back: %.300s", page)
	}
	ch := make(chan error, 1)
	go func() { ch <- e.wait() }()
	select {
	case err := <-ch:
		if !errors.Is(err, errRestart) {
			t.Fatalf("the run must end asking for a restart, got %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the engine did not shut down to restart")
	}
}

func readBody(r *http.Response) string {
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	return string(b)
}

func TestAcceptedAgentPatternBecomesARuleFromContributions(t *testing.T) {
	e := startConsole(t, "")
	seedPattern(t, e.data, 1)
	page := e.get(t, "/contributions")
	// Patterns sit inside the New rule discovered group.
	disc := between(page, `id="discovered"`, "Sent and saved")
	if !strings.Contains(disc, "By pattern → your rules") || !strings.Contains(disc, "File handle leaks on error") || !strings.Contains(disc, "Make a rule") {
		t.Fatalf("an accepted pattern is offered as a rule under New rule discovered:\n%s", disc)
	}
	if !strings.Contains(page, `id="updated"`) || !strings.Contains(page, finding.RouteName[finding.RouteModelFix]) {
		t.Fatal("the page has a Rule updated by Tomosu Agent group")
	}
	key := agentmem.PatternKey("23", "File handle leaks on error")
	r, err := http.PostForm(e.ui+"/api/contributions/propose", url.Values{"format": {"html"}, "pattern": {key}, "token": {consoleToken}})
	if err != nil {
		t.Fatal(err)
	}
	rule := readBody(r)
	if !strings.HasPrefix(r.Request.URL.Path, "/rules/catalog/23.proposed-") || !strings.Contains(rule, "Made from accepted findings") || !strings.Contains(rule, ">flags</span>") {
		t.Fatalf("making the rule opens it with its examples: %s\n%.400s", r.Request.URL, between(rule, "<h1>", "Edit"))
	}
	if p := e.get(t, "/contributions"); !strings.Contains(p, "View rule") {
		t.Fatal("once made, the pattern links to its rule")
	}
}

func TestCorrectTheRuleFromARejectedFinding(t *testing.T) {
	e := startConsole(t, "")
	var fs struct {
		Findings []struct {
			ID string `json:"id"`
		} `json:"findings"`
	}
	waitFor(t, func() bool {
		json.Unmarshal([]byte(e.get(t, "/api/findings?view=pre-merge")), &fs)
		return len(fs.Findings) > 0
	})
	id := fs.Findings[0].ID
	if code, out := e.post(t, "/api/findings/"+id+"/reject", url.Values{"reason": {"false-positive"}}); code != 200 {
		t.Fatalf("reject: %d %v", code, out)
	}
	page := e.get(t, "/contributions")
	if !strings.Contains(page, "Rejected findings → your rules (1)") || !strings.Contains(page, "Correct the rule") || strings.Contains(page, "Waiting for your decision") {
		t.Fatalf("rejected findings offer Correct the rule:\n%s", between(page, "<h2>", "</table>"))
	}
	if rej := between(page, "Rejected findings", "</table>"); !strings.Contains(rej, `class="tag route `) {
		t.Fatalf("a rejected finding shows its group:\n%s", rej)
	}
	r, err := http.PostForm(e.ui+"/api/contributions/correct", url.Values{"format": {"html"}, "finding": {id}, "token": {consoleToken}})
	if err != nil {
		t.Fatal(err)
	}
	rule := readBody(r)
	if !strings.HasSuffix(r.Request.URL.Path, ".custom") || !strings.Contains(rule, "rejected-") || !strings.Contains(rule, ">passes</span>") {
		t.Fatalf("the copy opens with the rejected code as an example it passes: %s\n%.400s", r.Request.URL, between(rule, "Examples", "Edit"))
	}
}

func TestHealthCoversTheNewerFeatures(t *testing.T) {
	e := startConsole(t, "")
	page := e.get(t, "/health")
	for _, want := range []string{"GitHub", "not connected", finding.Agent(), "off: nothing is sent", "Pre-Merge scans", "Your rules", "Sign-in", "Contributions", "tomosuai/tomosu"} {
		if !strings.Contains(page, want) {
			t.Errorf("health lacks %q", want)
		}
	}
}

func TestSettingsShowsOpenTelemetryFirst(t *testing.T) {
	e := startConsole(t, "")
	page := e.get(t, "/settings")
	otel := strings.Index(page, "OpenTelemetry · production data")
	if otel < 0 {
		t.Fatal("settings lacks the OpenTelemetry section")
	}
	for _, key := range []string{"run.listen", "run.otlp_grpc_port", "run.otlp_http_port", "run.otlp_address", "run.docker_network", "run.index_dir", "run.sources"} {
		if !strings.Contains(page, `name="set.`+key+`"`) {
			t.Errorf("settings essentials lack %s", key)
		}
	}
	if people := strings.Index(page, "<h2>People</h2>"); people >= 0 && people < otel {
		t.Error("the OpenTelemetry section must come first")
	}
}

// The Tomosu cloud section lists the master switch first, then what is sent,
// the license key, automatic revert and the CI/CD check.
func TestTomosuCloudSettingsSection(t *testing.T) {
	e := startConsole(t, "")
	page := e.get(t, "/settings")
	sec := strings.Index(page, "<h2>Tomosu cloud</h2>")
	if sec < 0 {
		t.Fatal("no Tomosu cloud section")
	}
	end := strings.Index(page[sec+1:], "<h2")
	if end < 0 {
		end = len(page) - sec - 1
	}
	cloud := page[sec : sec+1+end]
	// Every cloud setting, in this order: the master switch first, what is
	// sent, then Pro and fix safety.
	keys := []string{"cloud.enabled", "cloud.channels.pri", "cloud.sync_interval", "cloud.channels.signals", "cloud.channels.identity",
		"cloud.signals_interval", "cloud.license_key", "cloud.channels.outcomes", "fix_safety.auto_revert", "ci_gate.enabled"}
	last := -1
	for _, k := range keys {
		i := strings.Index(cloud, ">"+k+"<")
		if i < 0 {
			t.Errorf("the Tomosu cloud section lacks %s", k)
			continue
		}
		if i < last {
			t.Errorf("%s is out of order in the Tomosu cloud section", k)
		}
		last = i
	}
	if strings.Contains(page, "CI/CD check · before a fix pull request") {
		t.Error("the CI/CD check belongs in the Tomosu cloud section, not a section of its own")
	}
}

// The cloud channels and their intervals are on by default, listed on the
// Settings page where they are explained, and turned off from the console's
// form or the terminal.
func TestCloudChannelsOnByDefaultAndTurnedOffFromConsoleOrTerminal(t *testing.T) {
	e := startConsole(t, "")
	page := e.get(t, "/settings")
	for _, k := range []string{"cloud.enabled", "cloud.channels.pri", "cloud.channels.signals", "cloud.channels.identity", "cloud.channels.outcomes"} {
		if !strings.Contains(page, `<select name="set.`+k+`"><option value="true" selected>On</option>`) {
			t.Errorf("/settings does not offer %s as On/Off, on by default", k)
		}
	}
	for _, k := range []string{"cloud.sync_interval", "cloud.signals_interval"} {
		if !strings.Contains(page, `name="set.`+k+`"`) {
			t.Errorf("/settings does not offer %s", k)
		}
	}
	// The defaults, from the terminal.
	for k, want := range map[string]string{"cloud.enabled": "true", "cloud.channels.pri": "true", "cloud.channels.signals": "true", "cloud.channels.identity": "true",
		"cloud.channels.outcomes": "true", "cloud.sync_interval": "1m0s", "cloud.signals_interval": "1h"} {
		out, err := cli(t, "settings", "get", k, "--engine", e.ui)
		if err != nil || !strings.Contains(out, k+" = "+want) {
			t.Errorf("settings get %s: %q %v (want %s)", k, out, err, want)
		}
	}

	// The console's form turns the learning signals off.
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := noFollow.PostForm(e.ui+"/api/settings", url.Values{"format": {"html"}, "token": {consoleToken}, "set.cloud.channels.signals": {"false"}})
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if loc := r.Header.Get("Location"); strings.Contains(loc, "problem=") {
		t.Fatalf("the console form refused to turn the signals off (%d %s)", r.StatusCode, loc)
	}
	if b, _ := os.ReadFile(e.cfg); !strings.Contains(string(b), "signals: false") {
		t.Fatalf("the console form did not turn the signals off:\n%s", b)
	}

	// So does the terminal, for identity.
	if _, err := cli(t, "settings", "set", "cloud.channels.identity=false", "--engine", e.ui); err != nil {
		t.Fatalf("settings set from the terminal: %v", err)
	}
	if b, _ := os.ReadFile(e.cfg); !strings.Contains(string(b), "identity: false") {
		t.Fatalf("the terminal did not turn identity off:\n%s", b)
	}
	// And the master switch, which the running engine obeys at once.
	if _, err := cli(t, "settings", "set", "cloud.enabled=false", "--engine", e.ui); err != nil {
		t.Fatalf("settings set cloud.enabled: %v", err)
	}
	if b, _ := os.ReadFile(e.cfg); !strings.Contains(string(b), "enabled: false") {
		t.Fatalf("the terminal did not turn the cloud off:\n%s", b)
	}
	if page := e.get(t, "/audit/signals"); !strings.Contains(page, "cloud.enabled is false") {
		t.Error("the Shared data page does not say the cloud is off")
	}
}

func TestRulesPageFilters(t *testing.T) {
	e := startConsole(t, "")
	// By default the page lists every rule, whatever its status.
	page := e.get(t, "/rules/catalog")
	if !strings.Contains(page, `<option value="" selected>All statuses</option>`) {
		t.Error("the default status filter must be All statuses")
	}
	if det := e.get(t, "/rules/catalog?status=detecting"); strings.Contains(det, "not implemented") ||
		!strings.Contains(det, `<option value="detecting" selected>Rules that detect</option>`) {
		t.Error("Rules that detect must leave out catalogue entries without detection logic")
	}
	run := e.get(t, "/rules/catalog?kind=runtime&status=all")
	if !strings.Contains(run, `<option selected>runtime</option>`) || strings.Contains(run, "<td>pre-merge") {
		t.Error("kind=runtime must list runtime signals only")
	}
	py := e.get(t, "/rules/catalog?lang=python")
	if !strings.Contains(py, `<option selected>python</option>`) || !strings.Contains(py, "python</div>") {
		t.Error("lang=python must list Python rules and show their language")
	}
}
