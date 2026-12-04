// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package telemetry_test

import (
	"strings"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/slim/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/slim/otlp/logs/v1"
	tracepb "go.opentelemetry.io/proto/slim/otlp/trace/v1"

	"github.com/tomosuai/tomosu/engine/internal/otlptest"
	"github.com/tomosuai/tomosu/engine/telemetry"
)

var res = otlptest.Res{Service: "shop", Version: "abc1234", Env: "prod", Cluster: "eu1", Instance: "shop-7d9"}

func TestDecodeTracesKeepsOnlyAllowlistedRedactedAttributes(t *testing.T) {
	body := otlptest.Traces(res, otlptest.SpanSpec{
		Name: "POST /checkout", Kind: tracepb.Span_SPAN_KIND_SERVER, Dur: 1500 * time.Millisecond, Error: true,
		Status: "card 4111111111111111 declined for jane@x.com",
		Attrs: []*commonpb.KeyValue{
			otlptest.KV("http.route", "/checkout"), otlptest.KV("http.request.method", "POST"),
			otlptest.IntKV("http.response.status_code", 502),
			otlptest.KV("url.full", "https://shop/checkout?email=jane@x.com"),
			otlptest.KV("db.statement", "SELECT * FROM users WHERE email='jane@x.com'"),
			otlptest.KV("gen_ai.prompt", "my secret medical question"),
			otlptest.KV("http.request.header.authorization", "Bearer abc"),
			otlptest.KV("enduser.id", "jane"),
		},
		Exception: &otlptest.ExceptionSpec{Type: "requests.exceptions.ConnectTimeout", Message: "timeout talking to 10.0.0.7 for jane@x.com",
			Stack: otlptest.PyStack("/app/shop/app.py", 42, "checkout")},
	})
	b, err := telemetry.Decode(telemetry.Traces, body, false)
	if err != nil {
		t.Fatal(err)
	}
	s := b.Spans[0]
	if s.Res.Service != "shop" || s.Res.Version != "abc1234" || s.Res.Env != "prod" || s.Res.Cluster != "eu1" || s.Res.Instance != "shop-7d9" {
		t.Errorf("resource %+v", s.Res)
	}
	if s.Kind != "server" || !s.Error || s.DurMs < 1499 || s.Attr("http.route") != "/checkout" || s.Attr("http.response.status_code") != "502" {
		t.Errorf("span %+v", s)
	}
	if s.Attrs["url.full"] != "https://shop/checkout" || !strings.Contains(s.Attrs["db.statement"], "email=?") {
		t.Errorf("redaction %v", s.Attrs)
	}
	for _, k := range []string{"gen_ai.prompt", "http.request.header.authorization", "enduser.id"} {
		if _, ok := s.Attrs[k]; ok {
			t.Errorf("%s must be dropped", k)
		}
	}
	all := s.StatusMsg + s.Exceptions[0].Message
	for _, leak := range []string{"jane", "4111", "10.0.0.7"} {
		if strings.Contains(all, leak) {
			t.Errorf("leak %q in %q", leak, all)
		}
	}
	fr := s.Exceptions[0].Frames
	if len(fr) != 3 || fr[1].File != "/app/shop/app.py" || fr[1].Line != 42 || fr[1].Function != "checkout" {
		t.Errorf("frames %+v", fr)
	}
}

func TestDecodeLogsAndJSON(t *testing.T) {
	body := otlptest.Logs(res, otlptest.LogSpec{Severity: logspb.SeverityNumber_SEVERITY_NUMBER_ERROR, Body: "charge failed for order 991 user bob@y.org",
		TraceID: otlptest.ID(16), Attrs: []*commonpb.KeyValue{otlptest.KV("code.filepath", "/app/shop/app.py"), otlptest.KV("code.function", "checkout"), otlptest.IntKV("code.lineno", 57)}})
	b, err := telemetry.Decode(telemetry.Logs, body, false)
	if err != nil {
		t.Fatal(err)
	}
	l := b.Logs[0]
	if l.Template != "charge failed for order <num> user <email>" || l.Severity != 17 || l.Code.Function != "checkout" || l.Code.Line != 57 || l.TraceID == "" {
		t.Fatalf("log %+v", l)
	}
	js := `{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"api"}}]},
	  "scopeSpans":[{"spans":[{"traceId":"5b8efff798038103d269b633813fc60c","spanId":"eee19b7ec3c1b174","name":"GET /x","kind":2,
	  "startTimeUnixNano":"1700000000000000000","endTimeUnixNano":"1700000000250000000"}]}]}]}`
	b, err = telemetry.Decode(telemetry.Traces, []byte(js), true)
	if err != nil {
		t.Fatal(err)
	}
	if s := b.Spans[0]; s.TraceID != "5b8efff798038103d269b633813fc60c" || s.SpanID != "eee19b7ec3c1b174" || s.Kind != "server" || s.DurMs != 250 {
		t.Fatalf("json span %+v", s)
	}
}

func TestSplitKeepsErrorsSeparate(t *testing.T) {
	b := &telemetry.Batch{Spans: []telemetry.Span{{Error: true}, {DurMs: 5}, {DurMs: 5000}}, Logs: []telemetry.Log{{Severity: 9}, {Severity: 17}}}
	p, n := b.Split()
	if len(p.Spans) != 2 || len(n.Spans) != 1 || len(p.Logs) != 1 || len(n.Logs) != 1 {
		t.Fatalf("split %d/%d %d/%d", len(p.Spans), len(n.Spans), len(p.Logs), len(n.Logs))
	}
}

func TestGenAIEventBodiesAreNeverKept(t *testing.T) {
	body := otlptest.Logs(res, otlptest.LogSpec{Severity: logspb.SeverityNumber_SEVERITY_NUMBER_INFO,
		Body:  "my private medical question about insulin",
		Attrs: []*commonpb.KeyValue{otlptest.KV("event.name", "gen_ai.user.message"), otlptest.KV("gen_ai.system", "openai")}})
	b, err := telemetry.Decode(telemetry.Logs, body, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := b.Logs[0].Template; got != "event gen_ai.user.message" {
		t.Fatalf("template %q", got)
	}
}

func TestDecodeTracesKeepsTheInstrumentationScope(t *testing.T) {
	body := otlptest.ScopedTraces(res, "litellm", otlptest.SpanSpec{Name: "chat support-model", Kind: tracepb.Span_SPAN_KIND_CLIENT, Dur: time.Second})
	b, err := telemetry.Decode(telemetry.Traces, body, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := b.Spans[0].Scope; got != "litellm" {
		t.Errorf("scope %q, want litellm", got)
	}
}
