// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/slim/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/slim/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/slim/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/slim/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/slim/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/internal/otlptest"
)

// More kinds of production problem end to end, with model assist off:
//
//	GET  /quote     gRPC calls hit their deadline     -> E05 rule, Pre-merge + Runtime
//	POST /summary   the AI provider answers 429       -> E18 rule, Pre-merge + Runtime
//	orders consumer messages fail                     -> R09.consumer-failing, linked by code.* attributes
//	POST /refund    "retries exhausted" error logs    -> R16 signal linked to the log statement
//	memory climbs for half an hour                    -> R05.memory-climb, Runtime, saying why no agent looked
func TestRuntimePipelineMoreSignals(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the engine for a few seconds")
	}
	src := t.TempDir()
	code, err := os.ReadFile(filepath.Join("testdata", "pipeline2", "app.py"))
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
	t.Setenv(brand.Env("LLM_ENABLED"), "false")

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

	res := otlptest.Res{Service: "shop", Version: "v1", Env: "test", Instance: "shop-1"}
	post := func(path string, body []byte) {
		t.Helper()
		resp, err := http.Post("http://127.0.0.1:"+hp+path, "application/x-protobuf", bytes.NewReader(body))
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("export %s: %v %v", path, err, resp)
		}
	}
	server := func(route, method string, tr, id []byte, start time.Time) otlptest.SpanSpec {
		return otlptest.SpanSpec{TraceID: tr, SpanID: id, Name: method + " " + route, Kind: tracepb.Span_SPAN_KIND_SERVER, Start: start, Dur: 50 * time.Millisecond,
			Attrs: []*commonpb.KeyValue{otlptest.KV("http.request.method", method), otlptest.KV("http.route", route)}}
	}
	now := time.Now().Add(-2 * time.Minute)
	var spans []otlptest.SpanSpec
	for i := 0; i < 24; i++ {
		start := now.Add(time.Duration(i) * time.Second)
		// GET /quote: one gRPC call each, a third hit DEADLINE_EXCEEDED (4).
		tr, sid := otlptest.ID(16), otlptest.ID(8)
		spans = append(spans, server("/quote", "GET", tr, sid, start))
		g := otlptest.SpanSpec{TraceID: tr, ParentID: sid, Name: "quotes.Quotes/GetQuote", Kind: tracepb.Span_SPAN_KIND_CLIENT, Start: start.Add(time.Millisecond), Dur: 30 * time.Millisecond,
			Attrs: []*commonpb.KeyValue{otlptest.KV("rpc.system", "grpc"), otlptest.KV("rpc.service", "quotes.Quotes"), otlptest.KV("rpc.method", "GetQuote")}}
		if i%3 == 0 {
			g.Error = true
			g.Attrs = append(g.Attrs, otlptest.IntKV("rpc.grpc.status_code", 4))
		}
		spans = append(spans, g)
		// POST /summary: one model call each, a third throttled.
		tr, sid = otlptest.ID(16), otlptest.ID(8)
		spans = append(spans, server("/summary", "POST", tr, sid, start))
		m := otlptest.SpanSpec{TraceID: tr, ParentID: sid, Name: "chat m", Kind: tracepb.Span_SPAN_KIND_CLIENT, Start: start.Add(time.Millisecond), Dur: 200 * time.Millisecond,
			Attrs: []*commonpb.KeyValue{otlptest.KV("gen_ai.system", "openai"), otlptest.KV("gen_ai.operation.name", "chat"), otlptest.KV("server.address", "api.openai.com")}}
		if i%3 == 0 {
			m.Error = true
			m.Attrs = append(m.Attrs, otlptest.IntKV("http.response.status_code", 429))
			m.Exception = &otlptest.ExceptionSpec{Type: "openai.RateLimitError", Message: "Rate limit reached"}
		}
		spans = append(spans, m)
		// The orders consumer: half its messages fail. code.* attributes
		// say which function handles them.
		c := otlptest.SpanSpec{TraceID: otlptest.ID(16), SpanID: otlptest.ID(8), Name: "orders process", Kind: tracepb.Span_SPAN_KIND_CONSUMER, Start: start, Dur: 20 * time.Millisecond,
			Attrs: []*commonpb.KeyValue{otlptest.KV("messaging.system", "kafka"), otlptest.KV("messaging.destination.name", "orders"), otlptest.KV("messaging.operation.type", "process"),
				otlptest.KV("code.function.name", "bill_orders"), otlptest.KV("code.file.path", "app.py")}}
		if i%2 == 0 {
			c.Error, c.Exception = true, &otlptest.ExceptionSpec{Type: "ValueError", Message: "bad order"}
		}
		spans = append(spans, c)
	}
	post("/v1/traces", otlptest.Traces(res, spans...))
	// POST /refund: error logs saying retries were exhausted.
	var logs []otlptest.LogSpec
	for i := 0; i < 6; i++ {
		logs = append(logs, otlptest.LogSpec{Time: now.Add(time.Duration(i) * time.Second), Severity: logspb.SeverityNumber_SEVERITY_NUMBER_ERROR,
			Body: "refund retries exhausted after 3 attempts for order o-" + string(rune('a'+i))})
	}
	post("/v1/logs", otlptest.Logs(res, logs...))
	// Memory used climbs steadily for half an hour.
	var pts []*metricspb.NumberDataPoint
	start := time.Now().Add(-29 * time.Minute)
	for i := 0; i < 30; i++ {
		pts = append(pts, &metricspb.NumberDataPoint{TimeUnixNano: uint64(start.Add(time.Duration(i) * time.Minute).UnixNano()),
			Value: &metricspb.NumberDataPoint_AsDouble{AsDouble: float64(200+i*20) * 1e6}})
	}
	mb, _ := proto.Marshal(&metricspb.MetricsData{ResourceMetrics: []*metricspb.ResourceMetrics{{
		Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{otlptest.KV("service.name", "shop"), otlptest.KV("service.version", "v1"),
			otlptest.KV("deployment.environment.name", "test"), otlptest.KV("service.instance.id", "shop-1")}},
		ScopeMetrics: []*metricspb.ScopeMetrics{{Metrics: []*metricspb.Metric{{Name: "process.memory.usage", Unit: "By",
			Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{DataPoints: pts}}}}}}}}})
	post("/v1/metrics", mb)

	type item struct {
		ID       string
		CheckID  string `json:"check_id"`
		Origin   string
		Location struct{ Symbol string }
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
	hasSignal := func(it item, prefix string) bool {
		for _, e := range it.Evidence {
			if strings.HasPrefix(e.SignalID, prefix) {
				return true
			}
		}
		if it.Investigation != nil {
			for _, s := range it.Investigation.Signals {
				if strings.HasPrefix(s, prefix) {
					return true
				}
			}
		}
		return false
	}
	type expect struct {
		what string
		ok   func(item) bool
	}
	expects := []expect{
		{"gRPC deadlines routed to the E05 rule", func(i item) bool {
			return strings.HasPrefix(i.CheckID, "E05.grpc-deadline-exceeded.pre-merge") && i.Origin == "pre-merge+runtime" && hasSignal(i, "E05.grpc-deadline-exceeded")
		}},
		{"AI provider 429s routed to the E18 rule", func(i item) bool {
			return strings.HasPrefix(i.CheckID, "E18.openai-429-rate.pre-merge") && i.Origin == "pre-merge+runtime" && hasSignal(i, "E18.openai-429-rate")
		}},
		{"the failing consumer routed to the queue rule in bill_orders", func(i item) bool {
			return i.CheckID == "12.ack-before-work-done" && i.Origin == "pre-merge+runtime" && hasSignal(i, "R09.consumer-failing")
		}},
		{"the retries-exhausted logs linked to refund", func(i item) bool {
			return hasSignal(i, "R16.retries-exhausted") && i.Location.Symbol == "refund"
		}},
		{"the memory climb, saying why no agent looked", func(i item) bool {
			return i.CheckID == "R05.memory-climb" && i.Origin == "runtime" && i.Investigation != nil && strings.Contains(i.Investigation.Agent, "did not look")
		}},
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		fs := list()
		var missing []string
		for _, e := range expects {
			found := false
			for _, f := range fs {
				found = found || e.ok(f)
			}
			if !found {
				missing = append(missing, e.what)
			}
		}
		if len(missing) == 0 {
			break
		}
		if time.Now().After(deadline) {
			js, _ := json.MarshalIndent(fs, "", "  ")
			t.Fatalf("missing: %s\nfindings:\n%s\nengine log:\n%s", strings.Join(missing, "; "), js, errw.String())
		}
		time.Sleep(500 * time.Millisecond)
	}
	// No production problem was pinned on an unrelated rule.
	for _, f := range list() {
		for _, sig := range []string{"E05.", "E18.", "R09.", "R16."} {
			if hasSignal(f, sig) && f.Origin == "pre-merge+runtime" && !related(f.CheckID, sig) {
				t.Errorf("%s took the %s signal", f.CheckID, sig)
			}
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// related says whether a rule may explain a signal of this family here.
func related(check, sig string) bool {
	switch sig {
	case "E05.":
		return strings.HasPrefix(check, "E05.") || strings.HasPrefix(check, "01.") || strings.HasPrefix(check, "17.") || strings.HasPrefix(check, "22.")
	case "E18.":
		return strings.HasPrefix(check, "E18.") || strings.HasPrefix(check, "A04.") || strings.HasPrefix(check, "A21.") || strings.HasPrefix(check, "17.") || strings.HasPrefix(check, "22.") || strings.HasPrefix(check, "01.")
	case "R09.":
		return strings.HasPrefix(check, "12.") || strings.HasPrefix(check, "22.")
	case "R16.":
		return strings.HasPrefix(check, "21.") || strings.HasPrefix(check, "10.") || strings.HasPrefix(check, "R16")
	}
	return false
}
