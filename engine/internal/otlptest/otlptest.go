// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package otlptest builds OTLP export payloads for tests and the simulator.
package otlptest

import (
	"crypto/rand"
	"encoding/hex"
	"time"

	"google.golang.org/protobuf/proto"

	commonpb "go.opentelemetry.io/proto/slim/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/slim/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/slim/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/slim/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/slim/otlp/trace/v1"
)

// Res describes a resource.
type Res struct {
	Service, Version, Env, Cluster, Instance string
}

func (r Res) pb() *resourcepb.Resource {
	var kvs []*commonpb.KeyValue
	for k, v := range map[string]string{"service.name": r.Service, "service.version": r.Version,
		"deployment.environment.name": r.Env, "k8s.cluster.name": r.Cluster, "service.instance.id": r.Instance,
		"telemetry.sdk.language": "python"} {
		if v != "" {
			kvs = append(kvs, KV(k, v))
		}
	}
	return &resourcepb.Resource{Attributes: kvs}
}

// KV is a string attribute.
func KV(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}}
}

// IntKV is an integer attribute.
func IntKV(k string, v int64) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: v}}}
}

// ID returns n random bytes.
func ID(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

// Hex returns the hex form of an id.
func Hex(b []byte) string { return hex.EncodeToString(b) }

// SpanSpec describes a span.
type SpanSpec struct {
	TraceID, SpanID, ParentID []byte
	Name                      string
	Kind                      tracepb.Span_SpanKind
	Start                     time.Time
	Dur                       time.Duration
	Error                     bool
	Status                    string
	Attrs                     []*commonpb.KeyValue
	Exception                 *ExceptionSpec
}

// ExceptionSpec is an exception event.
type ExceptionSpec struct{ Type, Message, Stack string }

// Traces encodes one resource's spans as an ExportTraceServiceRequest.
func Traces(r Res, spans ...SpanSpec) []byte {
	return ScopedTraces(r, "", spans...)
}

// ScopedTraces is Traces with the spans' instrumentation scope named.
func ScopedTraces(r Res, scope string, spans ...SpanSpec) []byte {
	var out []*tracepb.Span
	for _, s := range spans {
		if s.TraceID == nil {
			s.TraceID = ID(16)
		}
		if s.SpanID == nil {
			s.SpanID = ID(8)
		}
		if s.Start.IsZero() {
			s.Start = time.Now().Add(-s.Dur)
		}
		sp := &tracepb.Span{TraceId: s.TraceID, SpanId: s.SpanID, ParentSpanId: s.ParentID, Name: s.Name, Kind: s.Kind,
			StartTimeUnixNano: uint64(s.Start.UnixNano()), EndTimeUnixNano: uint64(s.Start.Add(s.Dur).UnixNano()),
			Attributes: s.Attrs}
		if s.Error {
			sp.Status = &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR, Message: s.Status}
		}
		if e := s.Exception; e != nil {
			sp.Events = append(sp.Events, &tracepb.Span_Event{Name: "exception", TimeUnixNano: sp.EndTimeUnixNano,
				Attributes: []*commonpb.KeyValue{KV("exception.type", e.Type), KV("exception.message", e.Message), KV("exception.stacktrace", e.Stack)}})
		}
		out = append(out, sp)
	}
	b, _ := proto.Marshal(&tracepb.TracesData{ResourceSpans: []*tracepb.ResourceSpans{{Resource: r.pb(), ScopeSpans: []*tracepb.ScopeSpans{{Scope: &commonpb.InstrumentationScope{Name: scope}, Spans: out}}}}})
	return b
}

// LogSpec describes a log record.
type LogSpec struct {
	Time     time.Time
	Severity logspb.SeverityNumber
	Body     string
	TraceID  []byte
	SpanID   []byte
	Attrs    []*commonpb.KeyValue
}

// Logs encodes one resource's log records.
func Logs(r Res, logs ...LogSpec) []byte {
	var out []*logspb.LogRecord
	for _, l := range logs {
		if l.Time.IsZero() {
			l.Time = time.Now()
		}
		out = append(out, &logspb.LogRecord{TimeUnixNano: uint64(l.Time.UnixNano()), SeverityNumber: l.Severity,
			Body: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: l.Body}}, TraceId: l.TraceID, SpanId: l.SpanID, Attributes: l.Attrs})
	}
	b, _ := proto.Marshal(&logspb.LogsData{ResourceLogs: []*logspb.ResourceLogs{{Resource: r.pb(), ScopeLogs: []*logspb.ScopeLogs{{LogRecords: out}}}}})
	return b
}

// Gauge encodes one gauge value.
func Gauge(r Res, name, unit string, v float64) []byte {
	m := &metricspb.Metric{Name: name, Unit: unit, Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{DataPoints: []*metricspb.NumberDataPoint{
		{TimeUnixNano: uint64(time.Now().UnixNano()), Value: &metricspb.NumberDataPoint_AsDouble{AsDouble: v}}}}}}
	b, _ := proto.Marshal(&metricspb.MetricsData{ResourceMetrics: []*metricspb.ResourceMetrics{{Resource: r.pb(), ScopeMetrics: []*metricspb.ScopeMetrics{{Metrics: []*metricspb.Metric{m}}}}}})
	return b
}

// PyStack is a Python traceback through the given file and function.
func PyStack(file string, line int, fn string) string {
	return "Traceback (most recent call last):\n" +
		"  File \"/usr/local/lib/python3.12/site-packages/starlette/routing.py\", line 74, in app\n    await f()\n" +
		"  File \"" + file + "\", line " + itoa(line) + ", in " + fn + "\n    resp = requests.post(url)\n" +
		"  File \"/usr/local/lib/python3.12/site-packages/requests/api.py\", line 115, in post\n    return request(\"post\", url)\n" +
		"requests.exceptions.ConnectTimeout: connection to 10.0.0.7 timed out\n"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s
}
