// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package telemetry

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	commonpb "go.opentelemetry.io/proto/slim/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/slim/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/slim/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/slim/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/slim/otlp/trace/v1"

	"github.com/tomosuai/tomosu/engine/redact"
)

// Signal is a kind of OTLP payload.
type Signal string

const (
	Traces  Signal = "traces"  // trace spans
	Metrics Signal = "metrics" // metric data points
	Logs    Signal = "logs"    // log records
)

// Decode converts an OTLP export request into a Batch. The request body of
// TraceService/Export, MetricsService/Export and LogsService/Export has the
// same wire format as TracesData, MetricsData and LogsData, so the slim
// (gRPC-free) message types are used for all three.
func Decode(sig Signal, body []byte, isJSON bool) (*Batch, error) {
	var msg proto.Message
	switch sig {
	case Traces:
		msg = &tracepb.TracesData{}
	case Metrics:
		msg = &metricspb.MetricsData{}
	case Logs:
		msg = &logspb.LogsData{}
	default:
		return nil, fmt.Errorf("unknown signal %q", sig)
	}
	if isJSON {
		fixed, err := hexIDsToBase64(body)
		if err != nil {
			return nil, err
		}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(fixed, msg); err != nil {
			return nil, err
		}
	} else if err := proto.Unmarshal(body, msg); err != nil {
		return nil, err
	}
	b := &Batch{}
	switch m := msg.(type) {
	case *tracepb.TracesData:
		convertTraces(m, b)
	case *metricspb.MetricsData:
		convertMetrics(m, b)
	case *logspb.LogsData:
		convertLogs(m, b)
	}
	return b, nil
}

// hexIDsToBase64 rewrites OTLP/JSON trace and span ids (hex, per the OTLP
// spec) into the base64 form protojson expects for bytes fields.
func hexIDsToBase64(body []byte) ([]byte, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			for k, val := range t {
				if s, ok := val.(string); ok && (k == "traceId" || k == "spanId" || k == "parentSpanId") {
					if raw, err := hex.DecodeString(s); err == nil {
						t[k] = base64.StdEncoding.EncodeToString(raw)
					}
					continue
				}
				walk(val)
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(v)
	return json.Marshal(v)
}

func anyString(v *commonpb.AnyValue) string {
	if v == nil {
		return ""
	}
	switch x := v.Value.(type) {
	case *commonpb.AnyValue_StringValue:
		return x.StringValue
	case *commonpb.AnyValue_IntValue:
		return strconv.FormatInt(x.IntValue, 10)
	case *commonpb.AnyValue_DoubleValue:
		return strconv.FormatFloat(x.DoubleValue, 'g', -1, 64)
	case *commonpb.AnyValue_BoolValue:
		return strconv.FormatBool(x.BoolValue)
	case *commonpb.AnyValue_ArrayValue:
		var parts []string
		for _, e := range x.ArrayValue.GetValues() {
			parts = append(parts, anyString(e))
		}
		return strings.Join(parts, ",")
	}
	return ""
}

func attrMap(kvs []*commonpb.KeyValue) map[string]string {
	m := make(map[string]string, len(kvs))
	for _, kv := range kvs {
		m[kv.GetKey()] = anyString(kv.GetValue())
	}
	return m
}

func resourceOf(r *resourcepb.Resource) *Resource {
	a := attrMap(r.GetAttributes())
	first := func(keys ...string) string {
		for _, k := range keys {
			if v := a[k]; v != "" {
				return v
			}
		}
		return ""
	}
	res := &Resource{
		Service:   first("service.name"),
		Namespace: first("service.namespace"),
		Version:   first("service.version"),
		Env:       first("deployment.environment.name", "deployment.environment"),
		Cluster:   first("k8s.cluster.name"),
		Instance:  first("service.instance.id", "k8s.pod.name", "host.name", "container.id"),
		Language:  first("telemetry.sdk.language", "process.runtime.name"),
	}
	if res.Service == "" {
		res.Service = "unknown_service"
	}
	return res
}

// spanAttrs is the allowlist of span attributes kept, with how to treat each
// value. Anything else is dropped at the door.
var spanAttrs = map[string]func(string) string{
	"http.route": keep, "http.request.method": keep, "http.method": keep,
	"http.response.status_code": keep, "http.status_code": keep,
	"http.request.resend_count": keep,
	"server.address":            keep, "server.port": keep, "net.peer.name": keep, "net.peer.port": keep, "peer.service": keep,
	"url.full": redact.URL, "http.url": redact.URL,
	"db.system": keep, "db.system.name": keep, "db.name": keep, "db.namespace": keep,
	"db.operation": keep, "db.operation.name": keep, "db.sql.table": keep, "db.collection.name": keep,
	"db.statement": redact.SQL, "db.query.text": redact.SQL,
	"db.response.status_code": keep,
	"rpc.system":              keep, "rpc.service": keep, "rpc.method": keep, "rpc.grpc.status_code": keep,
	"messaging.system": keep, "messaging.destination.name": keep, "messaging.operation": keep, "messaging.operation.type": keep,
	"gen_ai.system": keep, "gen_ai.provider.name": keep, "gen_ai.operation.name": keep,
	"gen_ai.request.model": keep, "gen_ai.response.model": keep,
	"gen_ai.usage.input_tokens": keep, "gen_ai.usage.output_tokens": keep, "gen_ai.response.finish_reasons": keep,
	"error.type":    keep,
	"code.function": keep, "code.function.name": keep, "code.namespace": keep,
	"code.filepath": keep, "code.file.path": keep, "code.lineno": keep, "code.line.number": keep,
}

func keep(s string) string { return truncate(s, 200) }

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func filterAttrs(kvs []*commonpb.KeyValue) map[string]string {
	out := map[string]string{}
	for _, kv := range kvs {
		if f, ok := spanAttrs[kv.GetKey()]; ok {
			out[kv.GetKey()] = f(anyString(kv.GetValue()))
		}
	}
	return out
}

var kinds = map[tracepb.Span_SpanKind]string{
	tracepb.Span_SPAN_KIND_SERVER: "server", tracepb.Span_SPAN_KIND_CLIENT: "client",
	tracepb.Span_SPAN_KIND_PRODUCER: "producer", tracepb.Span_SPAN_KIND_CONSUMER: "consumer",
	tracepb.Span_SPAN_KIND_INTERNAL: "internal",
}

func ts(n uint64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, int64(n)).UTC()
}

