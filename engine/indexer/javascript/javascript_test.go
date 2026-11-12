package javascript

import (
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/indexer"
)

// index parses src as one file and returns its sites.
func index(t *testing.T, name, src string) indexer.File {
	t.Helper()
	lang := LangJS
	for _, ext := range []string{".ts", ".tsx", ".mts", ".cts"} {
		if len(name) > len(ext) && name[len(name)-len(ext):] == ext {
			lang = LangTS
		}
	}
	ix := New(lang)
	defer ix.Close()
	f, err := ix.Index(name, []byte(src))
	if err != nil {
		t.Fatalf("Index(%s): %v", name, err)
	}
	if f.ParseErrors != 0 {
		t.Fatalf("Index(%s): %d parse errors", name, f.ParseErrors)
	}
	return f
}

// sites returns every site of a kind.
func sites(f indexer.File, kind string) []indexer.Site {
	var out []indexer.Site
	for _, s := range f.Sites {
		if s.Kind == kind {
			out = append(out, s)
		}
	}
	return out
}

// callAt returns the call site on a line.
func callAt(t *testing.T, f indexer.File, line int) indexer.Site {
	t.Helper()
	for _, s := range sites(f, indexer.SiteCall) {
		if s.Line == line {
			return s
		}
	}
	t.Fatalf("no call site on line %d", line)
	return indexer.Site{}
}

func str(s indexer.Site, k string) string   { v, _ := s.Facts[k].(string); return v }
func boolean(s indexer.Site, k string) bool { v, _ := s.Facts[k].(bool); return v }

func has(l []any, want string) bool {
	for _, v := range l {
		if s, _ := v.(string); s == want {
			return true
		}
	}
	return false
}

func list(s indexer.Site, k string) []any { v, _ := s.Facts[k].([]any); return v }

func TestResolvesImports(t *testing.T) {
	f := index(t, "a.js", `
import axios from "axios";
import { get } from "got";
import * as https from "https";
const redis = require("ioredis");
const { createClient } = require("redis");

async function run(url) {
  await axios.post(url);
  await get(url);
  await https.request(url);
  await redis.set("k", "v");
  await createClient();
}
`)
	for _, tc := range []struct {
		line int
		want string
	}{
		{9, "axios.post"},
		{10, "got.get"},
		{11, "https.request"},
		{12, "ioredis.set"},
		{13, "redis.createClient"},
	} {
		if got := str(callAt(t, f, tc.line), "callee"); got != tc.want {
			t.Errorf("line %d callee = %q, want %q", tc.line, got, tc.want)
		}
		if !boolean(callAt(t, f, tc.line), "resolved") {
			t.Errorf("line %d: want resolved", tc.line)
		}
	}
	imports, _ := f.Facts["imports"].([]any)
	for _, want := range []string{"axios", "got", "https", "ioredis", "redis"} {
		if !has(imports, want) {
			t.Errorf("imports %v missing %q", imports, want)
		}
	}
}

// The options object stands in for Python's keyword arguments, so one check
// condition can read site.kwargs in either language.
func TestOptionsObjectBecomesKwargs(t *testing.T) {
	f := index(t, "a.js", `
import axios from "axios";
async function run(url, body) {
  await fetch(url, { method: "POST", signal: AbortSignal.timeout(100) });
  await axios.post(url, body, { timeout: 2000 });
  await axios.get(url);
  await axios.get(url, { ...defaults });
}
`)
	fetchCall := callAt(t, f, 4)
	if kw := list(fetchCall, "kwargs"); !has(kw, "signal") || !has(kw, "method") {
		t.Errorf("fetch kwargs = %v, want signal and method", kw)
	}
	if n, _ := fetchCall.Facts["nargs"].(int64); n != 2 {
		t.Errorf("fetch nargs = %d, want 2", n)
	}
	if kw := list(callAt(t, f, 5), "kwargs"); !has(kw, "timeout") {
		t.Errorf("axios.post kwargs = %v, want timeout", kw)
	}
	if kw := list(callAt(t, f, 6), "kwargs"); len(kw) != 0 {
		t.Errorf("axios.get kwargs = %v, want none", kw)
	}
	if !boolean(callAt(t, f, 7), "has_kwargs_splat") {
		t.Error("spread in the options object must set has_kwargs_splat")
	}
}

