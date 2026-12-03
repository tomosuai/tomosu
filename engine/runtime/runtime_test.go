// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package runtime

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/slim/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/slim/otlp/trace/v1"

	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/indexer/python"
	"github.com/tomosuai/tomosu/engine/internal/otlptest"
	"github.com/tomosuai/tomosu/engine/link"
	"github.com/tomosuai/tomosu/engine/rules"
	"github.com/tomosuai/tomosu/engine/telemetry"
)

const app = `from fastapi import FastAPI
app = FastAPI()


@app.post("/checkout")
def checkout():
    return 1


@app.get("/orders")
def orders():
    return []
`

type resolver struct{ e *codestore.Entry }

func (r resolver) Resolve(string, string) codestore.Resolution {
	return codestore.Resolution{Entry: r.e, Match: "version", Factor: 1}
}

type fixed struct {
	checks  []*rules.Check
	version string
}

func (f *fixed) Current() ([]*rules.Check, string) { return f.checks, f.version }

func kv(k, v string) *commonpb.KeyValue       { return otlptest.KV(k, v) }
func iv(k string, v int64) *commonpb.KeyValue { return otlptest.IntKV(k, v) }

// traffic builds n checkout requests (some retrying a failing payment call)
// and n orders requests that each run 21 queries.
func traffic(n int, start time.Time) []otlptest.SpanSpec {
	var out []otlptest.SpanSpec
	for i := 0; i < n; i++ {
		t := start.Add(time.Duration(i) * 200 * time.Millisecond)
		tr, sid := otlptest.ID(16), otlptest.ID(8)
		out = append(out, otlptest.SpanSpec{TraceID: tr, SpanID: sid, Name: "POST /checkout", Kind: tracepb.Span_SPAN_KIND_SERVER, Start: t, Dur: 300 * time.Millisecond,
			Attrs: []*commonpb.KeyValue{kv("http.request.method", "POST"), kv("http.route", "/checkout"), iv("http.response.status_code", 200)}})
		calls := 1
		if i%3 == 0 {
			calls = 2 // first attempt failed, retried at once
		}
		for c := 0; c < calls; c++ {
			status, isErr := int64(200), false
			var exc *otlptest.ExceptionSpec
			if calls == 2 && c == 0 {
				status, isErr = 503, true
				exc = &otlptest.ExceptionSpec{Type: "HTTPError", Message: "503 Service Unavailable",
					Stack: "Traceback (most recent call last):\n  File \"/srv/shop/app.py\", line 7, in checkout\n    return 1\nHTTPError: 503"}
			}
			out = append(out, otlptest.SpanSpec{TraceID: tr, SpanID: otlptest.ID(8), ParentID: sid, Name: "POST", Kind: tracepb.Span_SPAN_KIND_CLIENT,
				Start: t.Add(time.Duration(c*120) * time.Millisecond), Dur: 100 * time.Millisecond, Error: isErr, Exception: exc,
				Attrs: []*commonpb.KeyValue{kv("http.request.method", "POST"), kv("server.address", "payments"), iv("http.response.status_code", status)}})
		}
		tr2, sid2 := otlptest.ID(16), otlptest.ID(8)
		out = append(out, otlptest.SpanSpec{TraceID: tr2, SpanID: sid2, Name: "GET /orders", Kind: tracepb.Span_SPAN_KIND_SERVER, Start: t, Dur: 30 * time.Millisecond,
			Attrs: []*commonpb.KeyValue{kv("http.request.method", "GET"), kv("http.route", "/orders"), iv("http.response.status_code", 200)}})
		for q := 0; q < 21; q++ {
			out = append(out, otlptest.SpanSpec{TraceID: tr2, SpanID: otlptest.ID(8), ParentID: sid2, Name: "SELECT", Kind: tracepb.Span_SPAN_KIND_CLIENT,
				Start: t, Dur: time.Millisecond, Attrs: []*commonpb.KeyValue{kv("db.system", "sqlite"), kv("db.statement", "SELECT sku FROM order_lines WHERE order_id = 7")}})
		}
	}
	return out
}