func exceptionFrom(attrs map[string]string) *Exception {
	t := attrs["exception.type"]
	if t == "" && attrs["exception.message"] == "" {
		return nil
	}
	return &Exception{Type: truncate(t, 200), Message: redact.Template(attrs["exception.message"]), Frames: ParseStack(attrs["exception.stacktrace"])}
}

func convertTraces(td *tracepb.TracesData, b *Batch) {
	for _, rs := range td.GetResourceSpans() {
		res := resourceOf(rs.GetResource())
		for _, ss := range rs.GetScopeSpans() {
			scope := truncate(ss.GetScope().GetName(), 100)
			for _, sp := range ss.GetSpans() {
				s := Span{
					Res: res, Scope: scope, TraceID: hex.EncodeToString(sp.GetTraceId()), SpanID: hex.EncodeToString(sp.GetSpanId()),
					ParentID: hex.EncodeToString(sp.GetParentSpanId()), Name: truncate(sp.GetName(), 200),
					Kind: kinds[sp.GetKind()], Start: ts(sp.GetStartTimeUnixNano()),
					Error: sp.GetStatus().GetCode() == tracepb.Status_STATUS_CODE_ERROR,
					Attrs: filterAttrs(sp.GetAttributes()),
				}
				if s.Kind == "" {
					s.Kind = "internal"
				}
				if end, start := sp.GetEndTimeUnixNano(), sp.GetStartTimeUnixNano(); end > start {
					s.DurMs = float64(end-start) / 1e6
				}
				if m := sp.GetStatus().GetMessage(); m != "" {
					s.StatusMsg = redact.Template(m)
				}
				for _, ev := range sp.GetEvents() {
					if ev.GetName() == "exception" {
						if e := exceptionFrom(attrMap(ev.GetAttributes())); e != nil {
							s.Exceptions = append(s.Exceptions, *e)
						}
					}
				}
				b.Spans = append(b.Spans, s)
			}
		}
	}
}

