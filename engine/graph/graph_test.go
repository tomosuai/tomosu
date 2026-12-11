// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/slim/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/slim/otlp/logs/v1"
	tracepb "go.opentelemetry.io/proto/slim/otlp/trace/v1"

	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/indexer/python"
	"github.com/tomosuai/tomosu/engine/internal/otlptest"
	"github.com/tomosuai/tomosu/engine/link"
	"github.com/tomosuai/tomosu/engine/telemetry"
)

const shop = `import logging
import requests
from fastapi import FastAPI

app = FastAPI()
log = logging.getLogger(__name__)


@app.post("/checkout")
def checkout(order: dict):
    log.info("checkout started for %s items", len(order))
    return charge(order)


def charge(order):
    try:
        return requests.post("https://payments/charge", json=order).json()
    except Exception:
        log.error("payment provider failed after %d attempts", 3)
        raise


@app.get("/orders/{order_id}")
def get_order(order_id: int):
    return {"id": order_id}
`

type fixedResolver struct{ entry *codestore.Entry }

func (f fixedResolver) Resolve(service, version string) codestore.Resolution {
	if service != "shop" {
		return codestore.Resolution{Reason: "no code index for service " + service}
	}
	if version == "abc1234" {
		return codestore.Resolution{Entry: f.entry, Match: "commit", Factor: 1}
	}
	return codestore.Resolution{Entry: f.entry, Match: "latest", Factor: 0.7, Reason: "service.version matches no indexed commit"}
}

