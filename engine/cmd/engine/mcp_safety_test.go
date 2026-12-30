// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/datadog"
	"github.com/tomosuai/tomosu/engine/mcp"
)

// httpMCP is an MCP server over HTTP in front of a stand-in engine. It
// returns a tool caller and the requests the engine saw as "key path".
func httpMCP(t *testing.T, me string) (call func(tool string, args map[string]any) (int, string), seen func() []string) {
	t.Helper()
	var mu sync.Mutex
	var reqs []string
	eng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/me" {
			io.WriteString(w, me)
			return
		}
		mu.Lock()
		reqs = append(reqs, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")+" "+r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/scan" { // else the command waits for the scan to finish
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, "{}")
	}))
	t.Cleanup(eng.Close)
	t.Setenv(envName("ENGINE"), "")
	t.Setenv(envName("UI_TOKEN"), "")
	keyOnly.Store(true) // as runMCP does for --http
	t.Cleanup(func() { keyOnly.Store(false) })
	env := &mcpEnv{base: eng.URL, scope: "admin", remote: true, http: true}
	env.apply()
	h := httptest.NewServer(mcpHTTPHandler(newMCPServer(env), env))
	t.Cleanup(h.Close)
	call = func(tool string, args map[string]any) (int, string) {
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		req, _ := http.NewRequest(http.MethodPost, h.URL, strings.NewReader(string(b)))
		req.Header.Set("Authorization", "Bearer callers-key")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	seen = func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := reqs
		reqs = nil
		return out
	}
	return call, seen
}

// Everything offered over HTTP is done by the engine with the caller's key,
// and leaves nothing on the MCP server's own computer.
func TestHTTPToolsOnlyUseTheEngine(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(envName("DATA_DIR"), "")
	t.Chdir(cwd)
	call, seen := httpMCP(t, `{"key_scope":"admin"}`)
	values := map[string]any{"id": "f-1", "repo": "acme/svc", "public": true, "pull_request": true, "reason": "not_applicable", "use": "corrected",
		"plan_id": "p1", "pattern": "x", "key": "llm.enabled", "values": []any{"llm.enabled=false"}, "schedule": "hourly", "version": 1,
		"name": "n", "host": "github", "service": "svc", "requests_a_day": 5, "confirmed": true}
	byName := toolsByName()
	for name, h := range mcpOverHTTP {
		full, ok := byName[name]
		if !ok {
			t.Errorf("mcpOverHTTP lists %q, which is not a tool", name)
			continue
		}
		for _, w := range h.without {
			found := false
			for _, p := range full.params {
				found = found || p.name == w
			}
			if !found {
				t.Errorf("%s has no argument %q to leave out", name, w)
			}
		}
		spec, _ := overHTTP(full)
		actions := []string{""}
		for _, p := range spec.params {
			if p.name == "action" {
				actions = p.enum
			}
		}
		for _, act := range actions {
			args := map[string]any{}
			for _, p := range spec.params {
				if v, ok := values[p.name]; ok {
					args[p.name] = v
				}
			}
			if act != "" {
				args["action"] = act
			}
			if name == "autofix" {
				delete(args, "service") // a plan is for a repository or a service
			}
			if spec.destructive != nil {
				args["confirmed"] = true
			}
			seen()
			code, body := call(name, args)
			got := seen()
			if code != http.StatusOK || strings.Contains(body, "unknown argument") || strings.Contains(body, "usage:") {
				t.Errorf("%s %s: %d %s", name, act, code, body)
			}
			if name != "otel_setup" && len(got) == 0 { // otel_setup only explains
				t.Errorf("%s %s never asked the engine, so it worked on the server's own computer: %s", name, act, body)
			}
			for _, r := range got {
				if !strings.HasPrefix(r, "callers-key ") {
					t.Errorf("%s %s asked the engine without the caller's key: %q", name, act, r)
				}
			}
		}
	}
	for _, dir := range []string{home, cwd} {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				t.Errorf("a tool called over HTTP wrote %s on the server", p)
			}
			return nil
		})
	}
}

