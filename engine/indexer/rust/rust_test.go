// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package rust

import "testing"

func index(t *testing.T, src string) (map[string]any, []map[string]any) {
	t.Helper()
	ix := New()
	defer ix.Close()
	f, err := ix.Index("shop/http.rs", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if f.ParseErrors != 0 {
		t.Fatalf("parse errors: %d", f.ParseErrors)
	}
	var sites []map[string]any
	for _, s := range f.Sites {
		m := map[string]any{}
		for k, v := range s.Facts {
			m[k] = v
		}
		// Set last: a call site carries its own int64 "line" fact.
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

func has(list any, want string) bool {
	as, _ := list.([]any)
	for _, v := range as {
		if v == want {
			return true
		}
	}
	return false
}

func TestResolvesUsePath(t *testing.T) {
	facts, sites := index(t, `use reqwest::get;

async fn quote() { get("https://x").await; }
`)
	s := find(sites, "call", 3)
	if s == nil || s["callee"] != "reqwest::get" {
		t.Fatalf("callee = %v, want reqwest::get", s["callee"])
	}
	if s["awaited"] != true {
		t.Error("want awaited")
	}
	if !has(facts["imports"], "reqwest::get") {
		t.Errorf("imports = %v", facts["imports"])
	}
}

func TestResolvesGroupedAndAliasedUse(t *testing.T) {
	_, sites := index(t, `use std::time::{Duration, Instant};
use reqwest::Client as HttpClient;

fn mk() { let _d = Duration::from_secs(1); HttpClient::new(); }
`)
	if s := find(sites, "call", 4); s == nil || s["callee"] != "std::time::Duration::from_secs" {
		t.Errorf("grouped use: callee = %v", s["callee"])
	}
	var found bool
	for _, s := range sites {
		if s["callee"] == "reqwest::Client::new" {
			found = true
		}
	}
	if !found {
		t.Error("aliased use did not resolve to reqwest::Client::new")
	}
}

func TestResolvesMethodOnBoundValue(t *testing.T) {
	_, sites := index(t, `use reqwest::Client;

async fn charge() {
    let c = Client::new();
    c.post("https://x").send().await;
}
`)
	var callees []string
	for _, s := range sites {
		if s["kind"] == "call" {
			callees = append(callees, s["callee"].(string))
		}
	}
	var ok bool
	for _, c := range callees {
		if c == "reqwest::Client::post" {
			ok = true
		}
	}
	if !ok {
		t.Errorf("want reqwest::Client::post among %v", callees)
	}
}

func TestResolvesTypedParameter(t *testing.T) {
	_, sites := index(t, `use reqwest::Client;

async fn charge(c: &Client) { c.get("https://x").send().await; }
`)
	var ok bool
	for _, s := range sites {
		if s["callee"] == "reqwest::Client::get" {
			ok = true
		}
	}
	if !ok {
		t.Error("a &Client parameter must resolve its methods")
	}
}

func TestBuilderChainRecorded(t *testing.T) {
	_, sites := index(t, `use reqwest::Client;
use std::time::Duration;

fn mk() -> Client { Client::builder().timeout(Duration::from_secs(5)).build().unwrap() }
`)
	var seen bool
	for _, s := range sites {
		if s["kind"] != "call" {
			continue
		}
		if has(s["chain"], "timeout") && has(s["chain"], "builder") {
			seen = true
		}
	}
	if !seen {
		t.Error("the builder chain must list timeout and builder")
	}
}

func TestErrMatchArmIsExceptSite(t *testing.T) {
	_, sites := index(t, `fn h(r: Result<u8, String>) -> Result<(), String> {
    match r {
        Ok(_v) => Ok(()),
        Err(e) => return Err(e),
    }
}
`)
	s := find(sites, "except", 4)
	if s == nil {
		t.Fatal("no except site for the Err arm")
	}
	if s["alias"] != "e" || s["uses_alias"] != true {
		t.Errorf("alias = %v uses_alias = %v", s["alias"], s["uses_alias"])
	}
	if s["raises"] != true {
		t.Error("return Err(e) hands the error onward; want raises")
	}
	if s["broad"] != true {
		t.Error("Err(e) names no type; want broad")
	}
}

func TestIfLetErrSwallowedWithTodo(t *testing.T) {
	_, sites := index(t, `fn h(r: Result<u8, String>) {
    if let Err(_e) = r {
        // TODO: report this
    }
}
`)
	s := find(sites, "except", 2)
	if s == nil {
		t.Fatal("no except site for if let Err")
	}
	if s["raises"] != false || s["only_pass"] != true {
		t.Errorf("want a swallowed error: raises=%v only_pass=%v", s["raises"], s["only_pass"])
	}
	cs, _ := s["comments"].([]any)
	if len(cs) != 1 {
		t.Fatalf("comments = %v", cs)
	}
}

func TestTypedErrPatternIsNotBroad(t *testing.T) {
	_, sites := index(t, `fn h(r: Result<u8, std::io::Error>) {
    match r {
        Ok(_v) => {}
        Err(std::io::ErrorKind::NotFound) => {}
    }
}
`)
	s := find(sites, "except", 4)
	if s == nil {
		t.Fatal("no except site")
	}
	if s["broad"] != false {
		t.Error("a pattern naming a type must not be broad")
	}
}

func TestLoopAndMacroAndSQL(t *testing.T) {
	_, sites := index(t, `fn poll() {
    loop {
        log::warn!("retrying");
        let _q = "SELECT id FROM orders";
    }
}
`)
	l := find(sites, "loop", 2)
	if l == nil || l["infinite"] != true {
		t.Fatalf("want infinite loop, got %v", l)
	}
	var macro bool
	for _, s := range sites {
		if s["kind"] == "call" && s["is_macro"] == true {
			macro = true
		}
	}
	if !macro {
		t.Error("want a macro call site")
	}
	if find(sites, "sql", 4) == nil {
		t.Error("want a SQL site")
	}
}

func TestUnwrapIsNamedCall(t *testing.T) {
	_, sites := index(t, `fn boom(v: Option<u32>) -> u32 { v.unwrap() }
`)
	var ok bool
	for _, s := range sites {
		if s["kind"] == "call" && s["name"] == "unwrap" {
			ok = true
		}
	}
	if !ok {
		t.Error("want a call site named unwrap")
	}
}

func TestAsyncAndMethodQualname(t *testing.T) {
	_, sites := index(t, `use reqwest::Client;

struct Svc { c: Client }

impl Svc {
    async fn run(&self) { self.c.get("u").send().await; }
}
`)
	fn := find(sites, "function", 6)
	if fn == nil {
		t.Fatal("no function site")
	}
	if fn["async"] != true || fn["is_method"] != true {
		t.Errorf("async=%v is_method=%v", fn["async"], fn["is_method"])
	}
	if fn["qualname"] != "Svc::run" {
		t.Errorf("qualname = %v, want Svc::run", fn["qualname"])
	}
}

func TestTestAttributeMarksTestFile(t *testing.T) {
	facts, _ := index(t, `#[cfg(test)]
mod tests {
    #[test]
    fn works() {}
}
`)
	if facts["is_test"] != true {
		t.Error("a #[cfg(test)] file must be a test path")
	}
}

func TestLiteralValuesAndRegex(t *testing.T) {
	_, sites := index(t, "use fancy_regex::Regex as FR;\nuse regex::Regex;\nfn f() {\n    let r = Regex::new(r\"^(a+)+$\").unwrap();\n    let s = FR::new(\"(\\\\w+)*x\").unwrap();\n    let d = std::time::Duration::from_secs(30u64);\n    foo(-3, 2.5, true, \"hi\\n\");\n}\n")
	var regexes []map[string]any
	var foo, secs map[string]any
	for _, s := range sites {
		switch {
		case s["kind"] == "regex":
			regexes = append(regexes, s)
		case s["kind"] == "call" && s["callee"] == "foo":
			foo = s
		case s["kind"] == "call" && s["callee"] == "std::time::Duration::from_secs":
			secs = s
		}
	}
	if len(regexes) != 2 || regexes[0]["engine"] != "linear" || regexes[1]["engine"] != "backtracking" || regexes[1]["pattern"] != `(\w+)*x` {
		t.Fatalf("regexes = %v", regexes)
	}
	if secs["arg_values"].(map[string]any)["0"] != int64(30) {
		t.Errorf("from_secs = %v", secs["arg_values"])
	}
	av := foo["arg_values"].(map[string]any)
	if av["0"] != int64(-3) || av["1"] != 2.5 || av["2"] != true || av["3"] != "hi\n" {
		t.Errorf("arg_values = %v", av)
	}
}

func TestAgentConstructs(t *testing.T) {
	_, sites := index(t, "use async_openai::Client;\nasync fn f(c: Client) {\n    loop {\n        let r = c.chat().create(req).await;\n    }\n}\n")
	var m map[string]any
	for _, s := range sites {
		if s["kind"] == "model_call" {
			m = s
		}
	}
	if m == nil || m["provider"] != "openai" || m["operation"] != "chat" || m["in_agent_loop"] != true || m["loop_infinite"] != true {
		t.Fatalf("model call = %v", m)
	}
}

func TestParityFacts(t *testing.T) {
	facts, sites := index(t, `use axum::{routing::get, Router};
use tracing::{info, error};
use actix_web::get as aget;

async fn list(db: Db) -> String {
    let user = db.find_user(1).await;
    if user.is_none() {
        error!(id = 1, "user {} missing", 1);
    }
    let Some(p) = cache.get("k") else { return String::new(); };
    tracing::warn!("done");
    String::new()
}

#[get("/health")]
async fn health() -> &'static str { "ok" }

#[tokio::main]
async fn main() {
    let app = Router::new().route("/orders", get(list));
    let l = tokio::net::TcpListener::bind("0.0.0.0:3000").await.unwrap();
    axum::serve(l, app).with_graceful_shutdown(shutdown()).await.unwrap();
}
async fn shutdown() { tokio::signal::ctrl_c().await.unwrap(); }
`)
	for k, want := range map[string]any{"framework": "axum", "has_shutdown_handler": true, "listens": true, "route_count": int64(2)} {
		if facts[k] != want {
			t.Errorf("%s = %v, want %v", k, facts[k], want)
		}
	}
	var logs []map[string]any
	var nones []map[string]any
	for _, s := range sites {
		switch s["kind"] {
		case "log":
			logs = append(logs, s)
		case "if_none":
			nones = append(nones, s)
		case "call":
			if s["name"] == "find_user" && (s["in_route"] != true || s["function"] != "list" || s["in_async"] != true) {
				t.Errorf("call context = %v", s)
			}
		}
	}
	if len(logs) != 2 || logs[0]["template"] != "user {} missing" || logs[0]["level"] != "error" || logs[1]["level"] != "warning" {
		t.Errorf("logs = %v", logs)
	}
	if len(nones) != 2 || nones[0]["check"] != "is_none" || nones[1]["check"] != "let_else" {
		t.Fatalf("if_none = %v", nones)
	}
	if src, _ := nones[0]["source"].(map[string]any); src["name"] != "find_user" || src["awaited"] != true {
		t.Errorf("source = %v", src)
	}
}

func TestVariableValues(t *testing.T) {
	_, sites := index(t, `const TIMEOUT_SECS: u64 = 30;
static mut COUNT: u32 = 0;
fn f(limit: u32) {
    let n = 7;
    let mut i = 0;
    i += 1;
    let x = 1;
    let x = 2;
    let d = std::time::Duration::from_secs(TIMEOUT_SECS);
    g(n, i, x, limit, COUNT);
}
fn h(TIMEOUT_SECS: u64) { g(TIMEOUT_SECS); }
`)
	byLine := map[int]map[string]any{}
	for _, s := range sites {
		if s["kind"] == "call" {
			byLine[s["line"].(int)] = s
		}
	}
	if av := byLine[9]["arg_values"].(map[string]any); av["0"] != int64(30) {
		t.Errorf("const = %v", av)
	}
	if av := byLine[10]["arg_values"].(map[string]any); len(av) != 1 || av["0"] != int64(7) {
		t.Errorf("g = %v (mut, shadowed, parameter and static mut stay unknown)", av)
	}
	if av := byLine[12]["arg_values"].(map[string]any); len(av) != 0 {
		t.Errorf("shadowing parameter resolved: %v", av)
	}
}

func TestExitPathsDrop(t *testing.T) {
	_, sites := index(t, "use std::sync::Mutex;\nfn f(m: &Mutex<u32>) -> u32 {\n    let g = m.lock().unwrap();\n    if *g == 0 {\n        return 0;\n    }\n    *g\n}\n")
	for _, s := range sites {
		if r, ok := s["resource"].(map[string]any); ok {
			if r["release_via"] != "drop" || r["released_on_all_paths"] != true {
				t.Fatalf("resource = %v", r)
			}
			return
		}
	}
	t.Fatal("lock() not recorded as an acquisition")
}

func TestSharedStaticMut(t *testing.T) {
	facts, sites := index(t, `static mut COUNTER: u64 = 0;
static mut NAMES: Vec<String> = Vec::new();
static SAFE: std::sync::Mutex<u32> = std::sync::Mutex::new(0);
fn bump() {
    unsafe {
        COUNTER += 1;
        NAMES.push("x".into());
    }
}
`)
	if st := facts["shared_state"].([]any); len(st) != 2 {
		t.Fatalf("shared_state = %v (a Mutex static is not reported)", st)
	}
	n := 0
	for _, s := range sites {
		if s["kind"] == "shared_write" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("writes = %d", n)
	}
}