func setup(t *testing.T) (*graph.Store, *graph.Writer, *fixed) {
	t.Helper()
	ix := python.New()
	f, _ := ix.Index("shop/app.py", []byte(app))
	ix.Close()
	idx := &indexer.Index{Repo: "demo/shop", Commit: "c1", Files: []indexer.File{f}}
	st, err := graph.Open(filepath.Join(t.TempDir(), "g.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := graph.NewWriter(st, resolver{&codestore.Entry{Repo: idx.Repo, Commit: idx.Commit, View: link.NewView(idx)}}, graph.WriterConfig{})
	set, err := rules.LoadPaths("../../rules")
	if err != nil {
		t.Fatal(err)
	}
	return st, w, &fixed{checks: set.Sorted(), version: "test"}
}

func byCheck(fs []finding.Finding) map[string]finding.Finding {
	out := map[string]finding.Finding{}
	for _, f := range fs {
		out[f.CheckID+"@"+f.Evidence[0].Subject] = f
	}
	return out
}

func TestSignalsFireOnLiveDataAndResolve(t *testing.T) {
	st, w, r := setup(t)
	now := time.Now()
	b, _ := telemetry.Decode(telemetry.Traces, otlptest.Traces(otlptest.Res{Service: "shop", Version: "1", Env: "demo"}, traffic(60, now.Add(-2*time.Minute))...), false)
	if err := w.Add(b); err != nil {
		t.Fatal(err)
	}
	if err := w.FlushAll(); err != nil {
		t.Fatal(err)
	}
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	e := New(st, ev, r, Config{ResolveAfter: 2})
	if err := e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	fs, err := e.Findings(Filter{Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	got := byCheck(fs)
	for k := range got {
		t.Log("fired:", k)
	}
	dep, ok := got["R11.dependency-error-share@POST /checkout → POST → payments"]
	if !ok {
		t.Fatalf("dependency error share did not fire")
	}
	if dep.Origin != finding.OriginRuntime || dep.Location.Symbol != "checkout" || dep.Location.File != "shop/app.py" ||
		dep.Evidence[0].Confidence != 0.9 || dep.Evidence[0].LinkMethod != "http-route" {
		t.Errorf("dependency finding %+v", dep)
	}
	// The investigation starts from what the data points at: the
	// handler's link and the exception raised on the failing call.
	if dep.Investigation == nil {
		t.Fatal("no investigation clues")
	}
	kinds := map[string]finding.Clue{}
	for _, c := range dep.Investigation.Clues {
		kinds[c.Kind] = c
	}
	if c := kinds[finding.ClueLinked]; c.Symbol != "checkout" || c.Repo != "demo/shop" || c.Weight != 0.9 {
		t.Errorf("linked clue %+v", c)
	}
	// Messages are redacted at ingest; the frame is linked to its function.
	if c := kinds[finding.ClueException]; c.Symbol != "checkout" || !strings.Contains(c.Detail, "raised HTTPError: <num> Service Unavailable (20 times)") {
		t.Errorf("exception clue %+v (all: %+v)", c, dep.Investigation.Clues)
	}
	if c := kinds[finding.ClueCall]; !strings.Contains(c.Detail, "calls POST → payments: 20 of 80 calls failed") {
		t.Errorf("call clue %+v", c)
	}
	if s := dep.Evidence[0].Stats; s["calls"] != float64(80) || s["share_5xx"] == nil {
		t.Errorf("evidence stats %v", s)
	}
	if _, ok := got["R11.retry-amplification@POST /checkout → POST → payments"]; !ok {
		t.Errorf("retry amplification did not fire")
	}
	n1, ok := got["R08.repeated-query-per-request@GET /orders → SELECT → sqlite"]
	if !ok || n1.Location.Symbol != "orders" {
		t.Errorf("repeated query per request: %+v", n1)
	}
	if _, ok := got["R02.extreme-tail@POST /checkout"]; ok {
		t.Errorf("healthy latency must not fire extreme tail")
	}

	// Nothing new arrives: the window empties and findings resolve after
	// ResolveAfter evaluations.
	e.now = func() time.Time { return now.Add(10 * time.Minute) }
	e.Tick(context.Background())
	if fs, _ := e.Findings(Filter{Status: "active"}); len(fs) == 0 {
		t.Fatal("resolved too early")
	}
	e.Tick(context.Background())
	if fs, _ := e.Findings(Filter{Status: "active"}); len(fs) != 0 {
		t.Fatalf("still active: %d", len(fs))
	}
	if fs, _ := e.Findings(Filter{Status: "resolved"}); len(fs) < 3 {
		t.Fatalf("resolved: %d", len(fs))
	}
}

func TestKillSwitchResolvesAtOnce(t *testing.T) {
	st, w, r := setup(t)
	now := time.Now()
	b, _ := telemetry.Decode(telemetry.Traces, otlptest.Traces(otlptest.Res{Service: "shop", Version: "1", Env: "demo"}, traffic(40, now.Add(-2*time.Minute))...), false)
	w.Add(b)
	w.FlushAll()
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	e := New(st, ev, r, Config{ResolveAfter: 5})
	e.Tick(context.Background())
	before, _ := e.Findings(Filter{Status: "active"})
	// Switch off the dependency-error signal (as a bundle's disabled list does).
	var kept []*rules.Check
	for _, c := range r.checks {
		if c.ID != "R11.dependency-error-share" {
			kept = append(kept, c)
		}
	}
	r.checks = kept
	e.Tick(context.Background())
	after, _ := e.Findings(Filter{Status: "active"})
	for _, f := range after {
		if f.CheckID == "R11.dependency-error-share" {
			t.Fatal("disabled signal still active")
		}
	}
	if len(after) != len(before)-1 {
		t.Fatalf("before %d after %d", len(before), len(after))
	}
}

func TestShadowSignalsAreCountedNotShown(t *testing.T) {
	st, w, r := setup(t)
	now := time.Now()
	b, _ := telemetry.Decode(telemetry.Traces, otlptest.Traces(otlptest.Res{Service: "shop", Version: "1", Env: "demo"}, traffic(40, now.Add(-2*time.Minute))...), false)
	w.Add(b)
	w.FlushAll()
	for _, c := range r.checks {
		if c.ID == "R08.repeated-query-per-request" {
			cp := *c
			cp.Status = rules.StatusShadow
			*c = cp
		}
	}
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	e := New(st, ev, r, Config{})
	e.Tick(context.Background())
	fs, _ := e.Findings(Filter{})
	for _, f := range fs {
		if f.CheckID == "R08.repeated-query-per-request" {
			t.Fatal("shadow signal produced a finding")
		}
	}
	if e.Stats().Shadow["R08.repeated-query-per-request"] == 0 {
		t.Fatal("shadow match not counted")
	}
}