func TestCatchFacts(t *testing.T) {
	f := index(t, "a.js", `
import axios from "axios";
async function a(url) {
  try {
    return await axios.get(url);
  } catch (err) {
    return [];
  }
}
async function b(url) {
  try {
    await axios.get(url);
  } catch {
  }
}
async function c(url) {
  try {
    return await axios.get(url);
  } catch (err) {
    console.error("failed", err);
    throw err;
  }
}
`)
	cs := sites(f, indexer.SiteExcept)
	if len(cs) != 3 {
		t.Fatalf("got %d catch sites, want 3", len(cs))
	}
	fallback, empty, handled := cs[0], cs[1], cs[2]

	if !boolean(fallback, "broad") {
		t.Error("a JavaScript catch is always broad")
	}
	if !boolean(fallback, "returns") || boolean(fallback, "raises") {
		t.Error("fallback catch: want returns, not raises")
	}
	if kinds := list(fallback, "return_kinds"); !has(kinds, "empty_list") {
		t.Errorf("return_kinds = %v, want empty_list", kinds)
	}
	if !has(list(fallback, "try_calls"), "axios.get") {
		t.Errorf("try_calls = %v, want axios.get", list(fallback, "try_calls"))
	}

	if !boolean(empty, "only_pass") || !boolean(empty, "empty") || !boolean(empty, "bare") {
		t.Errorf("catch {} facts = %v, want only_pass, empty and bare", empty.Facts)
	}

	if !boolean(handled, "raises") || boolean(handled, "only_pass") {
		t.Error("rethrowing catch: want raises, not only_pass")
	}
	if !has(list(handled, "calls"), "console.error") {
		t.Errorf("calls = %v, want console.error", list(handled, "calls"))
	}
	if !boolean(handled, "uses_alias") {
		t.Error("want uses_alias when the body reads the bound error")
	}
}

func TestLoopFacts(t *testing.T) {
	f := index(t, "a.js", `
import axios from "axios";
async function retry(order) {
  for (let i = 0; i < 3; i++) {
    try {
      return await axios.post("/charge", order);
    } catch (err) {
      console.warn("retrying");
    }
  }
}
async function forever(q) {
  while (true) {
    await q.poll();
  }
}
`)
	ls := sites(f, indexer.SiteLoop)
	if len(ls) != 2 {
		t.Fatalf("got %d loop sites, want 2", len(ls))
	}
	counted, infinite := ls[0], ls[1]
	if !boolean(counted, "counted") || boolean(counted, "infinite") {
		t.Errorf("for loop: counted=%v infinite=%v", counted.Facts["counted"], counted.Facts["infinite"])
	}
	if !boolean(counted, "try_exits") {
		t.Error("want try_exits for a loop body wrapped in try")
	}
	if !has(list(counted, "try_calls"), "axios.post") {
		t.Errorf("try_calls = %v, want axios.post", list(counted, "try_calls"))
	}
	hs := list(counted, "handlers")
	if len(hs) != 1 {
		t.Fatalf("got %d handlers, want 1", len(hs))
	}
	h, _ := hs[0].(map[string]any)
	if raises, _ := h["raises"].(bool); raises {
		t.Error("handler must not report raises")
	}
	if !boolean(infinite, "infinite") {
		t.Error("while (true) must be infinite")
	}
}