func TestHTTPRefusesLocalToolsAndUncheckedKeys(t *testing.T) {
	call, seen := httpMCP(t, `{"key_scope":"admin"}`)
	dir := t.TempDir()
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"report", map[string]any{"kind": "scan", "path": dir, "out": filepath.Join(dir, "r.pdf")}},
		{"scan", map[string]any{"path": dir}},
		{"scan", nil},
		{"finding", map[string]any{"id": "f-1", "path": dir}},
		{"fix", map[string]any{"action": "accept", "id": "f-1", "path": dir, "confirmed": true}},
		{"fix", map[string]any{"action": "accept", "id": "f-1", "confirmed": true}},
		{"purge", map[string]any{"what": "all", "confirmed": true}},
		{"cloud", map[string]any{"action": "off", "confirmed": true}},
		{"rule_customize", map[string]any{"action": "save", "id": "x", "file": filepath.Join(dir, "x"), "confirmed": true}},
		{"connect_datadog", map[string]any{"action": "status"}},
	} {
		if _, body := call(c.tool, c.args); !strings.Contains(body, "unknown tool") && !strings.Contains(body, `"isError":true`) {
			t.Errorf("%s %v worked over HTTP: %s", c.tool, c.args, body)
		}
	}
	if got := seen(); len(got) > 0 {
		t.Errorf("refused calls still reached the engine: %v", got)
	}
	// A key the engine does not know, and an engine that cannot say.
	call, _ = httpMCP(t, `{"key_scope":""}`)
	if code, _ := call("health", nil); code != http.StatusUnauthorized {
		t.Errorf("unknown key: %d, want 401", code)
	}
	call, _ = httpMCP(t, `{"can_change":true}`)
	if code, body := call("health", nil); code != http.StatusBadGateway || !strings.Contains(body, "older") {
		t.Errorf("older engine: %d %s, want 502", code, body)
	}
}

// The commands take flags anywhere, so no tool may pass one on as a value.
func TestToolValuesAreNeverFlags(t *testing.T) {
	call, seen := httpMCP(t, `{"key_scope":"admin"}`)
	if _, body := call("finding", map[string]any{"id": " --json"}); !strings.Contains(body, "may not start with") || len(seen()) > 0 {
		t.Errorf("a flag passed as an id: %s", body)
	}
	c := startMCP(t, &mcpEnv{base: "http://127.0.0.1:1", scope: "admin", remote: true})
	for _, x := range []struct {
		tool string
		args map[string]any
	}{
		{"contribute", map[string]any{"action": "preview", "id": "finding:f-1", "signoff": "A <a@example.com>", "path": "--yes"}},
		{"contribute", map[string]any{"action": "preview", "id": "--yes"}},
		{"rule_bundles", map[string]any{"action": "import", "paths": []any{"ok", "--x"}, "confirmed": true}},
		{"rule_bundles", map[string]any{"action": "import", "paths": "ok, --x", "confirmed": true}},
		{"purge", map[string]any{"what": "events", "before": "--yes"}},
	} {
		if got := c.tool(x.tool, x.args, true); !strings.Contains(got, "may not start with") {
			t.Errorf("%s %v = %s", x.tool, x.args, got)
		}
	}
	if err := noFlags(toolsByName()["rule_write"], targs{"bad_code": "- item", "value": "-1", "id": "x"}); err != nil {
		t.Errorf("code and text may start with a dash: %v", err)
	}
}

// ddFake is a Datadog with n spans and n logs a second apart, two to a page.
// It pages with a cursor, as Datadog does.
type ddFake struct {
	mu         sync.Mutex
	n          int
	start      time.Time
	logStatus  int
	badCursor  bool
	got        map[string]int // id -> times delivered to the engine
	engineDown bool
}

func (f *ddFake) datadog(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	logs := strings.Contains(r.URL.Path, "logs")
	if logs && f.logStatus != 0 {
		http.Error(w, "no", f.logStatus)
		return
	}
	type attrs struct {
		Filter struct{ From, To time.Time }
		Page   struct {
			Limit  int
			Cursor string
		}
	}
	var q struct {
		attrs
		Data struct{ Attributes attrs }
	}
	_ = json.NewDecoder(r.Body).Decode(&q)
	a := q.attrs
	if !logs {
		a = q.Data.Attributes
	}
	from := 0
	if a.Page.Cursor != "" {
		if f.badCursor {
			f.badCursor = false
			http.Error(w, "invalid cursor", http.StatusBadRequest)
			return
		}
		fmt.Sscan(a.Page.Cursor, &from)
	}
	var data []any
	after := ""
	for i := from; i < f.n; i++ {
		at := f.start.Add(time.Duration(i) * time.Second)
		if at.Before(a.Filter.From) || at.After(a.Filter.To) {
			continue
		}
		if len(data) == min(2, a.Page.Limit) {
			after = fmt.Sprint(i)
			break
		}
		ts := at.Format(time.RFC3339Nano)
		data = append(data, map[string]any{"id": fmt.Sprint(i), "attributes": map[string]any{"service": "s", "trace_id": fmt.Sprint(i + 1), "span_id": fmt.Sprint(i + 1),
			"start_timestamp": ts, "timestamp": ts, "message": fmt.Sprintf("log-%d", i)}})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "meta": map[string]any{"page": map[string]any{"after": after}}})
}

