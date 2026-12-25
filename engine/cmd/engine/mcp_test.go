// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// --- every feature, command and console action has an MCP tool ---

func toolsByName() map[string]toolSpec {
	m := map[string]toolSpec{}
	for _, t := range mcpTools() {
		m[t.name] = t
	}
	return m
}

func TestEveryFeatureHasAnMCPTool(t *testing.T) {
	have := map[string]string{}
	for _, tl := range mcpTools() {
		for _, f := range tl.features {
			have[f] = tl.name
		}
	}
	for _, p := range parity {
		if _, ok := have[p.Feature]; !ok {
			t.Errorf("feature %q (docs/parity.md) has no MCP tool: add it to a tool's features in mcp_tools.go", p.Feature)
		}
	}
	// docs/parity.md names each feature's tool.
	raw, err := os.ReadFile("../../../docs/parity.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.ReplaceAll(string(raw), `\|`, "|")
	for f, tool := range have {
		if !strings.Contains(doc, "| "+f+" |") {
			t.Errorf("tool %s lists feature %q, which docs/parity.md does not have", tool, f)
		}
	}
	for _, line := range strings.Split(doc, "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 6 {
			continue
		}
		feature := strings.TrimSpace(cells[1])
		tool, ok := have[feature]
		if !ok {
			continue
		}
		if !strings.Contains(line, "`"+tool+"`") {
			t.Errorf("docs/parity.md: the row %q does not name its MCP tool `%s`", feature, tool)
		}
	}
}

// mcpCmdWords is a command's leading words, before flags, placeholders
// and values: "fix accept --pr <finding-id>" -> "fix accept". A choice
// "a|b" expands to each.
func mcpCmdWords(s string) []string {
	var words []string
	for _, w := range strings.Fields(s) {
		if strings.HasPrefix(w, "-") || strings.HasPrefix(w, "<") || strings.HasPrefix(w, "[") || w == "|" ||
			strings.ToLower(w) != w || strings.ContainsAny(w, "=.") {
			break
		}
		words = append(words, w)
	}
	out := []string{""}
	for _, w := range words {
		var next []string
		for _, alt := range strings.Split(w, "|") {
			for _, o := range out {
				next = append(next, strings.TrimSpace(o+" "+alt))
			}
		}
		out = next
	}
	return out
}

// coveredBy names the tool that covers a command: one listing it, a more
// general form of it, or one of its subcommands.
func coveredBy(cmd string) string {
	for _, tl := range mcpTools() {
		for _, c := range tl.covers {
			for _, have := range mcpCmdWords(c) {
				for _, want := range mcpCmdWords(cmd) {
					if want == "" || have == "" {
						continue
					}
					if want == have || strings.HasPrefix(have, want+" ") ||
						(strings.HasPrefix(want, have+" ") && strings.Contains(have, " ")) {
						return tl.name
					}
				}
			}
		}
	}
	return ""
}

func TestEveryCommandHasAnMCPToolOrAReason(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	// The top-level commands are the cases of runCommand's switch.
	body := string(b)
	body = body[strings.Index(body, "func runCommand("):]
	body = body[:strings.Index(body, "\nfunc ")]
	cases := regexp.MustCompile(`(?m)^\tcase "([a-z-]+)":`).FindAllStringSubmatch(body, -1)
	if len(cases) < 30 {
		t.Fatalf("found %d commands in runCommand; the test no longer reads it right", len(cases))
	}
	help := usage()
	for _, c := range cases {
		cmd := c[1]
		if _, ok := mcpLeftOut[cmd]; ok {
			continue
		}
		covered := false
		for _, tl := range mcpTools() {
			for _, cv := range tl.covers {
				for _, w := range mcpCmdWords(cv) {
					if strings.Fields(w)[0] == cmd {
						covered = true
					}
				}
			}
		}
		// Commands with subcommands: every subcommand in the help needs a
		// tool too.
		re := regexp.MustCompile(`(?m)^  \S+ ` + regexp.QuoteMeta(cmd) + `(?: ([a-z][a-z-]+(?:\|[a-z-]+)*))?`)
		for _, m := range re.FindAllStringSubmatch(help, -1) {
			if m[1] == "" {
				continue
			}
			for _, sub := range strings.Split(m[1], "|") {
				full := cmd + " " + sub
				if _, ok := mcpLeftOut[full]; ok {
					continue
				}
				if coveredBy(full) == "" {
					t.Errorf("command %q has no MCP tool: add it to a tool's covers, or to mcpLeftOut with the reason", full)
				}
			}
		}
		if !covered {
			t.Errorf("command %q has no MCP tool: add it to a tool's covers, or to mcpLeftOut with the reason", cmd)
		}
	}
}