func TestTypeScript(t *testing.T) {
	f := index(t, "a.ts", `
import axios from "axios";

interface Quote { price: number }

export async function quote(sku: string): Promise<Quote | null> {
  try {
    const { data } = await axios.get<Quote>("/q/" + sku, { timeout: 1000 });
    return data as Quote;
  } catch (err: unknown) {
    return null;
  }
}
`)
	if f.Language != LangTS {
		t.Errorf("language = %q, want %q", f.Language, LangTS)
	}
	if got := str(callAt(t, f, 8), "callee"); got != "axios.get" {
		t.Errorf("callee = %q, want axios.get", got)
	}
	cs := sites(f, indexer.SiteExcept)
	if len(cs) != 1 {
		t.Fatalf("got %d catch sites, want 1", len(cs))
	}
	if kinds := list(cs[0], "return_kinds"); !has(kinds, "none") {
		t.Errorf("return_kinds = %v, want none", kinds)
	}
}

func TestTSXParses(t *testing.T) {
	f := index(t, "a.tsx", `
export function Badge({ label }: { label: string }) {
  return <span className="badge">{label}</span>;
}
`)
	if len(sites(f, indexer.SiteFunction)) == 0 {
		t.Error("want a function site in a .tsx file")
	}
}

// Nothing may be indexed twice: a try inside a callback used to be walked by
// both visit and call.
func TestNestedTryIndexedOnce(t *testing.T) {
	f := index(t, "a.js", `
import fs from "fs";
function load(paths) {
  paths.forEach((p) => {
    try {
      fs.readFileSync(p);
    } catch (err) {
    }
  });
}
`)
	if n := len(sites(f, indexer.SiteExcept)); n != 1 {
		t.Errorf("got %d catch sites, want 1", n)
	}
	seen := map[int]int{}
	for _, s := range sites(f, indexer.SiteCall) {
		seen[s.Line]++
	}
	for line, n := range seen {
		if n > 1 {
			t.Errorf("line %d indexed %d times, want once", line, n)
		}
	}
}

func TestSQLAndLogs(t *testing.T) {
	f := index(t, "a.js", `
import pino from "pino";
const log = pino();
async function orders(db, id) {
  const rows = await db.query("SELECT * FROM orders WHERE user_id = $1", [id]);
  log.error("query returned no rows");
  console.warn("fallback in use");
  return rows;
}
`)
	sq := sites(f, indexer.SiteSQL)
	if len(sq) != 1 {
		t.Fatalf("got %d SQL sites, want 1", len(sq))
	}
	// Upper-case, as the Python indexer reports it: the vocabulary is shared.
	if v := str(sq[0], "verb"); v != "SELECT" {
		t.Errorf("verb = %q, want SELECT", v)
	}
	if !boolean(sq[0], "select_star") || !boolean(sq[0], "has_where") {
		t.Errorf("SQL facts = %v", sq[0].Facts)
	}
	logs := sites(f, indexer.SiteLog)
	if len(logs) != 2 {
		t.Fatalf("got %d log sites, want 2", len(logs))
	}
	if lvl := str(logs[0], "level"); lvl != "error" {
		t.Errorf("level = %q, want error", lvl)
	}
	if lvl := str(logs[1], "level"); lvl != "warning" {
		t.Errorf("console.warn level = %q, want warning", lvl)
	}
}

func TestExtensionsRegistered(t *testing.T) {
	for ext, want := range map[string]string{
		".js": LangJS, ".jsx": LangJS, ".mjs": LangJS, ".cjs": LangJS,
		".ts": LangTS, ".tsx": LangTS, ".mts": LangTS, ".cts": LangTS,
	} {
		got, ok := indexer.ForExtension(ext)
		if !ok {
			t.Errorf("ForExtension(%q): not registered", ext)
			continue
		}
		if got != want {
			t.Errorf("ForExtension(%q) = %q, want %q", ext, got, want)
		}
	}
}

