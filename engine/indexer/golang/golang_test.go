// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package golang

import "testing"

func index(t *testing.T, src string) (facts map[string]any, sites []map[string]any) {
	t.Helper()
	ix := New()
	defer ix.Close()
	f, err := ix.Index("shop/http.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if f.ParseErrors != 0 {
		t.Fatalf("parse errors: %d", f.ParseErrors)
	}
	for _, s := range f.Sites {
		m := map[string]any{}
		for k, v := range s.Facts {
			m[k] = v
		}
		// Set last: a call site carries its own int64 "line" fact, which must
		// not shadow the site's line for the lookups below.
		m["kind"], m["line"], m["symbol"] = s.Kind, s.Line, s.Symbol
		sites = append(sites, m)
	}
	return f.Facts, sites
}

func find(sites []map[string]any, kind string, line int) map[string]any {
	for _, s := range sites {
		if s["kind"] == kind && s["line"] == line {
			return s
		}
	}
	return nil
}

func TestResolvesImportedCall(t *testing.T) {
	_, sites := index(t, `package shop

import "net/http"

func fetch(url string) { http.Get(url) }
`)
	s := find(sites, "call", 5)
	if s == nil {
		t.Fatal("no call site on line 5")
	}
	if got := s["callee"]; got != "net/http.Get" {
		t.Errorf("callee = %v, want net/http.Get", got)
	}
	if s["resolved"] != true {
		t.Error("want resolved")
	}
}

func TestResolvesAliasedImport(t *testing.T) {
	_, sites := index(t, `package shop

import nh "net/http"

func fetch(url string) { nh.Get(url) }
`)
	if got := find(sites, "call", 5)["callee"]; got != "net/http.Get" {
		t.Errorf("callee = %v, want net/http.Get", got)
	}
}

func TestResolvesMethodOnConstructedValue(t *testing.T) {
	_, sites := index(t, `package shop

import (
	"net/http"
	"time"
)

func fetch(url string) {
	c := &http.Client{Timeout: time.Second}
	c.Get(url)
}
`)
	if got := find(sites, "call", 10)["callee"]; got != "net/http.Client.Get" {
		t.Errorf("callee = %v, want net/http.Client.Get", got)
	}
}

func TestCompositeLiteralReportsFields(t *testing.T) {
	_, sites := index(t, `package shop

import (
	"net/http"
	"time"
)

func mk() *http.Client { return &http.Client{Timeout: 5 * time.Second} }
`)
	s := find(sites, "call", 8)
	if s == nil || s["is_new"] != true {
		t.Fatalf("want a construction site, got %v", s)
	}
	kw, _ := s["kwargs"].([]any)
	if len(kw) != 1 || kw[0] != "Timeout" {
		t.Errorf("kwargs = %v, want [Timeout]", kw)
	}
}

func TestErrCheckIsAnExceptSite(t *testing.T) {
	_, sites := index(t, `package shop

import "net/http"

func fetch(url string) error {
	_, err := http.Get(url)
	if err != nil {
		return err
	}
	return nil
}
`)
	s := find(sites, "except", 7)
	if s == nil {
		t.Fatal("no except site for if err != nil")
	}
	if s["broad"] != true {
		t.Error("a Go error check cannot select a type; want broad")
	}
	if s["raises"] != true {
		t.Error("returning err hands the error onward; want raises")
	}
}

func TestSwallowedErrorWithTodo(t *testing.T) {
	_, sites := index(t, `package shop

import "net/http"

func fetch(url string) {
	_, err := http.Get(url)
	if err != nil {
		// TODO: handle later
	}
}
`)
	s := find(sites, "except", 7)
	if s["raises"] != false || s["returns"] != false {
		t.Error("want a swallowed error")
	}
	if s["only_pass"] != true {
		t.Error("want only_pass for a comment-only block")
	}
	cs, _ := s["comments"].([]any)
	if len(cs) != 1 {
		t.Fatalf("comments = %v", cs)
	}
}