func TestEveryConsoleActionHasAnMCPTool(t *testing.T) {
	for route, cmd := range consoleActions {
		if coveredBy(cmd) == "" {
			t.Errorf("console action %s (%s) has no MCP tool", route, cmd)
		}
	}
}

func TestToolsAreWellFormed(t *testing.T) {
	help := usage()
	names := map[string]bool{}
	snake := regexp.MustCompile(`^[a-z][a-z_]*$`)
	for _, tl := range mcpTools() {
		if names[tl.name] {
			t.Errorf("two tools named %s", tl.name)
		}
		names[tl.name] = true
		if !snake.MatchString(tl.name) {
			t.Errorf("tool name %q is not snake_case", tl.name)
		}
		if tl.desc == "" || tl.title == "" || tl.run == nil {
			t.Errorf("tool %s lacks a title, description or run", tl.name)
		}
		if scopeRank(tl.scope) == 0 {
			t.Errorf("tool %s has scope %q", tl.name, tl.scope)
		}
		if tl.readOnly && tl.destructive != nil {
			t.Errorf("tool %s is both read-only and destructive", tl.name)
		}
		for _, c := range tl.covers {
			if strings.Contains(help, " "+c) {
				continue
			}
			for _, w := range mcpCmdWords(c) {
				if !strings.Contains(help, " "+w) {
					t.Errorf("tool %s covers %q, which is not in the help", tl.name, w)
				}
			}
		}
	}
	if n := len(names); n != 39 {
		t.Errorf("%d tools; docs/mcp.md and the plan list 39: update both when adding one", n)
	}
	for cmd := range mcpLeftOut {
		if !strings.Contains(help, " "+cmd) && cmd != "dev" && cmd != "mcp" {
			t.Errorf("mcpLeftOut lists %q, which is not in the help", cmd)
		}
	}
}

func TestScopesHideTools(t *testing.T) {
	count := func(scope string) int {
		return len(newMCPServer(&mcpEnv{scope: scope, base: "http://127.0.0.1:1"}).Tools())
	}
	r, w, a := count("read"), count("write"), count("admin")
	if !(r < w && w < a && a == 39) {
		t.Errorf("tools by scope: read %d, write %d, admin %d; want fewer for less, 39 for admin", r, w, a)
	}
	for _, tl := range newMCPServer(&mcpEnv{scope: "read", base: "http://127.0.0.1:1"}).Tools() {
		if tl.Name == "keys" || tl.Name == "purge" || tl.Name == "settings" || tl.Name == "fix" {
			t.Errorf("a read key sees %s", tl.Name)
		}
	}
}

// --- driving the server against a running engine ---

type mcpClient struct {
	t   *testing.T
	in  io.Writer
	out *bufio.Scanner
	id  int
}

func startMCP(t *testing.T, env *mcpEnv) *mcpClient {
	t.Helper()
	cr, cw := io.Pipe()
	sr, sw := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = newMCPServer(env).Serve(ctx, cr, sw); sw.Close(); close(done) }()
	t.Cleanup(func() { cw.Close(); cancel(); <-done })
	sc := bufio.NewScanner(sr)
	sc.Buffer(make([]byte, 1<<20), 32<<20)
	c := &mcpClient{t: t, in: cw, out: sc}
	c.rpc("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}})
	return c
}

