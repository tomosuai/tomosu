// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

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

// A framework puts meaning in the path and in directives, and a check needs
// to know an endpoint from a component.
func TestFrameworkFacts(t *testing.T) {
	route := index(t, "src/app/api/orders/[id]/route.ts", `
import { PrismaClient } from "@prisma/client";

export const runtime = "edge";
export const maxDuration = 30;

export async function GET(req) {
  const db = new PrismaClient();
  return Response.json(await db.order.findMany());
}
export async function POST(req) {
  return Response.json({ ok: true });
}
`)
	want := map[string]any{
		"route_kind": "app_route", "route_path": "/api/orders/{id}", "framework": "next",
		"edge_runtime": true, "max_duration": int64(30), "is_server": true, "is_client": false,
	}
	for k, v := range want {
		if got := route.Facts[k]; got != v {
			t.Errorf("%s = %#v, want %#v", k, got, v)
		}
	}
	methods, _ := route.Facts["http_methods"].([]any)
	if !has(methods, "GET") || !has(methods, "POST") {
		t.Errorf("http_methods = %v, want GET and POST", methods)
	}
	// A call inside an exported handler runs per request.
	if !boolean(callAt(t, route, 8), "in_route") {
		t.Error("new PrismaClient() inside an exported GET must be in_route")
	}

	client := index(t, "src/app/dashboard/page.tsx", `
"use client";
import { useState } from "react";
export default function Page() {
  const [v] = useState(process.env.NEXT_PUBLIC_API_KEY);
  return <div>{v}</div>;
}
`)
	if client.Facts["directive"] != "use client" || client.Facts["is_client"] != true {
		t.Errorf("client file facts = %#v / %#v", client.Facts["directive"], client.Facts["is_client"])
	}
	if client.Facts["is_server"] != false {
		t.Error("a \"use client\" file is not server code")
	}
	if pub, _ := client.Facts["public_env"].([]any); !has(pub, "NEXT_PUBLIC_API_KEY") {
		t.Errorf("public_env = %v, want NEXT_PUBLIC_API_KEY", pub)
	}
}

func TestServerLifecycleFacts(t *testing.T) {
	bad := index(t, "server.js", `
import express from "express";
const app = express();
app.get("/health", (req, res) => res.json({ ok: true }));
app.listen(3000);
`)
	if bad.Facts["listens"] != true {
		t.Error("want listens")
	}
	if bad.Facts["has_shutdown_handler"] != false {
		t.Error("no SIGTERM handler, so has_shutdown_handler must be false")
	}
	if bad.Facts["has_rate_limit"] != false {
		t.Error("no limiter imported, so has_rate_limit must be false")
	}

	good := index(t, "server.js", `
import express from "express";
import rateLimit from "express-rate-limit";
const app = express();
app.use(rateLimit({ windowMs: 60000, max: 100 }));
const server = app.listen(3000);
process.on("SIGTERM", () => server.close());
`)
	if good.Facts["has_shutdown_handler"] != true || good.Facts["has_rate_limit"] != true {
		t.Errorf("facts = %#v %#v", good.Facts["has_shutdown_handler"], good.Facts["has_rate_limit"])
	}
}

// Existing facts must keep their old values: checks already shipped read them.
func TestFrameworkFactsAreAdditive(t *testing.T) {
	f := index(t, "src/app.js", `
import axios from "axios";
async function run(url) {
  await axios.get(url);
}
`)
	for _, k := range []string{"path", "language", "imports", "is_test", "has_main", "parse_errors"} {
		if _, ok := f.Facts[k]; !ok {
			t.Errorf("file fact %q disappeared", k)
		}
	}
	if str(callAt(t, f, 4), "callee") != "axios.get" {
		t.Error("call facts must be unchanged")
	}
	if f.Facts["route_kind"] != "" {
		t.Errorf("a plain module has no route kind, got %v", f.Facts["route_kind"])
	}
}