func setup(t *testing.T) (*Store, *Writer, string) {
	t.Helper()
	ix := python.New()
	f, _ := ix.Index("shop/app.py", []byte(shop))
	ix.Close()
	idx := &indexer.Index{Repo: "github.com/acme/shop", Commit: "abc1234def", Files: []indexer.File{f}}
	dbPath := filepath.Join(t.TempDir(), "graph.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := NewWriter(st, fixedResolver{&codestore.Entry{Repo: idx.Repo, Commit: idx.Commit, View: link.NewView(idx)}}, WriterConfig{SampleOneIn: 1})
	return st, w, dbPath
}

func add(t *testing.T, w *Writer, sig telemetry.Signal, body []byte) {
	t.Helper()
	b, err := telemetry.Decode(sig, body, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Add(b); err != nil {
		t.Fatal(err)
	}
}

func server(route string, dur time.Duration, status int64, err bool) otlptest.SpanSpec {
	method := "POST"
	if strings.HasPrefix(route, "/orders") {
		method = "GET"
	}
	return otlptest.SpanSpec{Name: method + " " + route, Kind: tracepb.Span_SPAN_KIND_SERVER, Dur: dur, Error: err,
		Attrs: []*commonpb.KeyValue{otlptest.KV("http.request.method", method), otlptest.KV("http.route", route),
			otlptest.IntKV("http.response.status_code", status)}}
}

func TestEndToEndLinkingAndStats(t *testing.T) {
	st, w, dbPath := setup(t)
	prod := otlptest.Res{Service: "shop", Version: "abc1234", Env: "prod", Cluster: "eu1", Instance: "shop-1"}

	var spans []otlptest.SpanSpec
	for i := 0; i < 40; i++ {
		spans = append(spans, server("/checkout", 80*time.Millisecond, 200, false))
	}
	failing := server("/checkout", 2*time.Second, 502, true)
	failing.Exception = &otlptest.ExceptionSpec{Type: "requests.exceptions.ConnectTimeout", Message: "timeout for alice@example.com",
		Stack: otlptest.PyStack("/app/shop/app.py", 17, "charge")}
	spans = append(spans, failing)
	spans = append(spans, server("/orders/{order_id}", 5*time.Millisecond, 200, false))
	client := otlptest.SpanSpec{Name: "POST", Kind: tracepb.Span_SPAN_KIND_CLIENT, Dur: 70 * time.Millisecond,
		Attrs: []*commonpb.KeyValue{otlptest.KV("http.request.method", "POST"), otlptest.KV("server.address", "payments"),
			otlptest.KV("url.full", "https://payments/charge?card=4111111111111111")}}
	spans = append(spans, client)
	body := otlptest.Traces(prod, spans...)
	add(t, w, telemetry.Traces, body)
	add(t, w, telemetry.Traces, body) // exported twice by two collectors

	add(t, w, telemetry.Logs, otlptest.Logs(prod,
		otlptest.LogSpec{Severity: logspb.SeverityNumber_SEVERITY_NUMBER_ERROR, Body: "payment provider failed after 3 attempts", TraceID: otlptest.ID(16)},
		otlptest.LogSpec{Severity: logspb.SeverityNumber_SEVERITY_NUMBER_INFO, Body: "checkout started for 4 items for bob@example.com",
			Attrs: []*commonpb.KeyValue{otlptest.KV("code.filepath", "/app/shop/app.py"), otlptest.KV("code.function", "checkout"), otlptest.IntKV("code.lineno", 11)}},
	))
	add(t, w, telemetry.Metrics, otlptest.Gauge(prod, "process.memory.usage", "By", 123456))

	// Same service name in another environment, an unindexed service, and
	// a version that matches no indexed commit.
	add(t, w, telemetry.Traces, otlptest.Traces(otlptest.Res{Service: "shop", Version: "abc1234", Env: "staging"}, server("/checkout", 10*time.Millisecond, 200, false)))
	add(t, w, telemetry.Traces, otlptest.Traces(otlptest.Res{Service: "payments", Version: "9", Env: "prod"}, server("/charge", 10*time.Millisecond, 200, false)))
	add(t, w, telemetry.Traces, otlptest.Traces(otlptest.Res{Service: "shop", Version: "latest", Env: "canary"}, server("/checkout", 10*time.Millisecond, 200, false)))
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if ws := w.Stats(); ws.Duplicates != 43 {
		t.Errorf("duplicates %d, want 43", ws.Duplicates)
	}

	now := time.Now()
	svcs, err := st.Services(time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]ServiceSummary{}
	for _, s := range svcs {
		byKey[s.Env+"/"+s.Name] = s
	}
	if len(svcs) != 4 || byKey["prod/shop"].ID == byKey["staging/shop"].ID {
		t.Fatalf("services %+v", svcs)
	}
	p := byKey["prod/shop"]
	if p.Requests != 42 || p.Errors != 1 || p.Endpoints != 2 || p.LinkedEndpoints != 2 || p.Instances != 1 {
		t.Errorf("prod/shop summary %+v", p)
	}
	// Log lines by level, over the same window as the requests.
	if p.LogError != 1 || p.LogInfo != 1 || p.LogWarn != 0 {
		t.Errorf("log lines by level: info %d warn %d error %d", p.LogInfo, p.LogWarn, p.LogError)
	}
	if later, err := st.Services(time.Hour, now.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	} else {
		for _, s := range later {
			if s.Env+"/"+s.Name == "prod/shop" && (s.LogInfo != 0 || s.LogError != 0 || s.Requests != 0) {
				t.Errorf("logs and requests older than the window must not count: %+v", s)
			}
		}
	}

	d, err := st.Service(p.ID, time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	ep := map[string]OpView{}
	for _, o := range d.Endpoints {
		ep[o.Name] = o
	}
	co := ep["POST /checkout"]
	if co.Count != 41 || co.Errors != 1 || co.Link == nil || co.Link.Symbol != "checkout" || co.Link.Method != link.HTTPRoute || co.Link.Confidence != 0.9 {
		t.Errorf("checkout endpoint %+v link %+v", co, co.Link)
	}
	if co.P50Ms != 100 || co.P99Ms < 1000 || co.Codes["5xx"] != 1 || co.Codes["502"] != 1 {
		t.Errorf("checkout stats p50 %v p99 %v codes %v", co.P50Ms, co.P99Ms, co.Codes)
	}
	if ord := ep["GET /orders/{order_id}"]; ord.Link == nil || ord.Link.Symbol != "get_order" {
		t.Errorf("orders link %+v", ord.Link)
	}
	if len(d.Dependencies) != 1 || d.Dependencies[0].Peer != "payments" || d.Dependencies[0].Name != "POST" {
		t.Errorf("dependencies %+v", d.Dependencies)
	}
	if len(d.Exceptions) != 1 || d.Exceptions[0].Link == nil || d.Exceptions[0].Link.Symbol != "charge" || d.Exceptions[0].Link.Method != link.StackTrace {
		t.Errorf("exceptions %+v", d.Exceptions)
	}
	logs := map[string]LogView{}
	for _, l := range d.Logs {
		logs[l.Template] = l
	}
	if l := logs["payment provider failed after <num> attempts"]; l.Link == nil || l.Link.Method != link.LogTemplate || l.Link.Line != 19 {
		t.Errorf("template-linked log %+v", l.Link)
	}
	if l := logs["checkout started for <num> items for <email>"]; l.Link == nil || l.Link.Method != link.LogAttributes || l.Link.Symbol != "checkout" {
		t.Errorf("attribute-linked log %+v", l.Link)
	}
	if len(d.Metrics) != 1 || d.Metrics[0].Last != 123456 {
		t.Errorf("metrics %+v", d.Metrics)
	}

	// Unindexed service: nothing linked, never guessed.
	pd, _ := st.Service(byKey["prod/payments"].ID, time.Hour, now)
	if pd.Endpoints[0].Link != nil {
		t.Errorf("unindexed service was linked: %+v", pd.Endpoints[0].Link)
	}
	// Unmatched version: linked, with lower confidence and a reason.
	cd, _ := st.Service(byKey["canary/shop"].ID, time.Hour, now)
	if l := cd.Endpoints[0].Link; l == nil || l.Confidence != 0.63 || !strings.Contains(l.Detail, "matches no indexed commit") {
		t.Errorf("canary link %+v", l)
	}

	// Privacy: no personal or payment data anywhere in the database files.
	st.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	for _, f := range []string{dbPath, dbPath + "-wal"} {
		raw, _ := os.ReadFile(f)
		for _, leak := range []string{"alice@example.com", "bob@example.com", "4111111111111111"} {
			if bytes.Contains(raw, []byte(leak)) {
				t.Errorf("%s contains %q", filepath.Base(f), leak)
			}
		}
	}

	// Restart: data and links survive.
	st.Close()
	st2, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	d2, err := st2.Service(p.ID, time.Hour, now)
	if err != nil || len(d2.Endpoints) != 2 || d2.Endpoints[0].Link == nil {
		t.Fatalf("after restart: %v %+v", err, d2)
	}
}

func TestKeepsErrorsAndSamplesNormalTraffic(t *testing.T) {
	st, w, _ := setup(t)
	w.cfg.SampleOneIn = 1000
	res := otlptest.Res{Service: "shop", Version: "abc1234", Env: "prod"}
	var spans []otlptest.SpanSpec
	for i := 0; i < 200; i++ {
		spans = append(spans, server("/orders/{order_id}", 3*time.Millisecond, 200, false))
	}
	spans = append(spans, server("/checkout", 2*time.Second, 200, false), server("/checkout", 20*time.Millisecond, 500, true))
	add(t, w, telemetry.Traces, otlptest.Traces(res, spans...))
	w.Flush()
	var kept, errs, slow int
	st.db.QueryRow(`SELECT count(*), sum(reason='error'), sum(reason='slow') FROM spans`).Scan(&kept, &errs, &slow)
	if errs != 1 || slow != 1 || kept > 5 {
		t.Fatalf("kept %d (errors %d, slow %d)", kept, errs, slow)
	}
	var count int64
	st.db.QueryRow(`SELECT sum(count) FROM op_minutes`).Scan(&count)
	if count != 202 {
		t.Fatalf("aggregates must count every span: %d", count)
	}
}

func TestPrune(t *testing.T) {
	st, w, _ := setup(t)
	add(t, w, telemetry.Traces, otlptest.Traces(otlptest.Res{Service: "shop", Env: "prod"}, server("/checkout", time.Millisecond, 500, true)))
	w.Flush()
	if err := st.Prune(time.Now().Add(48*time.Hour), 24*time.Hour, 7*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	var n int
	st.db.QueryRow(`SELECT count(*) FROM spans`).Scan(&n)
	if n != 0 {
		t.Fatalf("detail not pruned: %d", n)
	}
	st.db.QueryRow(`SELECT count(*) FROM op_minutes`).Scan(&n)
	if n != 1 {
		t.Fatalf("aggregates pruned too early: %d", n)
	}
}

// linksOf counts the code links of one version of shop.
func linksOf(t *testing.T, st *Store, version string) int {
	t.Helper()
	var n int
	if err := st.db.QueryRow(`SELECT count(*) FROM links WHERE version = ?`, version).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A version no instance has run for the aggregates window loses its
// instances and code links; a version still running keeps every link, so
// production stays linked to code.
func TestPruneDropsOnlyIdleVersions(t *testing.T) {
	st, w, _ := setup(t)
	running := otlptest.Res{Service: "shop", Version: "abc1234", Env: "prod", Instance: "shop-2"}
	old := otlptest.Res{Service: "shop", Version: "0ld0001", Env: "prod", Instance: "shop-1"}
	add(t, w, telemetry.Traces, otlptest.Traces(running, server("/checkout", 80*time.Millisecond, 200, false)))
	add(t, w, telemetry.Traces, otlptest.Traces(old, server("/checkout", 80*time.Millisecond, 200, false)))
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if linksOf(t, st, "abc1234") == 0 || linksOf(t, st, "0ld0001") == 0 {
		t.Fatalf("setup: both versions should be linked (running %d, old %d)", linksOf(t, st, "abc1234"), linksOf(t, st, "0ld0001"))
	}
	// The old version was last seen 8 days ago; the running one just now.
	eightDays := time.Now().Add(-8 * 24 * time.Hour).UnixMilli()
	if _, err := st.db.Exec(`UPDATE instances SET last_seen = ? WHERE version = '0ld0001'`, eightDays); err != nil {
		t.Fatal(err)
	}
	var told []VersionKey
	st.OnIdleVersions(func(vs []VersionKey) { told = append(told, vs...) })

	if err := st.Prune(time.Now(), 24*time.Hour, 7*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if n := linksOf(t, st, "abc1234"); n == 0 {
		t.Fatal("the running version lost its code links")
	}
	if n := linksOf(t, st, "0ld0001"); n != 0 {
		t.Fatalf("the idle version kept %d links", n)
	}
	var inst int
	st.db.QueryRow(`SELECT count(*) FROM instances WHERE version = '0ld0001'`).Scan(&inst)
	if inst != 0 {
		t.Fatalf("idle instance kept: %d", inst)
	}
	if len(told) != 1 || told[0].Version != "0ld0001" {
		t.Fatalf("store told %v, want only the idle version", told)
	}
	// Services, operations and log templates stay: the writer refers to them by id.
	var svcs, ops int
	st.db.QueryRow(`SELECT count(*) FROM services`).Scan(&svcs)
	st.db.QueryRow(`SELECT count(*) FROM operations`).Scan(&ops)
	if svcs == 0 || ops == 0 {
		t.Fatalf("services %d, operations %d: must not be pruned", svcs, ops)
	}
}

// A version whose links were pruned and that runs again (a rollback, say)
// is linked again: the writer forgets what it knew about it.
func TestPrunedVersionIsLinkedAgainWhenItReturns(t *testing.T) {
	st, w, _ := setup(t)
	old := otlptest.Res{Service: "shop", Version: "0ld0001", Env: "prod", Instance: "shop-1"}
	add(t, w, telemetry.Traces, otlptest.Traces(old, server("/checkout", 80*time.Millisecond, 200, false)))
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	before := linksOf(t, st, "0ld0001")
	if before == 0 {
		t.Fatal("setup: no links")
	}
	if _, err := st.db.Exec(`UPDATE instances SET last_seen = ?`, time.Now().Add(-8*24*time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := st.Prune(time.Now(), 24*time.Hour, 7*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if n := linksOf(t, st, "0ld0001"); n != 0 {
		t.Fatalf("not pruned: %d", n)
	}
	w.Flush() // the writer drops its record of the pruned version
	add(t, w, telemetry.Traces, otlptest.Traces(old, server("/checkout", 80*time.Millisecond, 200, false)))
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if n := linksOf(t, st, "0ld0001"); n != before {
		t.Fatalf("returning version has %d links, want %d again", n, before)
	}
}

// The store is in incremental auto-vacuum mode, so pruning shrinks the file.
func TestStoreGivesSpaceBack(t *testing.T) {
	st, _, _ := setup(t)
	var mode int
	if err := st.db.QueryRow(`PRAGMA auto_vacuum`).Scan(&mode); err != nil || mode != 2 {
		t.Fatalf("auto_vacuum = %d, %v; want 2 (incremental)", mode, err)
	}
}
