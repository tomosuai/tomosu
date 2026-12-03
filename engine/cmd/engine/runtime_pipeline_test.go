// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/slim/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/slim/otlp/trace/v1"

	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/internal/otlptest"
)

// The production pipeline end to end: OTLP traces go into a running engine
// with the real rules, and every kind of production problem comes out as a
// finding with the right fix route.
//
//	POST /charge   payment calls time out      -> 01.external-call-timeouts, Pre-merge + Runtime, the rule's fix
//	GET  /items    25 queries per request      -> 13.n-plus-one, Pre-merge + Runtime, guidance, then a fix drafted by the agent
//	POST /orders   duplicate-key database errors, no rule for it
//	                                            -> E06.pg-23505.runtime, Runtime, then a cause found by the agent
//	POST /signup   duplicate keys hidden as success
//	                                            -> E06.pg-23505.pre-merge, Pre-merge + Runtime, guidance, then a draft
//	POST /cart     Redis TRYAGAIN, retried with no pause
//	                                            -> E08.redis-tryagain.pre-merge, Pre-merge + Runtime
//	GET  /status   a new version fails a lot   -> R12 deploy regressions
//
// The model is a stand-in that answers like a provider would.
func TestRuntimePipelineAllRoutes(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the engine for about half a minute")
	}
	src := t.TempDir()
	code, err := os.ReadFile(filepath.Join("testdata", "pipeline", "app.py"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "app.py"), code, 0o644); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	if _, err := cli(t, "index", src, "--service", "shop", "--version", "v1", "--repo", "acme/shop", "--commit", "c1",
		"--out", filepath.Join(data, "indexes", "shop.json")); err != nil {
		t.Fatal(err)
	}

	// The stand-in model: drafts held until the test has seen the guidance.
	release := make(chan struct{})
	var once sync.Once
	model := fakeProviderSeq(t, func(body string) string { return pipelineModel(body, release) })
	// Runs before the provider closes (cleanups run last-in first-out), so a
	// failed test never leaves a held request blocking the shutdown.
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	for k, v := range map[string]string{"LLM_ENABLED": "true", "LLM_PROVIDER": "openai-compatible", "LLM_MODEL": "test-model", "LLM_BASE_URL": model.URL} {
		t.Setenv(brand.Env(k), v)
	}

	hp, gp, up := freePort(t), freePort(t), freePort(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errw := &syncBuf{}
	done := make(chan error, 1)
	go func() {
		done <- runEngineCtx(ctx, []string{"--data-dir", data, "--rules", "../../../rules", "--otlp-http-port", hp, "--otlp-grpc-port", gp,
			"--ui", "127.0.0.1:" + up, "--trust", "/nonexistent", "--eval-interval", "1s", "--source", "acme/shop=" + src}, io.Discard, errw)
	}()
	ui := "http://127.0.0.1:" + up
	waitFor(t, func() bool { r, err := http.Get(ui + "/api/runtime/status"); return err == nil && r.StatusCode == 200 })

	send := func(version string, spans []otlptest.SpanSpec) {
		t.Helper()
		body := otlptest.Traces(otlptest.Res{Service: "shop", Version: version, Env: "test", Instance: "shop-1"}, spans...)
		resp, err := http.Post("http://127.0.0.1:"+hp+"/v1/traces", "application/x-protobuf", bytes.NewReader(body))
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("export: %v %v", err, resp)
		}
	}
	server := func(name, route, method string, trace, id []byte, start time.Time, failed bool, exc *otlptest.ExceptionSpec) otlptest.SpanSpec {
		return otlptest.SpanSpec{TraceID: trace, SpanID: id, Name: name, Kind: tracepb.Span_SPAN_KIND_SERVER, Start: start, Dur: 40 * time.Millisecond,
			Error: failed, Exception: exc, Attrs: []*commonpb.KeyValue{otlptest.KV("http.request.method", method), otlptest.KV("http.route", route)}}
	}
	now := time.Now().Add(-2 * time.Minute)
	var spans []otlptest.SpanSpec
	// POST /charge: 12 requests, 5 payment calls time out.
	for i := 0; i < 12; i++ {
		tr, sid := otlptest.ID(16), otlptest.ID(8)
		start := now.Add(time.Duration(i) * time.Second)
		spans = append(spans, server("POST /charge", "/charge", "POST", tr, sid, start, i < 5, nil))
		c := otlptest.SpanSpec{TraceID: tr, ParentID: sid, Name: "POST", Kind: tracepb.Span_SPAN_KIND_CLIENT, Start: start.Add(time.Millisecond), Dur: 30 * time.Millisecond,
			Attrs: []*commonpb.KeyValue{otlptest.KV("http.request.method", "POST"), otlptest.KV("server.address", "pay.example"), otlptest.KV("url.full", "https://pay.example/charge")}}
		if i < 5 {
			c.Error, c.Exception = true, &otlptest.ExceptionSpec{Type: "requests.exceptions.ReadTimeout", Message: "Read timed out. (read timeout=None)"}
		}
		spans = append(spans, c)
	}
	// GET /items: 6 requests, 25 queries each.
	for i := 0; i < 6; i++ {
		tr, sid := otlptest.ID(16), otlptest.ID(8)
		start := now.Add(time.Duration(i) * time.Second)
		spans = append(spans, server("GET /items", "/items", "GET", tr, sid, start, false, nil))
		for q := 0; q < 25; q++ {
			spans = append(spans, otlptest.SpanSpec{TraceID: tr, ParentID: sid, Name: "SELECT shop.items", Kind: tracepb.Span_SPAN_KIND_CLIENT,
				Start: start.Add(time.Duration(q+1) * time.Millisecond), Dur: time.Millisecond,
				Attrs: []*commonpb.KeyValue{otlptest.KV("db.system", "postgresql"), otlptest.KV("db.operation.name", "SELECT"), otlptest.KV("db.collection.name", "items")}})
		}
	}
	// POST /orders: 10 requests, 6 hit a duplicate key.
	for i := 0; i < 10; i++ {
		tr, sid := otlptest.ID(16), otlptest.ID(8)
		start := now.Add(time.Duration(i) * time.Second)
		var exc *otlptest.ExceptionSpec
		if i < 6 {
			exc = &otlptest.ExceptionSpec{Type: "psycopg2.errors.UniqueViolation", Message: `duplicate key value violates unique constraint "orders_pkey"`}
		}
		spans = append(spans, server("POST /orders", "/orders", "POST", tr, sid, start, i < 6, exc))
		c := otlptest.SpanSpec{TraceID: tr, ParentID: sid, Name: "INSERT shop.orders", Kind: tracepb.Span_SPAN_KIND_CLIENT, Start: start.Add(time.Millisecond), Dur: 3 * time.Millisecond,
			Attrs: []*commonpb.KeyValue{otlptest.KV("db.system", "postgresql"), otlptest.KV("db.operation.name", "INSERT"), otlptest.KV("db.collection.name", "orders")}}
		if i < 6 {
			c.Error, c.Exception = true, exc
			c.Attrs = append(c.Attrs, otlptest.KV("db.response.status_code", "23505"))
		}
		spans = append(spans, c)
	}
	// POST /signup: 10 requests, 5 hit a duplicate key that register() hides.
	for i := 0; i < 10; i++ {
		tr, sid := otlptest.ID(16), otlptest.ID(8)
		start := now.Add(time.Duration(i) * time.Second)
		spans = append(spans, server("POST /signup", "/signup", "POST", tr, sid, start, false, nil))
		c := otlptest.SpanSpec{TraceID: tr, ParentID: sid, Name: "INSERT shop.accounts", Kind: tracepb.Span_SPAN_KIND_CLIENT, Start: start.Add(time.Millisecond), Dur: 3 * time.Millisecond,
			Attrs: []*commonpb.KeyValue{otlptest.KV("db.system", "postgresql"), otlptest.KV("db.operation.name", "INSERT"), otlptest.KV("db.collection.name", "accounts")}}
		if i < 5 {
			c.Error = true
			c.Exception = &otlptest.ExceptionSpec{Type: "psycopg2.errors.UniqueViolation", Message: `duplicate key value violates unique constraint "accounts_email_key"`}
			c.Attrs = append(c.Attrs, otlptest.KV("db.response.status_code", "23505"))
		}
		spans = append(spans, c)
	}
	// POST /cart: 8 requests; during resharding Redis answers TRYAGAIN.
	for i := 0; i < 8; i++ {
		tr, sid := otlptest.ID(16), otlptest.ID(8)
		start := now.Add(time.Duration(i) * time.Second)
		spans = append(spans, server("POST /cart", "/cart", "POST", tr, sid, start, false, nil))
		for a := 0; a < 3; a++ {
			c := otlptest.SpanSpec{TraceID: tr, ParentID: sid, Name: "HINCRBY", Kind: tracepb.Span_SPAN_KIND_CLIENT, Start: start.Add(time.Duration(a+1) * time.Millisecond), Dur: time.Millisecond,
				Attrs: []*commonpb.KeyValue{otlptest.KV("db.system", "redis"), otlptest.KV("db.operation.name", "HINCRBY")}}
			if a < 2 {
				c.Error = true
				c.Exception = &otlptest.ExceptionSpec{Type: "redis.exceptions.TryAgainError", Message: "TRYAGAIN Multiple keys request during rehashing of slot"}
				c.Attrs = append(c.Attrs, otlptest.KV("db.response.status_code", "TRYAGAIN"))
			}
			spans = append(spans, c)
		}
	}
	send("v1", spans)
	// GET /status: v1 served the baseline cleanly; v2, deployed in the recent
	// window, fails one request in three with an error v1 never raised.
	var base, fresh []otlptest.SpanSpec
	for i := 0; i < 60; i++ {
		base = append(base, server("GET /status", "/status", "GET", otlptest.ID(16), otlptest.ID(8), time.Now().Add(-40*time.Minute+time.Duration(i)*time.Second), false, nil))
	}
	for i := 0; i < 30; i++ {
		var exc *otlptest.ExceptionSpec
		if i%3 == 0 {
			exc = &otlptest.ExceptionSpec{Type: "KeyError", Message: "'region'"}
		}
		fresh = append(fresh, server("GET /status", "/status", "GET", otlptest.ID(16), otlptest.ID(8), now.Add(time.Duration(i)*time.Second), exc != nil, exc))
	}
	send("v1", base)
	send("v2", fresh)

	type item struct {
		ID, Name string
		CheckID  string `json:"check_id"`
		Origin   string
		Fix      *struct{ Kind, Patch string }
		Evidence []struct {
			SignalID string `json:"signal_id"`
		}
		Investigation *struct {
			Signals []string
			Agent   string
		}
	}
	list := func() []item {
		r, err := http.Get(ui + "/api/findings")
		if err != nil {
			return nil
		}
		defer r.Body.Close()
		var out struct{ Findings []item }
		json.NewDecoder(r.Body).Decode(&out)
		return out.Findings
	}
	find := func(fs []item, ok func(item) bool) *item {
		for i := range fs {
			if ok(fs[i]) {
				return &fs[i]
			}
		}
		return nil
	}
	hasSignal := func(it item, prefix string) bool {
		for _, e := range it.Evidence {
			if strings.HasPrefix(e.SignalID, prefix) {
				return true
			}
		}
		if it.Investigation == nil {
			return false
		}
		for _, s := range it.Investigation.Signals {
			if strings.HasPrefix(s, prefix) {
				return true
			}
		}
		return false
	}
	var fs []item
	deadline := time.Now().Add(90 * time.Second)
	waitUntil := func(what string, ok func([]item) bool) {
		t.Helper()
		for {
			fs = list()
			if ok(fs) {
				return
			}
			if time.Now().After(deadline) {
				js, _ := json.MarshalIndent(fs, "", "  ")
				t.Fatalf("timed out waiting for %s; findings:\n%s\nengine log:\n%s", what, js, errw.String())
			}
			time.Sleep(500 * time.Millisecond)
		}
	}

	// 1. Rule fix: the timeouts are routed to the missing-timeout finding.
	waitUntil("the timeout signal routed to its rule", func(fs []item) bool {
		f := find(fs, func(i item) bool { return i.CheckID == "01.external-call-timeouts" })
		return f != nil && f.Origin == "pre-merge+runtime" && hasSignal(*f, "R11.calls-timing-out")
	})
	if f := find(fs, func(i item) bool { return i.CheckID == "01.external-call-timeouts" }); f.Fix == nil || f.Fix.Kind != "template" || !strings.Contains(f.Fix.Patch, "timeout") {
		t.Errorf("the timeout finding should carry the rule's drop-in fix: %+v", f.Fix)
	}
	// 2. Guidance: the repeated queries are routed to the N+1 finding, which
	// has no drop-in fix; the agent is drafting one.
	waitUntil("the repeated-query signal routed to the N+1 finding", func(fs []item) bool {
		f := find(fs, func(i item) bool { return i.CheckID == "13.n-plus-one" })
		return f != nil && f.Origin == "pre-merge+runtime" && hasSignal(*f, "R08.repeated-query-per-request") && f.Fix != nil && f.Fix.Kind == "guidance" &&
			f.Investigation != nil && strings.Contains(f.Investigation.Agent, "draft")
	})
	// The duplicate keys on /orders have no rule in save_order: the specific
	// signal (not the fallback) stays Runtime and is investigated.
	const dbSig = "E06.pg-23505.runtime"
	waitUntil("the database error as a Runtime finding", func(fs []item) bool {
		return find(fs, func(i item) bool { return i.CheckID == dbSig && i.Origin == "runtime" }) != nil ||
			find(fs, func(i item) bool { return strings.HasPrefix(i.CheckID, "ai.") && hasSignal(i, dbSig) }) != nil
	})
	// The duplicate keys on /signup are explained by the rule for errors
	// hidden as success, in register(): Pre-merge + Runtime.
	waitUntil("the hidden duplicate keys routed to their rule", func(fs []item) bool {
		f := find(fs, func(i item) bool { return i.CheckID == "E06.pg-23505.pre-merge" })
		return f != nil && f.Origin == "pre-merge+runtime" && hasSignal(*f, dbSig)
	})
	// A database error is never pinned on an unrelated rule, and the more
	// specific signal replaced the fallback.
	for _, f := range fs {
		if !strings.HasPrefix(f.CheckID, "ai.") && !strings.HasPrefix(f.CheckID, "E06.") && hasSignal(f, dbSig) {
			t.Errorf("the database error was taken by an unrelated rule: %s", f.CheckID)
		}
		if f.CheckID == "R08.database-errors" {
			t.Errorf("the fallback signal should step aside for %s", dbSig)
		}
	}
	// The Redis errors are routed to the rule for cluster errors retried with
	// no pause, in add_to_cart.
	waitUntil("the Redis errors routed to their rule", func(fs []item) bool {
		f := find(fs, func(i item) bool { return i.CheckID == "E08.redis-tryagain.pre-merge" })
		return f != nil && f.Origin == "pre-merge+runtime" && hasSignal(*f, "E08.redis-tryagain.runtime")
	})
	// Deploy regressions are spotted.
	waitUntil("the deploy regression", func(fs []item) bool {
		return find(fs, func(i item) bool {
			return i.CheckID == "R12.error-rate-up-after-deploy" || hasSignal(i, "R12.error-rate-up-after-deploy")
		}) != nil &&
			find(fs, func(i item) bool {
				return i.CheckID == "R12.new-error-type-after-deploy" || hasSignal(i, "R12.new-error-type-after-deploy")
			}) != nil
	})
	once.Do(func() { close(release) })

	// 3. Drafted by the agent: the N+1 finding gets a verified draft.
	waitUntil("the agent's draft on the N+1 finding", func(fs []item) bool {
		f := find(fs, func(i item) bool { return i.CheckID == "13.n-plus-one" })
		return f != nil && f.Fix != nil && f.Fix.Kind == "ai-draft" && strings.Contains(f.Fix.Patch, "ANY(%s)")
	})
	// 4. Found by the agent: the database error's cause in save_order.
	waitUntil("the agent's cause for the database error", func(fs []item) bool {
		return find(fs, func(i item) bool { return strings.HasPrefix(i.CheckID, "ai.") && hasSignal(i, dbSig) }) != nil
	})
	f := find(fs, func(i item) bool { return strings.HasPrefix(i.CheckID, "ai.") && hasSignal(i, dbSig) })
	r, _ := http.Get(ui + "/api/findings/" + f.ID)
	b, _ := io.ReadAll(r.Body)
	// Runtime when the agent found it from the signal; Pre-merge + Runtime
	// when its review of the code had already found it and the signal joined.
	if !bytes.Contains(b, []byte(`"symbol": "save_order"`)) || (f.Origin != "runtime" && f.Origin != "pre-merge+runtime") || f.Fix == nil || f.Fix.Kind != "ai-draft" {
		t.Errorf("the agent's cause should be in save_order, with a verified draft:\n%s", b)
	}
	// What was sent to the model carried the production evidence, never the
	// rules' logic.
	sentEvidence := false
	for _, body := range model.all() {
		if strings.Contains(body, "Seen in production") || strings.Contains(body, "PRODUCTION EVIDENCE") {
			sentEvidence = true
		}
		if strings.Contains(body, "site.callee") || strings.Contains(body, "runtime.calls") {
			t.Errorf("a request carried detection logic")
		}
	}
	if !sentEvidence {
		t.Errorf("no request carried the production evidence")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

var fnHeader = regexp.MustCompile(`(?m)^(?:=== FUNCTION (\d+) ===|### FUNCTION (\d+))`)

// pipelineModel answers the stand-in model's requests: the runtime review
// names save_order's insert as the cause; drafts rewrite load_items with one
// query and save_order with conflict handling. Drafts wait for release.
func pipelineModel(body string, release chan struct{}) string {
	var req struct {
		Messages []struct{ Content string } `json:"messages"`
	}
	json.Unmarshal([]byte(body), &req)
	var text strings.Builder
	for _, m := range req.Messages {
		text.WriteString(m.Content + "\n")
	}
	msg := text.String()
	blocks := map[string]string{} // function number -> its text
	idx := fnHeader.FindAllStringSubmatchIndex(msg, -1)
	for i, m := range idx {
		var id string
		if m[2] >= 0 {
			id = msg[m[2]:m[3]]
		} else {
			id = msg[m[4]:m[5]]
		}
		end := len(msg)
		if i+1 < len(idx) {
			end = idx[i+1][0]
		}
		blocks[id] = msg[m[1]:end]
	}
	if strings.Contains(msg, "Reply with only a JSON array") {
		for id, b := range blocks {
			if strings.Contains(b, "def save_order") {
				return fmt.Sprintf("```json\n[{\"function\": %s, \"category\": \"21\", \"line\": 3, \"end_line\": 3, \"quote\": \"cur.execute(\", "+
					"\"title\": \"Duplicate insert not handled\", \"risk\": \"A repeated order id raises UniqueViolation and fails the request.\", "+
					"\"recommendation\": \"Insert with ON CONFLICT DO NOTHING and roll back on errors.\", \"severity\": \"high\"}]\n```", id)
			}
		}
		return "[]"
	}
	select {
	case <-release:
	case <-time.After(2 * time.Minute):
	}
	var out strings.Builder
	for id, b := range blocks {
		switch {
		case strings.Contains(b, "def load_items"):
			fmt.Fprintf(&out, "=== FUNCTION %s ===\n```python\ndef load_items(order_ids):\n    cur = conn.cursor()\n    cur.execute(\"SELECT id, order_id, name FROM items WHERE order_id = ANY(%%s)\", (list(order_ids),))\n    return cur.fetchall()\n```\n", id)
		case strings.Contains(b, "def register"):
			fmt.Fprintf(&out, "=== FUNCTION %s ===\n```python\ndef register(email):\n    cur = conn.cursor()\n    try:\n        cur.execute(\"INSERT INTO accounts (email) VALUES (%%s)\", (email,))\n        conn.commit()\n    except psycopg2.errors.UniqueViolation:\n        conn.rollback()\n        raise\n    return {\"email\": email}\n```\n", id)
		case strings.Contains(b, "def save_order"):
			fmt.Fprintf(&out, "=== FUNCTION %s ===\n```python\ndef save_order(order_id):\n    cur = conn.cursor()\n    try:\n        cur.execute(\"INSERT INTO orders (id) VALUES (%%s) ON CONFLICT (id) DO NOTHING\", (order_id,))\n        conn.commit()\n    except psycopg2.Error:\n        conn.rollback()\n        raise\n```\n", id)
		}
	}
	return out.String()
}

// all returns every request body the stand-in provider received.
func (p *provider) all() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.bodies...)
}