func TestLiteralValuesAndRegex(t *testing.T) {
	f := index(t, "a.ts", "const re = /^(a+)+$/gi;\nconst r2 = new RegExp(\"(x*)*y\", \"u\");\nfetch(url, { timeout: 5000, retries: -1, keepalive: true, mode: `cors`, x: `${a}` });\nsetTimeout(cb, 1_000);\n")
	var regexes []map[string]any
	var fetch, timer map[string]any
	for _, s := range f.Sites {
		switch {
		case s.Kind == indexer.SiteRegex:
			regexes = append(regexes, s.Facts)
		case s.Kind == indexer.SiteCall && s.Facts["callee"] == "fetch":
			fetch = s.Facts
		case s.Kind == indexer.SiteCall && s.Facts["callee"] == "setTimeout":
			timer = s.Facts
		}
	}
	if len(regexes) != 2 || regexes[0]["flags"] != "gi" || regexes[1]["pattern"] != "(x*)*y" || regexes[1]["via"] != "RegExp" {
		t.Fatalf("regexes = %v", regexes)
	}
	kv := fetch["kwarg_values"].(map[string]any)
	if kv["timeout"] != int64(5000) || kv["retries"] != int64(-1) || kv["keepalive"] != true || kv["mode"] != "cors" {
		t.Errorf("kwarg_values = %v", kv)
	}
	if _, ok := kv["x"]; ok {
		t.Errorf("a template with a substitution is not a literal: %v", kv)
	}
	if timer["arg_values"].(map[string]any)["1"] != int64(1000) {
		t.Errorf("arg_values = %v", timer["arg_values"])
	}
}

func TestAgentConstructs(t *testing.T) {
	f := index(t, "b.ts", `import Anthropic from "@anthropic-ai/sdk";
import { generateText, tool } from "ai";
const c = new Anthropic();
export async function go() {
  for (let i = 0; i < 10; i++) {
    await c.messages.create({ model: "claude", max_tokens: 100, messages: [] });
  }
  const weather = tool({ description: "w", parameters: {} });
  await generateText({ model, prompt: "hi", tools: { weather } });
}
`)
	var models []map[string]any
	tools := 0
	for _, s := range f.Sites {
		switch s.Kind {
		case indexer.SiteModelCall:
			models = append(models, s.Facts)
		case indexer.SiteToolDef:
			tools++
		}
	}
	if len(models) != 2 || tools != 1 {
		t.Fatalf("models=%v tools=%d", models, tools)
	}
	if models[0]["provider"] != "anthropic" || models[0]["has_token_limit"] != true || models[0]["in_agent_loop"] != true || models[0]["loop_infinite"] != false {
		t.Errorf("anthropic call = %v", models[0])
	}
	if models[1]["provider"] != "vercel-ai" || models[1]["has_tools"] != true {
		t.Errorf("generateText call = %v", models[1])
	}
}

func TestVariableValues(t *testing.T) {
	f := index(t, "a.ts", `import axios from "axios";
const TIMEOUT_MS = 5000;
let retries = 3;
retries = 4;
export async function f(u: string, limit = 10) {
  const n = 7;
  let i = 0;
  i++;
  await fetch(u, { signal: AbortSignal.timeout(TIMEOUT_MS) });
  await axios.get(u, { timeout: TIMEOUT_MS, maxRedirects: n });
  g(i, retries, limit, n);
}
function h(TIMEOUT_MS: number) { setTimeout(cb, TIMEOUT_MS); }
const k = (x) => setTimeout(x, TIMEOUT_MS);
`)
	var axios, g, h map[string]any
	for _, s := range f.Sites {
		if s.Kind != indexer.SiteCall {
			continue
		}
		switch {
		case s.Facts["callee"] == "axios.get":
			axios = s.Facts
		case s.Facts["callee"] == "g":
			g = s.Facts
		case s.Facts["callee"] == "setTimeout" && s.Line == 13:
			h = s.Facts
		}
	}
	if kv := axios["kwarg_values"].(map[string]any); kv["timeout"] != int64(5000) || kv["maxRedirects"] != int64(7) {
		t.Errorf("axios = %v", kv)
	}
	if av := g["arg_values"].(map[string]any); len(av) != 1 || av["3"] != int64(7) {
		t.Errorf("g = %v (let, reassigned and parameter names stay unknown)", av)
	}
	if av := h["arg_values"].(map[string]any); len(av) != 0 {
		t.Errorf("shadowing parameter resolved: %v", av)
	}
}