func (f *ddFake) engine(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.engineDown {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	b, _ := io.ReadAll(r.Body)
	for i := 0; i < f.n; i++ {
		f.got[fmt.Sprintf("span-%d", i)] += strings.Count(string(b), fmt.Sprintf(`"spanId":"%016x"`, i+1))
		f.got[fmt.Sprintf("log-%d", i)] += strings.Count(string(b), fmt.Sprintf(`"log-%d"`, i))
	}
}

func ddReader(t *testing.T, f *ddFake, perPoll int) *datadogReader {
	f.start, f.got = time.Now().Add(-10*time.Minute).Truncate(time.Second), map[string]int{}
	dd, eng := httptest.NewServer(http.HandlerFunc(f.datadog)), httptest.NewServer(http.HandlerFunc(f.engine))
	t.Cleanup(dd.Close)
	t.Cleanup(eng.Close)
	r := &datadogReader{client: &datadog.Client{BaseURL: dd.URL}, otlp: eng.URL, perPoll: perPoll}
	r.spans.from = time.Now().Add(-time.Hour)
	r.logs.from = r.spans.from
	return r
}

func (f *ddFake) want(t *testing.T, kind string, times int) {
	t.Helper()
	for i := 0; i < f.n; i++ {
		if got := f.got[fmt.Sprintf("%s-%d", kind, i)]; got != times {
			t.Errorf("%s %d reached the engine %d times, want %d", kind, i, got, times)
		}
	}
}

func TestDatadogReaderSkipsNothingWhenThereIsMoreThanAPollReads(t *testing.T) {
	f := &ddFake{n: 11}
	r := ddReader(t, f, 5)
	ctx := context.Background()
	r.poll(ctx)
	if s := r.status(); !strings.Contains(s, "Behind on spans") || !strings.Contains(s, "Behind on logs") {
		t.Errorf("the status hides that there is more to read: %s", s)
	}
	for i := 0; i < 4; i++ {
		r.poll(ctx)
	}
	f.want(t, "span", 1)
	f.want(t, "log", 1)
	if s := r.status(); strings.Contains(s, "Behind") || !strings.Contains(s, "11 spans and 11 logs") {
		t.Errorf("status after catching up: %s", s)
	}
}

func TestDatadogReaderKeepsSpansAndLogsApart(t *testing.T) {
	f := &ddFake{n: 3, logStatus: http.StatusTooManyRequests}
	r := ddReader(t, f, 100)
	ctx := context.Background()
	r.poll(ctx)
	r.poll(ctx)
	f.want(t, "span", 1)
	if s := r.status(); !strings.Contains(s, "3 spans and 0 logs") || !strings.Contains(s, "problem with logs") {
		t.Errorf("status = %s", s)
	}
	f.logStatus = 0
	r.poll(ctx)
	f.want(t, "span", 1)
	f.want(t, "log", 1)
}

func TestDatadogReaderReadsAgainWhatTheEngineDidNotTake(t *testing.T) {
	f := &ddFake{n: 7, engineDown: true}
	r := ddReader(t, f, 5)
	ctx := context.Background()
	r.poll(ctx)
	f.engineDown = false
	r.poll(ctx)
	r.poll(ctx)
	f.want(t, "span", 1)
	f.want(t, "log", 1)
}

func TestDatadogReaderRecoversFromAnExpiredCursor(t *testing.T) {
	f := &ddFake{n: 7, logStatus: http.StatusTooManyRequests}
	r := ddReader(t, f, 4)
	ctx := context.Background()
	r.poll(ctx)
	f.badCursor = true
	for i := 0; i < 3; i++ {
		r.poll(ctx)
	}
	for i := 0; i < f.n; i++ { // the newest one read is read again; the engine drops repeated spans
		if got := f.got[fmt.Sprintf("span-%d", i)]; got < 1 || got > 2 {
			t.Errorf("span %d reached the engine %d times", i, got)
		}
	}
}

// A web page on another site cannot drive the HTTP server, even with a key
// the engine accepts: the Origin is checked before anything else.
func TestHTTPRefusesOtherSites(t *testing.T) {
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/me" && r.Header.Get("Authorization") == "Bearer k" {
			io.WriteString(w, `{"key_scope":"read"}`)
			return
		}
		http.Error(w, "unexpected", http.StatusTeapot)
	}))
	defer engine.Close()
	h := mcpHTTPHandler(mcp.New("t", "1", ""), &mcpEnv{base: engine.URL, http: true})
	call := func(origin string) int {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7777/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		r.Header.Set("Authorization", "Bearer k")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	for _, origin := range []string{"https://evil.example", "null", "http://127.0.0.1:1", "http://127.0.0.1:7777.evil.example"} {
		if code := call(origin); code != http.StatusForbidden {
			t.Errorf("Origin %s: %d, want 403", origin, code)
		}
	}
	// Assistants and scripts send no Origin; a page on the same host may.
	for _, origin := range []string{"", "http://127.0.0.1:7777"} {
		if code := call(origin); code != http.StatusOK {
			t.Errorf("Origin %q: %d, want 200", origin, code)
		}
	}
}