func TestDefersRecorded(t *testing.T) {
	_, sites := index(t, `package shop

import "os"

func read(p string) {
	f, _ := os.Open(p)
	defer f.Close()
}
`)
	fn := find(sites, "function", 5)
	d, _ := fn["defers"].([]any)
	if len(d) != 1 {
		t.Fatalf("defers = %v, want one entry", d)
	}
}

func TestInfiniteLoopAndSQL(t *testing.T) {
	facts, sites := index(t, `package shop

import "database/sql"

func poll(db *sql.DB) {
	for {
		db.Query("SELECT id, name FROM orders WHERE id = $1")
	}
}
`)
	l := find(sites, "loop", 6)
	if l == nil || l["infinite"] != true {
		t.Fatalf("want an infinite loop site, got %v", l)
	}
	if find(sites, "sql", 7) == nil {
		t.Error("want a SQL site")
	}
	if facts["language"] != "go" {
		t.Errorf("language = %v", facts["language"])
	}
}

func TestTestPathDetected(t *testing.T) {
	ix := New()
	defer ix.Close()
	f, err := ix.Index("shop/http_test.go", []byte("package shop\n"))
	if err != nil {
		t.Fatal(err)
	}
	if f.Facts["is_test"] != true {
		t.Error("_test.go must be a test path")
	}
}

func TestLiteralValuesAndRegex(t *testing.T) {
	_, sites := index(t, "package shop\n\nimport (\n\t\"net/http\"\n\t\"regexp\"\n\t\"time\"\n)\n\nvar re = regexp.MustCompile(`^(a+)+$`)\n\nfunc f() {\n\tc := &http.Client{Timeout: 30}\n\t_ = c\n\ttime.Sleep(5)\n\tg(\"x\", 0x10, -2, true)\n}\n")
	var regex, client, g map[string]any
	for _, s := range sites {
		switch {
		case s["kind"] == "regex":
			regex = s
		case s["kind"] == "call" && s["callee"] == "net/http.Client":
			client = s
		case s["kind"] == "call" && s["callee"] == "g":
			g = s
		}
	}
	if regex == nil || regex["pattern"] != "^(a+)+$" || regex["engine"] != "linear" {
		t.Errorf("regex = %v", regex)
	}
	if client == nil || client["kwarg_values"].(map[string]any)["Timeout"] != int64(30) {
		t.Errorf("client = %v", client)
	}
	av := g["arg_values"].(map[string]any)
	if av["0"] != "x" || av["1"] != int64(16) || av["2"] != int64(-2) || av["3"] != true {
		t.Errorf("arg_values = %v", av)
	}
}

func TestAgentConstructs(t *testing.T) {
	facts, sites := index(t, "package shop\n\nimport (\n\t\"context\"\n\n\topenai \"github.com/sashabaranov/go-openai\"\n)\n\nfunc f(cl *openai.Client) {\n\tfor {\n\t\tcl.CreateChatCompletion(context.Background(), openai.ChatCompletionRequest{Model: \"gpt-4o\", MaxTokens: 10})\n\t}\n}\n")
	var m map[string]any
	for _, s := range sites {
		if s["kind"] == "model_call" {
			m = s
		}
	}
	if m == nil || m["provider"] != "openai" || m["operation"] != "chat" || m["in_agent_loop"] != true || m["loop_infinite"] != true {
		t.Fatalf("model call = %v", m)
	}
	if facts["agent_loops"] != int64(1) {
		t.Errorf("agent_loops = %v", facts["agent_loops"])
	}
}