func TestExitPaths(t *testing.T) {
	f := index(t, "b.js", `const { Pool } = require("pg");
const pool = new Pool();
async function leak(q) {
  const client = await pool.connect();
  if (!q) return null;
  const r = await client.query(q);
  client.release();
  return r;
}
async function safe(q) {
  const client = await pool.connect();
  try {
    return await client.query(q);
  } finally {
    client.release();
  }
}
`)
	res := map[int]map[string]any{}
	for _, s := range f.Sites {
		if r, ok := s.Facts["resource"].(map[string]any); ok {
			res[s.Line] = r
		}
	}
	if len(res) != 2 || res[4]["released_on_all_paths"] != false || res[4]["exits_before_release"] != int64(1) ||
		res[11]["release_via"] != "finally" || res[11]["released_on_all_paths"] != true {
		t.Fatalf("resources = %v", res)
	}
}

func TestSharedState(t *testing.T) {
	f := index(t, "c.ts", `import express from "express";
const app = express();
const sessions = new Map<string, string>();
const seen: Record<string, number> = {};
let requests = 0;
const LIMIT = 10;
app.get("/x", async (req, res) => {
  requests++;
  sessions.set(req.id, "a");
  seen[req.id] = 1;
  delete seen["old"];
});
function shadow(sessions: Map<string, string>) { sessions.set("a", "b"); }
`)
	if st := f.Facts["shared_state"].([]any); len(st) != 3 {
		t.Fatalf("shared_state = %v", st)
	}
	got := map[int]string{}
	for _, s := range f.Sites {
		if s.Kind == indexer.SiteSharedWrite {
			got[s.Line] = s.Facts["var"].(string) + "/" + s.Facts["op"].(string)
		}
	}
	want := map[int]string{8: "requests/augmented", 9: "sessions/method", 10: "seen/subscript", 11: "seen/delete"}
	if len(got) != len(want) {
		t.Fatalf("writes = %v (a parameter named sessions must not count)", got)
	}
	for l, x := range want {
		if got[l] != x {
			t.Errorf("line %d = %q, want %q", l, got[l], x)
		}
	}
}

// A client built by axios.create({timeout}) configures every call made
// through it, so each of those calls carries the factory's options. Without
// this, a check reading only the call's own options reports every request
// on a configured instance.
func TestClientFactoryOptionsReachInstanceCalls(t *testing.T) {
	f := index(t, "a.js", `
import axios from "axios";
const api = axios.create({ baseURL: "/", timeout: 15000 });
const bare = axios.create({ baseURL: "/" });
export const calls = {
  session: () => api.get("/session"),
  quote: () => bare.get("/quote"),
};
async function direct(url) {
  await axios.get(url);
}
`)
	if kw := list(callAt(t, f, 6), "client_kwargs"); !has(kw, "timeout") || !has(kw, "baseURL") {
		t.Errorf("api.get client_kwargs = %v, want baseURL and timeout", kw)
	}
	if kw := list(callAt(t, f, 7), "client_kwargs"); has(kw, "timeout") {
		t.Errorf("bare.get client_kwargs = %v, want no timeout", kw)
	}
	if kw := list(callAt(t, f, 7), "client_kwargs"); !has(kw, "baseURL") {
		t.Errorf("bare.get client_kwargs = %v, want baseURL", kw)
	}
	// A call that is not made through an instance has the fact, and it is
	// empty, so one condition serves both shapes.
	if kw := list(callAt(t, f, 10), "client_kwargs"); len(kw) != 0 {
		t.Errorf("axios.get client_kwargs = %v, want none", kw)
	}
}

// Arrow functions stored in an object or a variable take that name, so
// findings in a file of API helpers can be told apart.
func TestFunctionNameFromAssignment(t *testing.T) {
	f := index(t, "a.js", `
export const authAPI = {
  getCurrentUser: () => fetch("/me"),
  "log-out": () => fetch("/out"),
};
const refresh = () => fetch("/refresh");
obj.handler = function () { return fetch("/h"); };
`)
	want := map[int]string{3: "getCurrentUser", 4: "log-out", 6: "refresh", 7: "handler"}
	for line, name := range want {
		if got := callAt(t, f, line).Symbol; got != name {
			t.Errorf("line %d: function = %q, want %q", line, got, name)
		}
	}
}