func (c *mcpClient) rpc(method string, params any) map[string]any {
	c.t.Helper()
	c.id++
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method, "params": params})
	if _, err := c.in.Write(append(b, '\n')); err != nil {
		c.t.Fatal(err)
	}
	for {
		got := make(chan []byte, 1)
		go func() {
			if c.out.Scan() {
				got <- append([]byte{}, c.out.Bytes()...)
			} else {
				got <- nil
			}
		}()
		var line []byte
		select {
		case line = <-got:
		case <-time.After(3 * time.Minute):
			c.t.Fatalf("%s: no answer", method)
		}
		if line == nil {
			c.t.Fatalf("%s: server closed", method)
		}
		var m map[string]any
		_ = json.Unmarshal(line, &m)
		if m["method"] == "notifications/progress" {
			continue
		}
		if r, ok := m["result"].(map[string]any); ok {
			return r
		}
		c.t.Fatalf("%s: %s", method, line)
	}
}

// tool calls a tool and returns its text; failed tools fail the test
// unless wantError.
func (c *mcpClient) tool(name string, args map[string]any, wantError bool) string {
	c.t.Helper()
	r := c.rpc("tools/call", map[string]any{"name": name, "arguments": args})
	text := r["content"].([]any)[0].(map[string]any)["text"].(string)
	if isErr, _ := r["isError"].(bool); isErr != wantError {
		c.t.Fatalf("%s %v: isError=%v: %s", name, args, isErr, text)
	}
	return text
}

func TestMCPAgainstARunningEngine(t *testing.T) {
	e := startConsole(t, "")
	t.Setenv(envName("RULES_DIR"), e.rules)
	t.Setenv(envName("ENGINE"), "")
	env := &mcpEnv{base: e.ui, token: consoleToken, scope: "admin", remote: true}
	env.apply()
	c := startMCP(t, env)

	tools := c.rpc("tools/list", nil)["tools"].([]any)
	if len(tools) != 39 {
		t.Errorf("tools/list gave %d tools, want 39", len(tools))
	}
	if got := c.tool("health", nil, false); !strings.Contains(got, "checks") {
		t.Errorf("health = %.300s", got)
	}
	if got := c.tool("services", nil, false); !strings.HasPrefix(strings.TrimSpace(got), "{") {
		t.Errorf("services is not JSON: %.300s", got)
	}
	got := c.tool("scan", map[string]any{"path": e.src}, false)
	if !strings.Contains(got, "findings") {
		t.Fatalf("scan = %.500s", got)
	}
	ids := regexp.MustCompile(`id ([\w-]+)\)`).FindStringSubmatch(got)
	if ids == nil {
		t.Fatalf("scan listed no finding ids: %.800s", got)
	}
	if got := c.tool("finding", map[string]any{"id": ids[1], "path": e.src}, false); !strings.Contains(strings.ToLower(got), "reason") {
		t.Errorf("finding = %.400s", got)
	}
	if got := c.tool("findings", map[string]any{"view": "pre-merge"}, false); got == "" {
		t.Error("findings answered nothing")
	}
	if got := c.tool("dashboard", nil, false); got == "" {
		t.Error("dashboard answered nothing")
	}
	if got := c.tool("rules_catalog", nil, false); got == "" {
		t.Error("rules_catalog answered nothing")
	}
	if got := c.tool("otel_setup", map[string]any{"service": "checkout", "language": "python", "collector": true}, false); !strings.Contains(got, "OTEL_SERVICE_NAME=checkout") || !strings.Contains(got, "otlp/tomosu") {
		t.Errorf("otel_setup = %s", got)
	}
	if got := c.tool("otel_verify", nil, false); !strings.Contains(got, "Services") {
		t.Errorf("otel_verify = %.300s", got)
	}

	// A change waits for the person: without confirmation nothing happens.
	got = c.tool("keys", map[string]any{"action": "create", "name": "from-mcp"}, false)
	if !strings.Contains(got, "Nothing changed yet") {
		t.Fatalf("keys create without confirmation = %s", got)
	}
	if list := c.tool("keys", map[string]any{"action": "list"}, false); strings.Contains(list, "from-mcp") {
		t.Fatal("the key was created without confirmation")
	}
	got = c.tool("keys", map[string]any{"action": "create", "name": "from-mcp", "confirmed": true}, false)
	if !strings.Contains(got, "from-mcp") {
		t.Fatalf("keys create confirmed = %s", got)
	}
	if list := c.tool("keys", map[string]any{"action": "list"}, false); !strings.Contains(list, "from-mcp") {
		t.Errorf("the confirmed key is not listed: %s", list)
	}
	// Bad arguments are the assistant's problem, said plainly.
	if got := c.tool("fix", map[string]any{"action": "explode"}, true); !strings.Contains(got, "must be one of") {
		t.Errorf("bad action = %s", got)
	}
}