func TestParityFacts(t *testing.T) {
	facts, sites := index(t, `package s

import (
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"

	"go.opentelemetry.io/otel"
)

var _ = otel.Tracer

func handle(w http.ResponseWriter, r *http.Request) {
	u, ok := cache[r.URL.Path]
	if !ok {
		log.Printf("cache miss %s", r.URL.Path)
	}
	p := find(u)
	if p == nil {
		slog.Error("not found", "id", u)
		return
	}
	w.Write(nil)
}

func health(w2 http.ResponseWriter) {}

func reg() {
	http.HandleFunc("/orders", orders)
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	http.ListenAndServe(":8080", nil)
}

func orders(a, b int) { lookup() }
`)
	for k, want := range map[string]any{"framework": "net/http", "has_tracing": true, "listens": true, "route_count": int64(3)} {
		if facts[k] != want {
			t.Errorf("%s = %v, want %v", k, facts[k], want)
		}
	}
	var logs, missing int
	for _, s := range sites {
		switch s["kind"] {
		case "log":
			logs++
			if s["in_route"] != true || s["function"] != "handle" {
				t.Errorf("log context = %v", s)
			}
		case "if_none":
			missing++
		case "function":
			if s["name"] == "orders" {
				if r, _ := s["route"].(map[string]any); r == nil || r["path"] != "/orders" {
					t.Errorf("orders route = %v", s["route"])
				}
			}
		}
	}
	if logs != 2 || missing != 2 {
		t.Errorf("logs=%d if_none=%d", logs, missing)
	}
	nilCheck := find(sites, "if_none", 21)
	if src, _ := nilCheck["source"].(map[string]any); src == nil || src["callee"] != "find" || nilCheck["check"] != "nil" {
		t.Errorf("nil check = %v", nilCheck)
	}
}

func TestVariableValues(t *testing.T) {
	_, sites := index(t, `package a

import (
	"net/http"
	"time"
)

const maxRetries = 3
const (
	a = iota
	b
)

var timeoutSecs = 30

func f(limit int) {
	n := 7
	i := 0
	i++
	c := &http.Client{Timeout: timeoutSecs}
	_ = c
	g(n, i, maxRetries, limit, timeoutSecs)
	for k := range m {
		g(k)
	}
	time.Sleep(time.Duration(n))
}

func h(maxRetries int) { g(maxRetries) }
`)
	c := find(sites, "call", 20)
	if c["kwarg_values"].(map[string]any)["Timeout"] != nil {
		t.Errorf("package var resolved: %v", c["kwarg_values"])
	}
	g := find(sites, "call", 22)
	av := g["arg_values"].(map[string]any)
	if av["0"] != int64(7) || av["2"] != int64(3) || len(av) != 2 {
		t.Errorf("g = %v", av)
	}
	if h := find(sites, "call", 29); len(h["arg_values"].(map[string]any)) != 0 {
		t.Errorf("shadowing parameter resolved: %v", h["arg_values"])
	}
}

func TestExitPaths(t *testing.T) {
	_, sites := index(t, `package c

import (
	"net/http"
	"os"
	"sync"
)

var mu sync.Mutex

func leak(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	if p == "" {
		return nil, nil
	}
	f.Close()
	return nil, nil
}

func safe(u string) error {
	resp, err := http.Get(u)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}

func locked() int {
	mu.Lock()
	if x {
		return 1
	}
	mu.Unlock()
	return 0
}
`)
	res := map[int]map[string]any{}
	for _, s := range sites {
		if r, ok := s["resource"].(map[string]any); ok {
			res[s["line"].(int)] = r
		}
	}
	// The err-check return after os.Open does not count: nothing was opened.
	if len(res) != 3 || res[12]["exits_before_release"] != int64(1) || res[12]["released_on_all_paths"] != false ||
		res[24]["release_via"] != "defer" || res[24]["released_on_all_paths"] != true ||
		res[33]["handle"] != "mu" || res[33]["released_on_all_paths"] != false {
		t.Fatalf("resources = %v", res)
	}
}

