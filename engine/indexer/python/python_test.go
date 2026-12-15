// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package python

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/tomosuai/tomosu/engine/indexer"
)

const sample = `import requests as rq
import httpx, logging
from openai import OpenAI
from functools import lru_cache

log = logging.getLogger(__name__)
client = OpenAI()

@app.post("/pay/{order_id}")
async def pay(order_id: int):
    s = rq.Session()
    r = s.post(URL, json={"id": order_id})
    async with httpx.AsyncClient(timeout=None) as c:
        await c.get(URL)
    for i in range(3):
        try:
            resp = rq.post(URL, json=body, timeout=5)
            break
        except rq.Timeout:
            continue
    try:
        risky()
    except Exception as e:
        # TODO: handle properly
        pass
    value = cache.get(key)
    if value is None:
        value = compute()
        cache.set(key, value)
    for row in rows:
        cur.execute("SELECT * FROM orders WHERE id = %s", (row,))
    asyncio.create_task(work())
    return client.chat.completions.create(model="m", messages=[])
`

func index(t *testing.T, src string) indexer.File {
	t.Helper()
	ix := New()
	defer ix.Close()
	f, err := ix.Index("svc/app.py", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("DUMP") != "" {
		b, _ := json.MarshalIndent(f, "", "  ")
		os.WriteFile(os.Getenv("DUMP"), b, 0o644)
	}
	return f
}

func sites(f indexer.File, kind string) []indexer.Site {
	var out []indexer.Site
	for _, s := range f.Sites {
		if s.Kind == kind {
			out = append(out, s)
		}
	}
	return out
}

func callAt(t *testing.T, f indexer.File, line int, name string) map[string]any {
	t.Helper()
	for _, s := range sites(f, indexer.SiteCall) {
		if s.Line == line && s.Facts["name"] == name {
			return s.Facts
		}
	}
	t.Fatalf("no call %s at line %d", name, line)
	return nil
}

func TestResolvesNamesThroughImportsAndAssignments(t *testing.T) {
	f := index(t, sample)
	cases := []struct {
		line           int
		name, callee   string
		receiverTyp    string
		wantKw, noKwTo bool
	}{
		{11, "Session", "requests.Session", "", false, false},
		{12, "post", "requests.Session.post", "requests.Session", false, true},
		{17, "post", "requests.post", "requests", true, false},
		{33, "create", "openai.OpenAI.chat.completions.create", "openai.OpenAI.chat.completions", false, false},
	}
	for _, c := range cases {
		got := callAt(t, f, c.line, c.name)
		if got["callee"] != c.callee {
			t.Errorf("line %d: callee %v, want %s", c.line, got["callee"], c.callee)
		}
		if c.receiverTyp != "" && got["receiver_type"] != c.receiverTyp {
			t.Errorf("line %d: receiver_type %v, want %s", c.line, got["receiver_type"], c.receiverTyp)
		}
	}
	if kw := callAt(t, f, 17, "post")["kwarg"].(map[string]any); kw["timeout"] != "5" {
		t.Errorf("timeout kwarg %v", kw)
	}
	ac := callAt(t, f, 13, "AsyncClient")
	if ac["context_manager"] != true || ac["kwarg"].(map[string]any)["timeout"] != "None" {
		t.Errorf("async client facts %v", ac)
	}
	get := callAt(t, f, 14, "get")
	if get["callee"] != "httpx.AsyncClient.get" || get["awaited"] != true || get["in_async"] != true || get["in_route"] != true {
		t.Errorf("awaited get %v", get)
	}
	ct := callAt(t, f, 32, "create_task")
	if ct["discarded"] != true {
		t.Errorf("create_task should be discarded: %v", ct)
	}
	ex := callAt(t, f, 31, "execute")
	if ex["loop_depth"] != int64(1) || ex["sql_verb"] != "SELECT" {
		t.Errorf("execute in loop %v", ex)
	}
}

// A client stored on self in __init__ and used in another method is the
// ordinary shape of Python code; it must resolve like a local variable.
func TestResolvesSelfAttributes(t *testing.T) {
	f := index(t, `import requests
from langchain.chat_models import ChatOpenAI

class Agent:
    def run(self, p):
        return self.llm.predict(p)

    def __init__(self):
        self.llm = ChatOpenAI(model="gpt-4")
        self.http = requests.Session()
        self.flip = requests.Session()
        self.flip = ChatOpenAI()

    def fetch(self):
        return self.http.get("u")

    def ambiguous(self):
        return self.flip.get("u")

    class Inner:
        def go(self):
            return self.http.get("u")
`)
	cases := []struct {
		line         int
		name, callee string
		resolved     bool
	}{
		{6, "predict", "langchain.chat_models.ChatOpenAI.predict", true}, // method above __init__
		{15, "get", "requests.Session.get", true},
		{18, "get", "self.flip.get", false}, // assigned two ways: unknown, never guessed
		{22, "get", "self.http.get", false}, // nested class has its own self
	}
	for _, c := range cases {
		got := callAt(t, f, c.line, c.name)
		if got["callee"] != c.callee || got["resolved"] != c.resolved {
			t.Errorf("line %d: callee %v resolved %v, want %s %v", c.line, got["callee"], got["resolved"], c.callee, c.resolved)
		}
	}
	if rt := callAt(t, f, 6, "predict")["receiver_type"]; rt != "langchain.chat_models.ChatOpenAI" {
		t.Errorf("receiver_type %v", rt)
	}
	if rc := callAt(t, f, 6, "predict")["receiver"]; rc != "self.llm" {
		t.Errorf("receiver text should stay as written: %v", rc)
	}
}

func TestFunctionsLoopsHandlersAndBranches(t *testing.T) {
	f := index(t, sample)
	fn := sites(f, indexer.SiteFunction)
	if len(fn) != 1 || fn[0].Facts["async"] != true || fn[0].Facts["route"].(map[string]any)["method"] != "POST" {
		t.Fatalf("function %+v", fn)
	}
	var retry map[string]any
	for _, l := range sites(f, indexer.SiteLoop) {
		if l.Line == 15 {
			retry = l.Facts
		}
	}
	if retry == nil || retry["try_exits"] != true || retry["iter_call"] != "range" {
		t.Fatalf("retry loop %v", retry)
	}
	h := retry["handlers"].([]any)[0].(map[string]any)
	if h["continues"] != true || h["types"].([]any)[0] != "requests.Timeout" {
		t.Errorf("retry handler %v", h)
	}
	var broad map[string]any
	for _, e := range sites(f, indexer.SiteExcept) {
		if e.Line == 23 {
			broad = e.Facts
		}
	}
	if broad == nil || broad["broad"] != true || broad["only_pass"] != true || broad["alias"] != "e" {
		t.Fatalf("broad handler %v", broad)
	}
	if c := broad["comments"].([]any); len(c) != 1 || c[0] != "# todo: handle properly" {
		t.Errorf("comments %v", c)
	}
	in := sites(f, indexer.SiteIfNone)
	if len(in) != 1 || in[0].Facts["var"] != "value" || in[0].Facts["source"].(map[string]any)["name"] != "get" {
		t.Fatalf("if none %+v", in)
	}
	sq := sites(f, indexer.SiteSQL)
	if len(sq) != 1 || sq[0].Facts["verb"] != "SELECT" || sq[0].Facts["in_call"] != "cur.execute" {
		t.Fatalf("sql %+v", sq)
	}
	if f.Facts["is_test"] != false {
		t.Error("not a test file")
	}
}

func TestSyntaxErrorsAreCountedNotFatal(t *testing.T) {
	f := index(t, "def broken(:\n    requests.get(u)\n")
	if f.ParseErrors == 0 {
		t.Error("expected parse errors")
	}
}

func TestTestPaths(t *testing.T) {
	for p, want := range map[string]bool{"tests/x.py": true, "a/test_b.py": true, "a/b_test.py": true, "conftest.py": true, "app/main.py": false, "latest/x.py": false} {
		if isTestPath(p) != want {
			t.Errorf("%s: want %v", p, want)
		}
	}
}

func TestLogStatements(t *testing.T) {
	f := index(t, `import logging
log = logging.getLogger(__name__)

def pay(order_id):
    log.info("charging order %s", order_id)
    logging.warning(f"retry {order_id} after error")
    self.logger.error("payment failed for %s: %s", order_id, err)
    data.get("x")
    print("not a log")
`)
	logs := sites(f, indexer.SiteLog)
	want := map[int][2]string{5: {"info", "charging order %s"}, 6: {"warning", "retry {} after error"}, 7: {"error", "payment failed for %s: %s"}}
	if len(logs) != 3 {
		t.Fatalf("log sites %+v", logs)
	}
	for _, l := range logs {
		w := want[l.Line]
		if l.Facts["level"] != w[0] || l.Facts["template"] != w[1] || l.Symbol != "pay" {
			t.Errorf("line %d: %v", l.Line, l.Facts)
		}
	}
}

func TestMigrationFact(t *testing.T) {
	ix := New()
	defer ix.Close()
	for _, c := range []struct {
		path, src string
		want      bool
	}{
		{"app/models.py", "x = 1\n", false},
		{"orders/migrations/0002_add.py", "from django.db import migrations\n", true},
		{"db/rev_abc.py", "from alembic import op\n\ndef upgrade():\n    op.create_index('i', 't', ['c'])\n", true},
		{"scripts/build.py", "from django.db import migrations\n", true},
	} {
		f, err := ix.Index(c.path, []byte(c.src))
		if err != nil {
			t.Fatal(err)
		}
		if f.Facts["is_migration"] != c.want {
			t.Errorf("%s: is_migration = %v, want %v", c.path, f.Facts["is_migration"], c.want)
		}
	}
}

func TestLiteralValuesAndRegex(t *testing.T) {
	f := index(t, `import re
import requests

def get(u):
    requests.get(u, timeout=30, verify=False)
    re.compile(r"^(a+)+$")
    ttl(-5, 2.5, "x", f"{u}")
`)
	var call, regex, ttl map[string]any
	for _, s := range f.Sites {
		switch {
		case s.Kind == indexer.SiteRegex:
			regex = s.Facts
		case s.Kind == indexer.SiteCall && s.Facts["callee"] == "requests.get":
			call = s.Facts
		case s.Kind == indexer.SiteCall && s.Facts["callee"] == "ttl":
			ttl = s.Facts
		}
	}
	kv := call["kwarg_values"].(map[string]any)
	if kv["timeout"] != int64(30) || kv["verify"] != false {
		t.Errorf("kwarg_values = %v", kv)
	}
	av := ttl["arg_values"].(map[string]any)
	if av["0"] != int64(-5) || av["1"] != 2.5 || av["2"] != "x" {
		t.Errorf("arg_values = %v", av)
	}
	if _, ok := av["3"]; ok {
		t.Errorf("an f-string is not a literal: %v", av)
	}
	if regex == nil || regex["pattern"] != "^(a+)+$" || regex["engine"] != indexer.RegexBacktracking || regex["star_height"] != int64(2) {
		t.Errorf("regex = %v", regex)
	}
}

func TestAgentConstructs(t *testing.T) {
	f := index(t, `import anthropic
from openai import OpenAI
from langchain_core.tools import tool
client = OpenAI()
ac = anthropic.Anthropic()

@tool
def lookup(q: str) -> str:
    return q

def run(msgs):
    while True:
        r = client.chat.completions.create(model="gpt-4o", messages=msgs, tools=[], timeout=30)
        if r:
            break
    ac.messages.create(model="claude-x", max_tokens=1024, messages=msgs)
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
	o, a := models[0], models[1]
	if o["provider"] != "openai" || o["model"] != "gpt-4o" || o["has_timeout"] != true || o["has_tools"] != true || o["in_agent_loop"] != true || o["loop_infinite"] != true {
		t.Errorf("openai call = %v", o)
	}
	if a["provider"] != "anthropic" || a["has_token_limit"] != true || a["has_timeout"] != false || a["in_agent_loop"] != false {
		t.Errorf("anthropic call = %v", a)
	}
	if f.Facts["agent_loops"] != int64(1) || f.Facts["model_calls"] != int64(2) {
		t.Errorf("file facts = %v", f.Facts)
	}
}

func TestNoAgentSitesWithoutSDK(t *testing.T) {
	f := index(t, "def f(c):\n    c.chat.completions.create(model='x')\n    c.messages.create()\n")
	for _, s := range f.Sites {
		if s.Kind == indexer.SiteModelCall || s.Kind == indexer.SiteToolDef {
			t.Errorf("unexpected %s site without a provider SDK import: %v", s.Kind, s.Facts)
		}
	}
}

func TestServiceFacts(t *testing.T) {
	f := index(t, `import signal
import uvicorn
from fastapi import FastAPI
from opentelemetry import trace
from slowapi import Limiter
app = FastAPI()

@app.get("/x")
async def x():
    return 1

signal.signal(signal.SIGTERM, lambda *a: None)
uvicorn.run(app)
`)
	for k, want := range map[string]any{"framework": "fastapi", "is_server": true, "has_tracing": true, "has_rate_limit": true, "has_shutdown_handler": true, "listens": true, "route_count": int64(1)} {
		if f.Facts[k] != want {
			t.Errorf("%s = %v, want %v", k, f.Facts[k], want)
		}
	}
	plain := index(t, "def f():\n    run()\n")
	if plain.Facts["listens"] != false || plain.Facts["is_server"] != false || plain.Facts["framework"] != "" {
		t.Errorf("plain facts = %v", plain.Facts)
	}
}

func TestVariableValues(t *testing.T) {
	f := index(t, `import requests
TIMEOUT = 30
RETRIES = 3
RETRIES = 4

def f(u, timeout=5):
    limit = 100
    n = 1
    n += 1
    requests.get(u, timeout=TIMEOUT)
    requests.get(u, timeout=timeout)
    g(limit, n, RETRIES)

def h(TIMEOUT):
    requests.get("x", timeout=TIMEOUT)
`)
	got := map[int64]map[string]any{}
	for _, s := range f.Sites {
		if s.Kind == indexer.SiteCall {
			got[int64(s.Line)] = map[string]any{"av": s.Facts["arg_values"], "kv": s.Facts["kwarg_values"], "kvars": s.Facts["kwarg_vars"]}
		}
	}
	if kv := got[10]["kv"].(map[string]any); kv["timeout"] != int64(30) || got[10]["kvars"].(map[string]any)["timeout"] != "TIMEOUT" {
		t.Errorf("module constant: %v", got[10])
	}
	if kv := got[11]["kv"].(map[string]any); len(kv) != 0 {
		t.Errorf("parameter resolved: %v", kv)
	}
	if av := got[12]["av"].(map[string]any); av["0"] != int64(100) || len(av) != 1 {
		t.Errorf("locals: %v (n is reassigned, RETRIES assigned twice)", av)
	}
	if kv := got[15]["kv"].(map[string]any); len(kv) != 0 {
		t.Errorf("shadowing parameter resolved: %v", kv)
	}
}

func TestExitPaths(t *testing.T) {
	f := index(t, `import threading
lock = threading.Lock()

def leak(p):
    f = open(p)
    if not p:
        return None
    data = f.read()
    f.close()
    return data

def safe(p):
    f = open(p)
    try:
        return f.read()
    finally:
        f.close()

def managed(p):
    with open(p) as f:
        return f.read()

def locked():
    lock.acquire()
    do_work()
    lock.release()

def never(p):
    f = open(p)
    return f.read()
`)
	res := map[int]map[string]any{}
	for _, s := range f.Sites {
		if r, ok := s.Facts["resource"].(map[string]any); ok {
			res[s.Line] = r
		}
	}
	want := map[int][2]any{5: {"explicit", false}, 13: {"finally", true}, 20: {"with", true}, 24: {"explicit", false}, 29: {"none", false}}
	if len(res) != len(want) {
		t.Fatalf("resources = %v", res)
	}
	for l, w := range want {
		if res[l]["release_via"] != w[0] || res[l]["released_on_all_paths"] != w[1] {
			t.Errorf("line %d: %v, want %v", l, res[l], w)
		}
	}
	if res[5]["exits_before_release"] != int64(1) || res[24]["calls_between"] != int64(1) {
		t.Errorf("leak detail: %v %v", res[5], res[24])
	}
}

func TestSharedState(t *testing.T) {
	f := index(t, `import threading
from fastapi import FastAPI
app = FastAPI()
CACHE = {}
SEEN = set()
hits = 0
lock = threading.Lock()

class Registry:
    items = []
    def add(self, x):
        self.items.append(x)

@app.get("/u/{id}")
async def get_user(id):
    global hits
    hits += 1
    if id not in CACHE:
        CACHE[id] = await load(id)
    with lock:
        SEEN.add(id)
    lock.acquire()
    CACHE.pop("x", None)
    lock.release()
    del CACHE["y"]

def local_shadow():
    CACHE = {}
    CACHE["a"] = 1
`)
	if st := f.Facts["shared_state"].([]any); len(st) != 4 {
		t.Fatalf("shared_state = %v", st)
	}
	type w struct {
		v, op string
		lock  bool
	}
	got := map[int]w{}
	for _, s := range f.Sites {
		if s.Kind == indexer.SiteSharedWrite {
			got[s.Line] = w{s.Facts["var"].(string), s.Facts["op"].(string), s.Facts["under_lock"].(bool)}
			if s.Line == 19 && (s.Facts["in_route"] != true || s.Facts["in_async"] != true || s.Facts["function"] != "get_user") {
				t.Errorf("context = %v", s.Facts)
			}
		}
	}
	want := map[int]w{12: {"Registry.items", "method", false}, 17: {"hits", "augmented", false}, 19: {"CACHE", "subscript", false},
		21: {"SEEN", "method", true}, 23: {"CACHE", "method", true}, 25: {"CACHE", "delete", false}}
	if len(got) != len(want) {
		t.Fatalf("writes = %v (the shadowing local in local_shadow must not count)", got)
	}
	for l, x := range want {
		if got[l] != x {
			t.Errorf("line %d = %v, want %v", l, got[l], x)
		}
	}
}

func TestFunctionCallArgs(t *testing.T) {
	f := index(t, `import pika

def consume(ch, cb):
    ch.basic_consume(queue="jobs", on_message_callback=cb, auto_ack=True)
    ch.start_consuming()
`)
	fn := sites(f, indexer.SiteFunction)[0]
	ca, _ := fn.Facts["call_args"].([]any)
	if len(ca) != 1 {
		t.Fatalf("call_args = %v, want one entry", fn.Facts["call_args"])
	}
	e := ca[0].(map[string]any)
	kv, _ := e["kwarg_values"].(map[string]any)
	if e["callee"] != "ch.basic_consume" || kv["auto_ack"] != true || kv["queue"] != "jobs" {
		t.Errorf("call_args[0] = %v", e)
	}
}

func TestEffectsComeFromWhatACallDoes(t *testing.T) {
	f := index(t, `import urllib.parse
import requests

def build(url):
    try:
        return urllib.parse.quote(url)
    except ValueError:
        pass

def fetch(url):
    try:
        return requests.get(url, timeout=5)
    except requests.RequestException:
        pass
`)
	one := &indexer.Index{Files: []indexer.File{f}}
	indexer.LinkCalls(one)
	ex := sites(one.Files[0], indexer.SiteExcept)
	if len(ex) != 2 {
		t.Fatalf("got %d handlers", len(ex))
	}
	has := func(s indexer.Site, e string) bool {
		l, _ := s.Facts["try_effects"].([]any)
		for _, v := range l {
			if v == e {
				return true
			}
		}
		return false
	}
	if has(ex[0], "http") {
		t.Error("urllib.parse.quote is not an http call")
	}
	if !has(ex[1], "http") {
		t.Error("requests.get is an http call")
	}
}

// indexAt indexes src under a path, for tests that link several files.
func indexAt(t *testing.T, p, src string) indexer.File {
	t.Helper()
	ix := New()
	defer ix.Close()
	f, err := ix.Index(p, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestResolvesThirdPartyNamesReExportedByLocalModules(t *testing.T) {
	compat := indexAt(t, "src/shop/common/_compat.py", `try:
    import httpx2 as httpx
except ImportError:
    import httpx

from .helpers import local_fn
from . import helpers
`)
	helpers := indexAt(t, "src/shop/common/helpers.py", `def local_fn():
    return 1
`)
	client := indexAt(t, "src/shop/client.py", `import time
from shop.common._compat import httpx
from .common import _compat
from .common._compat import local_fn, helpers

class Rest:
    def __init__(self):
        self.session = httpx.Client(timeout=5)

    def send(self):
        for i in range(3):
            try:
                r = self.session.request("GET", "/x")
            except httpx.TransportError:
                time.sleep(1)
                continue
            return r

def other():
    _compat.httpx.post("u")
    local_fn()
    helpers.local_fn()
`)
	idx := &indexer.Index{Files: []indexer.File{compat, helpers, client}}
	indexer.LinkCalls(idx)
	f := idx.Files[2]
	if got := callAt(t, f, 8, "Client")["callee"]; got != "httpx.Client" {
		t.Errorf("constructor callee = %v, want httpx.Client", got)
	}
	c := callAt(t, f, 13, "request")
	if c["callee"] != "httpx.Client.request" || c["receiver_type"] != "httpx.Client" || c["receiver"] != "self.session" {
		t.Errorf("request call = callee %v, receiver_type %v, receiver %v", c["callee"], c["receiver_type"], c["receiver"])
	}
	if got := callAt(t, f, 20, "post")["callee"]; got != "httpx.post" {
		t.Errorf("module attribute callee = %v, want httpx.post", got)
	}
	// Names that end inside the repository keep their absolute module (the
	// relative import resolved from the file's package), not a package name.
	if got := callAt(t, f, 21, "local_fn")["callee"]; got != "src.shop.common._compat.local_fn" {
		t.Errorf("local re-export callee = %v", got)
	}
	if got := callAt(t, f, 22, "local_fn")["callee"]; got != "src.shop.common._compat.helpers.local_fn" {
		t.Errorf("re-exported local module callee = %v", got)
	}
	loop := sites(f, indexer.SiteLoop)[0]
	tc, _ := loop.Facts["try_calls"].([]any)
	if len(tc) == 0 || tc[0] != "httpx.Client.request" {
		t.Errorf("loop try_calls = %v", tc)
	}
	h := loop.Facts["handlers"].([]any)[0].(map[string]any)
	if types, _ := h["types"].([]any); len(types) != 1 || types[0] != "httpx.TransportError" {
		t.Errorf("handler types = %v", h["types"])
	}
	imports, _ := f.Facts["imports"].([]any)
	found := false
	for _, im := range imports {
		found = found || im == "httpx"
	}
	if !found {
		t.Errorf("imports = %v, want httpx added", imports)
	}

	// Without the module in the index, nothing is rewritten.
	alone := indexAt(t, "src/shop/client.py", `from shop.common._compat import httpx
def f():
    httpx.get("u")
`)
	one := &indexer.Index{Files: []indexer.File{alone}}
	indexer.LinkCalls(one)
	if got := callAt(t, one.Files[0], 3, "get")["callee"]; got != "shop.common._compat.httpx.get" {
		t.Errorf("unlinked callee = %v", got)
	}
}

func TestReExportIgnoresImportsInsideFunctions(t *testing.T) {
	mod := indexAt(t, "pkg/util.py", `def helper():
    import requests
    return requests.get("u")
`)
	user := indexAt(t, "pkg/app.py", `from pkg.util import requests
requests.post("u")
`)
	idx := &indexer.Index{Files: []indexer.File{mod, user}}
	indexer.LinkCalls(idx)
	if got := callAt(t, idx.Files[1], 2, "post")["callee"]; got != "pkg.util.requests.post" {
		t.Errorf("callee = %v; a function-local import is not a module attribute", got)
	}
}

func TestRelativeImportsResolveToTheirModule(t *testing.T) {
	for _, c := range []struct{ pkg, mod, want string }{
		{"shop.api", ".compat", "shop.api.compat"},
		{"shop.api", "..util", "shop.util"},
		{"shop.api", ".", "shop.api"},
		{"shop", "...far", "...far"},
		{"", "requests", "requests"},
	} {
		if got := absModule(c.pkg, c.mod); got != c.want {
			t.Errorf("absModule(%q, %q) = %q, want %q", c.pkg, c.mod, got, c.want)
		}
	}
	if got := packageOf("shop/api/orders.py"); got != "shop.api" {
		t.Errorf("packageOf = %q", got)
	}
}

func TestNestedFunctions(t *testing.T) {
	f := index(t, `
def outer(xs):
    def inner(x):
        return x
    return [inner(x) for x in xs]

class C:
    def method(self):
        pass
`)
	want := map[string]bool{"outer": false, "inner": true, "method": false}
	for _, s := range sites(f, indexer.SiteFunction) {
		if w, ok := want[s.Facts["name"].(string)]; ok && s.Facts["nested"] != w {
			t.Errorf("%s nested=%v, want %v", s.Facts["name"], s.Facts["nested"], w)
		}
	}
}

func TestMutableDefaults(t *testing.T) {
	f := index(t, `
def add(item, items=[], seen=set(), *, opts={}, name="x", n=None):
    items.append(item)
    return items
`)
	for _, s := range sites(f, indexer.SiteFunction) {
		got := s.Facts["mutable_defaults"].([]any)
		if len(got) != 3 || got[0] != "items" || got[1] != "seen" || got[2] != "opts" {
			t.Fatalf("mutable_defaults %v", got)
		}
	}
}

// receiver_scope says where the object a call goes through was built. A
// conversation memory built once at module level and used inside a request
// handler is one history for every user; one built in the handler is not.
func TestReceiverScope(t *testing.T) {
	f := index(t, `from fastapi import FastAPI
from langchain.memory import ConversationBufferMemory

app = FastAPI()
memory = ConversationBufferMemory()

class Bot:
    def __init__(self):
        self.mem = ConversationBufferMemory()
    def reply(self, msg):
        self.mem.save_context({"input": msg}, {"output": "ok"})

@app.post("/chat")
def chat(msg: str):
    memory.save_context({"input": msg}, {"output": "ok"})
    mine = ConversationBufferMemory()
    mine.chat_memory.add_user_message(msg)

def shadowed(memory):
    memory.clear()
`)
	got := map[int]string{}
	for _, s := range sites(f, indexer.SiteCall) {
		if n, _ := s.Facts["name"].(string); n == "save_context" || n == "add_user_message" || n == "clear" {
			got[s.Line] = s.Facts["receiver_scope"].(string)
		}
	}
	want := map[int]string{11: "instance", 15: "module", 17: "function", 20: ""}
	for l, x := range want {
		if got[l] != x {
			t.Errorf("line %d receiver_scope = %q, want %q (all: %v)", l, got[l], x, got)
		}
	}
}

// shared_state entries say whether a function writes them: a module-level
// list a handler appends to is shared state, one only read is configuration.
func TestSharedStateWritten(t *testing.T) {
	f := index(t, `history = []
SYSTEM = [{"role": "system", "content": "be brief"}]

def chat(msg):
    history.append(msg)
    return SYSTEM + history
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