func codeRef(a map[string]string) CodeRef {
	c := CodeRef{File: firstOf(a, "code.file.path", "code.filepath"), Function: firstOf(a, "code.function.name", "code.function"),
		Namespace: a["code.namespace"]}
	c.Line, _ = strconv.Atoi(firstOf(a, "code.line.number", "code.lineno"))
	return c
}

func firstOf(a map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := a[k]; v != "" {
			return v
		}
	}
	return ""
}

func convertLogs(ld *logspb.LogsData, b *Batch) {
	for _, rl := range ld.GetResourceLogs() {
		res := resourceOf(rl.GetResource())
		for _, sl := range rl.GetScopeLogs() {
			for _, lr := range sl.GetLogRecords() {
				a := attrMap(lr.GetAttributes())
				t := ts(lr.GetTimeUnixNano())
				if t.IsZero() {
					t = ts(lr.GetObservedTimeUnixNano())
				}
				if n := lr.GetEventName(); n != "" {
					a["event.name"] = n
				}
				l := Log{
					Res: res, Time: t, Severity: int(lr.GetSeverityNumber()),
					Template: redact.Template(anyString(lr.GetBody())),
					TraceID:  hex.EncodeToString(lr.GetTraceId()), SpanID: hex.EncodeToString(lr.GetSpanId()),
					Code: codeRef(a), Exception: exceptionFrom(a),
				}
				if l.Severity == 0 {
					l.Severity = severityFromText(lr.GetSeverityText())
				}
				// OpenTelemetry events (log records with event.name) are kept by
				// name only: GenAI events carry prompts and responses in their
				// body, which must never be stored.
				if ev := firstOf(a, "event.name"); ev != "" {
					l.Template = "event " + truncate(ev, 100)
					if l.Severity == 0 {
						l.Severity = 9
					}
				}
				b.Logs = append(b.Logs, l)
			}
		}
	}
}

func severityFromText(s string) int {
	switch strings.ToUpper(s) {
	case "TRACE":
		return 1
	case "DEBUG":
		return 5
	case "INFO":
		return 9
	case "WARN", "WARNING":
		return 13
	case "ERROR":
		return 17
	case "FATAL", "CRITICAL":
		return 21
	}
	return 0
}

func numberValue(dp *metricspb.NumberDataPoint) float64 {
	switch v := dp.Value.(type) {
	case *metricspb.NumberDataPoint_AsDouble:
		return v.AsDouble
	case *metricspb.NumberDataPoint_AsInt:
		return float64(v.AsInt)
	}
	return 0
}

// SeriesAttrs is the allowlist of metric data-point attributes that become
// part of a series' identity, each with the metric-name prefix it applies to
// ("" for any metric). Values are names chosen by operators (pool, queue,
// database, container), never payloads. Anything else, including `cpu`, is
// dropped, so per-CPU points of one state fold into one series. The writer
// caps the series per metric, so cardinality stays bounded.
var SeriesAttrs = map[string]string{
	"state":                      "",
	"jvm.memory.pool.name":       "",
	"jvm.memory.type":            "",
	"v8js.heap.space.name":       "",
	"k8s.container.name":         "",
	"http.connection.state":      "",
	"messaging.destination.name": "",
	"rabbitmq.queue.name":        "",
	"postgresql.database.name":   "",
	"replication_client":         "",
	"wal_operation_lag":          "",
	"operation":                  "postgresql.", // postgresql.wal.lag{operation=flush|replay|write}
}

// resourceSeriesAttrs are resource attributes that Collector receivers use
// to tell apart what one metric measures (a queue, a database, a container
// of a pod). They join the series identity of metrics with the given name
// prefix, so two queues or two containers never merge into one series.
var resourceSeriesAttrs = []struct{ prefix, key string }{
	{"rabbitmq.", "rabbitmq.queue.name"},
	{"postgresql.", "postgresql.database.name"},
	{"k8s.container.", "k8s.container.name"},
}