func TestMCPInstallWritesEachAssistantsFile(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	// An existing file keeps its other servers and settings.
	os.WriteFile(".mcp.json", []byte(`{"mcpServers":{"other":{"command":"x"}},"keep":true}`), 0o644)
	for _, client := range mcpClients {
		if _, err := cli(t, "mcp", "install", client); err != nil {
			t.Fatalf("%s: %v", client, err)
		}
		path, key := mcpClientFile(client, false)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v", client, err)
		}
		var doc map[string]any
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatalf("%s wrote invalid JSON: %v", client, err)
		}
		srv := doc[key].(map[string]any)[brand.BinaryName]
		if srv == nil {
			t.Errorf("%s: no server in %s: %s", client, path, b)
		}
		if client == "claude-code" && (doc["keep"] != true || doc[key].(map[string]any)["other"] == nil) {
			t.Errorf("claude-code: other settings were lost: %s", b)
		}
		if client == "vscode" && !strings.Contains(string(b), `"stdio"`) {
			t.Errorf("vscode needs type stdio: %s", b)
		}
	}
	if _, err := cli(t, "mcp", "install", "notepad"); err == nil {
		t.Error("an unknown assistant was accepted")
	}
	os.WriteFile(".mcp.json", []byte(`{broken`), 0o644)
	if _, err := cli(t, "mcp", "install", "claude-code"); err == nil || !strings.Contains(err.Error(), "left alone") {
		t.Errorf("a broken settings file was overwritten: %v", err)
	}
}

// The engine inside the MCP server starts with nothing set up, and data
// from Datadog reaches it and shows as a production service.
func TestEmbeddedEngineReadsDatadog(t *testing.T) {
	if testing.Short() {
		t.Skip("starts an engine")
	}
	t.Setenv(envName("UI_TOKEN"), "")
	t.Setenv(envName("ENGINE"), "")
	t.Setenv(envName("CONFIG"), "")
	t.Chdir(t.TempDir())
	now := time.Now().UTC()
	ts := func(d time.Duration) string { return now.Add(d).Format("2006-01-02T15:04:05.000Z") }
	var spans []string
	for i := 0; i < 40; i++ {
		spans = append(spans, fmt.Sprintf(`{"id":"s%d","attributes":{"service":"dd-checkout","env":"prod","type":"web","resource_name":"POST /orders",
 "trace_id":"%d","span_id":"%d","start_timestamp":"%s","end_timestamp":"%s","tags":["version:abc123"],
 "custom":{"http":{"method":"POST","status_code":"500","route":"/orders"},"error":{"type":"TimeoutError","message":"upstream timed out"}}}}`,
			i, 1000+i, 5000+i, ts(-time.Duration(90-i)*time.Second), ts(-time.Duration(90-i)*time.Second+300*time.Millisecond)))
	}
	dd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("DD-API-KEY") != "k" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if strings.Contains(r.URL.Path, "spans") {
			io.WriteString(w, `{"data":[`+strings.Join(spans, ",")+`]}`)
			return
		}
		io.WriteString(w, `{"data":[]}`)
	}))
	defer dd.Close()

	grpc, httpPort := freePort(t), freePort(t)
	sup := &embeddedEngine{dataDir: t.TempDir(), log: io.Discard, grpcPort: grpc, httpPort: httpPort}
	ctx := context.Background()
	if err := sup.start(ctx); err != nil {
		t.Fatal(err)
	}
	defer sup.stop()
	env := &mcpEnv{base: sup.base, token: sup.token, embedded: sup, scope: "admin"}
	env.apply()
	c := startMCP(t, env)
	if got := c.tool("health", nil, false); !strings.Contains(got, "inside this MCP server") {
		t.Errorf("health = %.300s", got)
	}
	// The reader is pointed at the fake Datadog; the tool path checks the
	// keys and opens the receiver.
	t.Setenv("DD_API_KEY", "k")
	t.Setenv("DD_APP_KEY", "a")
	ddBase = dd.URL
	defer func() { ddBase = "" }()
	got := c.tool("connect_datadog", map[string]any{"action": "connect", "confirmed": true, "lookback_minutes": float64(10)}, false)
	if !strings.Contains(got, "Reading from Datadog") {
		t.Fatalf("connect_datadog = %s", got)
	}
	cl := newEngineClient(env.base, env.token)
	waitFor(t, func() bool {
		var resp map[string]any
		if cl.get("/api/runtime/services", &resp) != nil {
			return false
		}
		return strings.Contains(fmt.Sprint(resp), "dd-checkout")
	})
	if got := c.tool("connect_datadog", map[string]any{"action": "status"}, false); !strings.Contains(got, "spans") {
		t.Errorf("status = %s", got)
	}
}