func TestTestPaths(t *testing.T) {
	for _, p := range []string{"src/agent.test.js", "src/agent.spec.ts", "__tests__/agent.js", "test/normalise.js", "src/agent_test.ts"} {
		if !indexer.IsTestPath(p) {
			t.Errorf("IsTestPath(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"src/agent.js", "server.js", "src/latest.ts", "src/contest.js"} {
		if indexer.IsTestPath(p) {
			t.Errorf("IsTestPath(%q) = true, want false", p)
		}
	}
}

// A function passed to a route registration is marked, so a check can tell
// per-request work from startup work.
func TestRouteHandlers(t *testing.T) {
	f := index(t, "a.js", `
import express from "express";
import { Client } from "pg";

const app = express();

app.get("/orders", async (req, res) => {
  const db = new Client();
  res.json(await db.query("SELECT id FROM orders"));
});

function startup() {
  const db = new Client();
  return db;
}
`)
	perRequest, atStartup := callAt(t, f, 8), callAt(t, f, 13)
	if !boolean(perRequest, "in_route") {
		t.Error("new Client() inside app.get must be in_route")
	}
	if boolean(atStartup, "in_route") {
		t.Error("new Client() in a plain function must not be in_route")
	}
	if str(perRequest, "callee") != "pg.Client" {
		t.Errorf("callee = %q, want pg.Client", str(perRequest, "callee"))
	}
}

// Loop sites carry the enclosing function's strings and names, which is how a
// check sees an idempotency key set up outside the retry loop.
func TestLoopSeesEnclosingFunction(t *testing.T) {
	f := index(t, "a.js", `
import axios from "axios";
async function charge(order) {
  const idempotencyKey = crypto.randomUUID();
  for (let i = 0; i < 3; i++) {
    try {
      return await axios.post("/charge", order, { headers: { "Idempotency-Key": idempotencyKey } });
    } catch (err) {
      console.warn("retrying");
    }
  }
}
`)
	ls := sites(f, indexer.SiteLoop)
	if len(ls) != 1 {
		t.Fatalf("got %d loop sites, want 1", len(ls))
	}
	if !has(list(ls[0], "fn_names"), "idempotencyKey") {
		t.Errorf("fn_names = %v, want idempotencyKey", list(ls[0], "fn_names"))
	}
	found := false
	for _, v := range list(ls[0], "fn_strings") {
		if s, _ := v.(string); strings.Contains(s, "idempotency") {
			found = true
		}
	}
	if !found {
		t.Errorf("fn_strings = %v, want one containing idempotency", list(ls[0], "fn_strings"))
	}
}

// A pass over a collection must not look like a retry loop.
func TestIterationIsNotACountedLoop(t *testing.T) {
	f := index(t, "a.js", `
async function all(paths, db) {
  for (const p of paths) {
    await db.query("SELECT 1");
  }
  for (let i = 0; i < 3; i++) {
    await db.query("SELECT 1");
  }
}
`)
	ls := sites(f, indexer.SiteLoop)
	if len(ls) != 2 {
		t.Fatalf("got %d loop sites, want 2", len(ls))
	}
	forOf, counting := ls[0], ls[1]
	if boolean(forOf, "counted") {
		t.Error("for...of must not be counted")
	}
	if !boolean(forOf, "iterates") {
		t.Error("for...of must set iterates")
	}
	if !boolean(counting, "counted") || boolean(counting, "iterates") {
		t.Errorf("counting for: counted=%v iterates=%v", counting.Facts["counted"], counting.Facts["iterates"])
	}
}

// Build output parses fine and produces findings in code nobody wrote.
func TestMinifiedFilesAreSkipped(t *testing.T) {
	long := "var a=1;" + strings.Repeat("function f(){return 1};", 200)
	ix := New(LangJS)
	defer ix.Close()
	if _, err := ix.Index("assets/index-ab12cd.js", []byte(long)); err != ErrMinified {
		t.Errorf("one-line bundle: err = %v, want ErrMinified", err)
	}
	if _, err := ix.Index("src/vendor.min.js", []byte("var a = 1;\n")); err != ErrMinified {
		t.Errorf(".min.js: err = %v, want ErrMinified", err)
	}
	if _, err := ix.Index("src/app.js", []byte("const a = 1;\nconst b = 2;\n")); err != nil {
		t.Errorf("ordinary source: err = %v, want nil", err)
	}
}