// maxSeriesAttrs bounds the attributes one point carries.
const maxSeriesAttrs = 4

func seriesAttrs(name string, res map[string]string, kvs []*commonpb.KeyValue) map[string]string {
	var out map[string]string
	put := func(k, v string) {
		if v == "" || len(out) >= maxSeriesAttrs {
			return
		}
		if out == nil {
			out = map[string]string{}
		}
		out[k] = truncate(v, 100)
	}
	for _, r := range resourceSeriesAttrs {
		if strings.HasPrefix(name, r.prefix) {
			put(r.key, res[r.key])
		}
	}
	for _, kv := range kvs {
		prefix, ok := SeriesAttrs[kv.GetKey()]
		if !ok || !strings.HasPrefix(name, prefix) {
			continue
		}
		put(kv.GetKey(), anyString(kv.GetValue()))
	}
	return out
}

func convertMetrics(md *metricspb.MetricsData, b *Batch) {
	for _, rm := range md.GetResourceMetrics() {
		res := resourceOf(rm.GetResource())
		var resAttrs map[string]string
		for _, kv := range rm.GetResource().GetAttributes() {
			for _, r := range resourceSeriesAttrs {
				if kv.GetKey() == r.key {
					if resAttrs == nil {
						resAttrs = map[string]string{}
					}
					resAttrs[r.key] = anyString(kv.GetValue())
				}
			}
		}
		for _, sm := range rm.GetScopeMetrics() {
			for _, m := range sm.GetMetrics() {
				base := Point{Res: res, Name: truncate(m.GetName(), 200), Unit: truncate(m.GetUnit(), 32)}
				switch d := m.Data.(type) {
				case *metricspb.Metric_Gauge:
					for _, dp := range d.Gauge.GetDataPoints() {
						p := base
						p.Kind, p.Time, p.Value = "gauge", ts(dp.GetTimeUnixNano()), numberValue(dp)
						p.Attrs = seriesAttrs(base.Name, resAttrs, dp.GetAttributes())
						b.Points = append(b.Points, p)
					}
				case *metricspb.Metric_Sum:
					for _, dp := range d.Sum.GetDataPoints() {
						p := base
						p.Kind, p.Time, p.Value = "sum", ts(dp.GetTimeUnixNano()), numberValue(dp)
						p.Attrs = seriesAttrs(base.Name, resAttrs, dp.GetAttributes())
						p.Monotonic = d.Sum.GetIsMonotonic()
						p.Cumulative = d.Sum.GetAggregationTemporality() == metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE
						b.Points = append(b.Points, p)
					}
				case *metricspb.Metric_Histogram:
					for _, dp := range d.Histogram.GetDataPoints() {
						p := base
						p.Kind, p.Time, p.Value, p.Count = "histogram", ts(dp.GetTimeUnixNano()), dp.GetSum(), dp.GetCount()
						p.Attrs = seriesAttrs(base.Name, resAttrs, dp.GetAttributes())
						p.Cumulative = d.Histogram.GetAggregationTemporality() == metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE
						b.Points = append(b.Points, p)
					}
				case *metricspb.Metric_ExponentialHistogram:
					for _, dp := range d.ExponentialHistogram.GetDataPoints() {
						p := base
						p.Kind, p.Time, p.Value, p.Count = "histogram", ts(dp.GetTimeUnixNano()), dp.GetSum(), dp.GetCount()
						p.Attrs = seriesAttrs(base.Name, resAttrs, dp.GetAttributes())
						p.Cumulative = d.ExponentialHistogram.GetAggregationTemporality() == metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE
						b.Points = append(b.Points, p)
					}
				case *metricspb.Metric_Summary:
					for _, dp := range d.Summary.GetDataPoints() {
						p := base
						p.Kind, p.Time, p.Value, p.Count, p.Cumulative = "summary", ts(dp.GetTimeUnixNano()), dp.GetSum(), dp.GetCount(), true
						p.Attrs = seriesAttrs(base.Name, resAttrs, dp.GetAttributes())
						b.Points = append(b.Points, p)
					}
				}
			}
		}
	}
}