// Every tool runs its command the right way: whatever the engine answers
// (some need a model or a sign-in this test engine lacks), no tool may
// build a command line the command does not accept.
func TestEveryToolBuildsAValidCommand(t *testing.T) {
	e := startConsole(t, "")
	t.Setenv(envName("RULES_DIR"), e.rules)
	t.Setenv(envName("ENGINE"), "")
	t.Setenv("DD_API_KEY", "")
	t.Setenv("DD_APP_KEY", "")
	env := &mcpEnv{base: e.ui, token: consoleToken, scope: "admin", remote: true}
	env.apply()
	c := startMCP(t, env)
	tmp := t.TempDir()
	report := filepath.Join(tmp, "results.json")
	os.WriteFile(report, []byte(`{"findings":[]}`), 0o600)
	calls := []struct {
		tool string
		args map[string]any
	}{
		{"health", nil}, {"connect_code", map[string]any{"path": e.src}}, {"otel_setup", nil}, {"otel_verify", nil},
		{"connect_datadog", map[string]any{"action": "status"}}, {"connect_datadog", map[string]any{"action": "connect", "confirmed": true}},
		{"connect_code_host", map[string]any{"action": "test", "host": "github"}}, {"sign_in", map[string]any{"action": "status"}},
		{"ingest", map[string]any{"action": "status"}}, {"index", map[string]any{"action": "pull", "store": tmp, "dir": filepath.Join(tmp, "ix")}},
		{"publish", map[string]any{"to": "github", "report": report, "confirmed": true}},
		{"scans", map[string]any{"action": "list"}}, {"report", map[string]any{"kind": "scan", "path": e.src, "out": filepath.Join(tmp, "r.pdf")}},
		{"report", map[string]any{"kind": "runtime", "service": "svc", "out": filepath.Join(tmp, "rt.pdf")}},
		{"findings", map[string]any{"view": "all", "severity": "High"}}, {"fix_draft", map[string]any{"id": "f-nope", "path": e.src}},
		{"autofix", map[string]any{"action": "plan", "repo": "acme/svc"}}, {"autofix", map[string]any{"action": "show", "plan_id": "nope"}},
		{"fix_prs", nil}, {"fix_timeline", nil}, {"services", nil}, {"service", map[string]any{"id": "nope"}}, {"graph", nil},
		{"rules_catalog", map[string]any{"action": "list"}}, {"rules_catalog", map[string]any{"action": "stats"}},
		{"rule_write", map[string]any{"action": "facts", "lang": "python", "target": "call"}}, {"rule_write", map[string]any{"action": "validate", "dir": e.rules}},
		{"rule_customize", map[string]any{"action": "list"}}, {"rule_bundles", map[string]any{"action": "status"}},
		{"contribute", map[string]any{"action": "queue"}}, {"contribute", map[string]any{"action": "list"}},
		{"signals", nil}, {"agent", map[string]any{"action": "status"}}, {"agent", map[string]any{"action": "digest"}},
		{"memory", map[string]any{"action": "stats"}}, {"purge", map[string]any{"what": "events", "before": "3650d"}},
		{"dashboard", nil}, {"dashboard", map[string]any{"action": "audit"}}, {"dashboard", map[string]any{"action": "tasks"}},
		{"settings", map[string]any{"action": "list"}}, {"settings", map[string]any{"action": "get", "key": "llm.enabled"}},
		{"settings", map[string]any{"action": "config_check"}},
		{"keys", map[string]any{"action": "list"}}, {"unlock_link", nil}, {"cloud", map[string]any{"action": "status"}},
		{"prorules", nil}, {"profile", nil},
	}
	seen := map[string]bool{}
	for _, call := range calls {
		seen[call.tool] = true
		r := c.rpc("tools/call", map[string]any{"name": call.tool, "arguments": call.args})
		text := r["content"].([]any)[0].(map[string]any)["text"].(string)
		low := strings.ToLower(text)
		if strings.Contains(low, "flag provided but not defined") || strings.HasPrefix(low, "usage:") || strings.Contains(low, "\nusage:") || strings.Contains(low, "unknown argument") {
			t.Errorf("%s %v built a wrong command: %.400s", call.tool, call.args, text)
		}
	}
	// The tools left out here need a browser, a model, a code host, or
	// would restart the engine under the test; TestMCPAgainstARunningEngine
	// and the fix tests cover the rest.
	for _, name := range []string{"scan", "finding", "fix", "sign_in", "connect_code_host", "agent", "cloud"} {
		seen[name] = true
	}
	for _, tl := range mcpTools() {
		if !seen[tl.name] {
			t.Errorf("tool %s is not exercised by any test", tl.name)
		}
	}
}