func TestFunctionCallArgs(t *testing.T) {
	f := index(t, "consumer.js", `async function consume(ch) {
  await ch.consume("jobs", onMessage, { noAck: true });
}
`)
	fn := sites(f, indexer.SiteFunction)[0]
	ca, _ := fn.Facts["call_args"].([]any)
	if len(ca) != 1 {
		t.Fatalf("call_args = %v, want one entry", fn.Facts["call_args"])
	}
	kv, _ := ca[0].(map[string]any)["kwarg_values"].(map[string]any)
	if kv["noAck"] != true {
		t.Errorf("call_args[0] = %v, want noAck true", ca[0])
	}
}

func TestResolvesNamesDestructuredFromAnImport(t *testing.T) {
	f := index(t, "routes.ts", `import pg from "pg";
import * as redisNs from "redis";
const { Client, Pool: PgPool } = pg;
const { createClient } = redisNs;
const { S3Client } = require("@aws-sdk/client-s3");
const { Agent } = pg.default;

export async function handler(req: any) {
  const client = new Client({ connectionString: process.env.DATABASE_URL });
  await client.query("SELECT 1");
  const pool = new PgPool();
  const r = createClient();
  const s3 = new S3Client({});
  const a = new Agent();
  const { rows } = await pool.query("SELECT 2");
  return rows;
}
`)
	for _, c := range []struct {
		line int
		want string
	}{
		{9, "pg.Client"},
		{10, "pg.Client.query"},
		{11, "pg.Pool"},
		{12, "redis.createClient"},
		{13, "@aws-sdk/client-s3.S3Client"},
		{14, "pg.Agent"},
	} {
		s := callAt(t, f, c.line)
		if str(s, "callee") != c.want || !boolean(s, "resolved") {
			t.Errorf("line %d: callee %q resolved %v, want %q", c.line, str(s, "callee"), s.Facts["resolved"], c.want)
		}
	}
	// Destructuring a local value is not an import.
	g := index(t, "local.js", `const cfg = { Client: class {} };
const { Client } = cfg;
new Client();
`)
	if s := callAt(t, g, 3); boolean(s, "resolved") && str(s, "callee") != "Client" {
		t.Errorf("local destructure resolved to %q", str(s, "callee"))
	}
}

func TestRequireMemberBindsTheMember(t *testing.T) {
	f := index(t, "db.js", `const Pool = require("pg").Pool;
const axios = require("axios").default;

function connect() {
  const p = new Pool();
  return axios.get("/x");
}
`)
	var callees []string
	for _, s := range sites(f, indexer.SiteCall) {
		callees = append(callees, s.Facts["callee"].(string))
	}
	want := map[string]bool{"pg.Pool": false, "axios.get": false}
	for _, c := range callees {
		if _, ok := want[c]; ok {
			want[c] = true
		}
	}
	for c, seen := range want {
		if !seen {
			t.Errorf("no call resolved to %s (got %v)", c, callees)
		}
	}
}

// receiver_scope says where the object a call goes through was built: a
// memory created once at the top of the file is shared by every request.
func TestReceiverScope(t *testing.T) {
	f := index(t, "m.ts", `import express from "express";
import { BufferMemory } from "langchain/memory";
const app = express();
const memory = new BufferMemory();
app.post("/chat", async (req, res) => {
  await memory.saveContext({ input: req.body.q }, { output: "ok" });
  const mine = new BufferMemory();
  await mine.saveContext({ input: req.body.q }, { output: "ok" });
});
function shadowed(memory: BufferMemory) { return memory.clear(); }
`)
	got := map[int]string{}
	for _, s := range f.Sites {
		if s.Kind != indexer.SiteCall {
			continue
		}
		if n, _ := s.Facts["name"].(string); n == "saveContext" || n == "clear" {
			got[s.Line] = s.Facts["receiver_scope"].(string)
		}
	}
	want := map[int]string{6: "module", 8: "function", 10: ""}
	for l, x := range want {
		if got[l] != x {
			t.Errorf("line %d receiver_scope = %q, want %q (all: %v)", l, got[l], x, got)
		}
	}
}

func TestSharedStateWritten(t *testing.T) {
	f := index(t, "h.js", `const history = [];
const SYSTEM = [{ role: "system", content: "be brief" }];
export function chat(msg) {
  history.push(msg);
  return SYSTEM.concat(history);
}
`)
	written := map[string]any{}
	for _, e := range f.Facts["shared_state"].([]any) {
		m := e.(map[string]any)
		written[m["name"].(string)] = m["written"]
	}
	if written["history"] != true || written["SYSTEM"] != false {
		t.Fatalf("written = %v", written)
	}
}