func TestSharedStateAndSpawns(t *testing.T) {
	facts, sites := index(t, `package b

import (
	"net/http"
	"sync"
)

var cache = map[string]int{}
var items []string
var hits int
var mu sync.Mutex

func handle(w http.ResponseWriter, r *http.Request) {
	hits++
	cache[r.URL.Path] = 1
	mu.Lock()
	items = append(items, "x")
	mu.Unlock()
	mu.Lock()
	defer mu.Unlock()
	delete(cache, "y")
}

func fan(xs []string) {
	var wg sync.WaitGroup
	for _, x := range xs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cache[x] = 2
		}()
	}
	for i := 0; i < 3; i++ {
		go worker(i)
	}
	wg.Wait()
}
`)
	if st := facts["shared_state"].([]any); len(st) != 3 || facts["spawns_goroutines"] != int64(2) {
		t.Fatalf("facts = %v %v", st, facts["spawns_goroutines"])
	}
	writes := map[int]map[string]any{}
	var spawns []map[string]any
	for _, s := range sites {
		switch s["kind"] {
		case "shared_write":
			writes[s["line"].(int)] = s
		case "spawn":
			spawns = append(spawns, s)
		}
	}
	for l, lock := range map[int]bool{14: false, 15: false, 17: true, 21: true, 30: false} {
		if writes[l] == nil || writes[l]["under_lock"] != lock {
			t.Errorf("line %d = %v, want under_lock %v", l, writes[l], lock)
		}
	}
	if writes[30]["in_goroutine"] != true || writes[15]["in_route"] != true {
		t.Errorf("context: %v %v", writes[30], writes[15])
	}
	if len(spawns) != 2 || spawns[0]["captures_loop_var"] != true || spawns[0]["fn_has_waitgroup"] != true ||
		spawns[1]["func_literal"] != false || spawns[1]["callee"] != "worker" || spawns[1]["captures_loop_var"] != false {
		t.Errorf("spawns = %v", spawns)
	}
	// Loops have their real header now: neither loop is infinite.
	for _, s := range sites {
		if s["kind"] == "loop" && s["infinite"] != false {
			t.Errorf("loop at %v reported infinite", s["line"])
		}
	}
}

func TestErrorHandlersUseTheTestedVariable(t *testing.T) {
	_, sites := index(t, `package shop

func run(a, b func() error) error {
	if err := a(); err == nil {
		return nil
	}
	if runErr := b(); runErr != nil {
		return runErr
	}
	return nil
}
`)
	if s := find(sites, "except", 4); s != nil {
		t.Error("`err == nil` guards success; it must not be an error handler")
	}
	s := find(sites, "except", 7)
	if s == nil {
		t.Fatal("`runErr != nil` must be an error handler")
	}
	if s["alias"] != "runErr" || s["uses_alias"] != true || s["raises"] != true {
		t.Errorf("handler facts = alias %v uses_alias %v raises %v, want runErr true true", s["alias"], s["uses_alias"], s["raises"])
	}
}

func TestGoPackageName(t *testing.T) {
	cases := map[string]string{
		"net/http": "http", "github.com/redis/go-redis/v9": "redis", "github.com/cenkalti/backoff/v4": "backoff",
		"gopkg.in/yaml.v3": "yaml", "github.com/go-redis/redis/v8": "redis", "github.com/avast/retry-go/v4": "retry",
		"fmt": "fmt", "github.com/jackc/pgx/v5/pgxpool": "pgxpool",
	}
	for p, want := range cases {
		if got := goPackageName(p); got != want {
			t.Errorf("goPackageName(%q) = %q, want %q", p, got, want)
		}
	}
}

// may_continue: an error check that continues its loop on some path (one
// kind of error is retried), not only as its own statement.
func TestErrCheckMayContinue(t *testing.T) {
	_, sites := index(t, `package shop

func save(rows []string) error {
	for i := 0; i < 3; i++ {
		err := put(rows)
		if err != nil {
			if isTransient(err) {
				continue
			}
			return err
		}
		return nil
	}
	for _, r := range rows {
		err := put([]string{r})
		if err != nil {
			for j := 0; j < 2; j++ {
				continue
			}
			return err
		}
	}
	return nil
}
`)
	if s := find(sites, "except", 6); s == nil || s["may_continue"] != true || s["continues"] != false {
		t.Errorf("nested continue: %v", s)
	}
	if s := find(sites, "except", 16); s == nil || s["may_continue"] != false {
		t.Errorf("continue of an inner loop: %v", s)
	}
}