// Over HTTP, each request's key is the key the engine sees.
func TestMCPOverHTTPUsesEachRequestsKey(t *testing.T) {
	e := startConsole(t, "")
	t.Setenv(envName("ENGINE"), "")
	env := &mcpEnv{base: e.ui, scope: "admin", remote: true, http: true}
	env.apply()
	t.Setenv(envName("UI_TOKEN"), "")
	keyOnly.Store(true) // as runMCP does for --http
	t.Cleanup(func() { keyOnly.Store(false) })
	h := httptest.NewServer(mcpHTTPHandler(newMCPServer(env), env))
	defer h.Close()
	post := func(key, body string) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, h.URL, strings.NewReader(body))
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, _ := post("", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); code != http.StatusUnauthorized {
		t.Errorf("no key: %d, want 401", code)
	}
	call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"keys","arguments":{"action":"list"}}}`
	if code, body := post(consoleToken, call); code != 200 || strings.Contains(body, `"isError":true`) {
		t.Errorf("right key: %d %s", code, body)
	}
	// This engine is on the same computer, so it answers reads without a key:
	// a made-up key must still be refused before any tool runs.
	services := `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"services","arguments":{}}}`
	for _, body := range []string{call, services, `{"jsonrpc":"2.0","id":5,"method":"tools/list"}`} {
		if code, got := post("wrong-key", body); code != http.StatusUnauthorized {
			t.Errorf("a made-up key got %d %s, want 401", code, got)
		}
	}
	// A read key reads, and is refused a tool that needs more.
	_, made := post(consoleToken, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"keys","arguments":{"action":"create","name":"reader","scope":"read","confirmed":true}}}`)
	readKey := regexp.MustCompile(`ak_[A-Za-z0-9_-]+`).FindString(made)
	if readKey == "" {
		t.Fatalf("no key created: %s", made)
	}
	if code, body := post(readKey, services); code != 200 || strings.Contains(body, `"isError":true`) {
		t.Errorf("a read key could not read: %d %s", code, body)
	}
	if _, body := post(readKey, call); !strings.Contains(body, "needs a key with the admin scope") {
		t.Errorf("a read key listed the keys: %s", body)
	}
	// Over HTTP the client cannot be asked, so a change waits for confirmed.
	_, body := post(consoleToken, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"keys","arguments":{"action":"create","name":"x"}}}`)
	if !strings.Contains(body, "Nothing changed yet") {
		t.Errorf("unconfirmed change over HTTP: %s", body)
	}
	if code, _ := post(consoleToken, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); code != http.StatusAccepted {
		t.Errorf("notification: %d, want 202", code)
	}
}
