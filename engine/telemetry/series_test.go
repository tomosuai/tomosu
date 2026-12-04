// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package telemetry_test

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	commonpb "go.opentelemetry.io/proto/slim/otlp/common/v1"
	metricspb "go.opentelemetry.io/proto/slim/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/slim/otlp/resource/v1"

	"github.com/tomosuai/tomosu/engine/internal/otlptest"
	"github.com/tomosuai/tomosu/engine/telemetry"
)

func dp(v float64, attrs ...*commonpb.KeyValue) *metricspb.NumberDataPoint {
	return &metricspb.NumberDataPoint{TimeUnixNano: uint64(time.Now().UnixNano()), Value: &metricspb.NumberDataPoint_AsDouble{AsDouble: v}, Attributes: attrs}
}

func TestMetricSeriesAttributesAreKeptAllowlistedOnly(t *testing.T) {
	// The Collector's rabbitmq receiver: no service.name, the queue as a
	// resource attribute, ready and unacknowledged messages as one non-monotonic
	// sum with a state attribute.
	rabbit := &resourcepb.Resource{Attributes: []*commonpb.KeyValue{otlptest.KV("rabbitmq.queue.name", "orders"),
		otlptest.KV("rabbitmq.vhost.name", "/"), otlptest.KV("rabbitmq.node.name", "rabbit@mq-0")}}
	current := &metricspb.Metric{Name: "rabbitmq.message.current", Unit: "{messages}", Data: &metricspb.Metric_Sum{Sum: &metricspb.Sum{
		AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE,
		DataPoints:             []*metricspb.NumberDataPoint{dp(12, otlptest.KV("state", "ready")), dp(340, otlptest.KV("state", "unacknowledged"))}}}}
	// hostmetrics: per-CPU, per-state; cpu is dropped so the CPUs fold.
	cpu := &metricspb.Metric{Name: "system.cpu.utilization", Unit: "1", Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
		DataPoints: []*metricspb.NumberDataPoint{dp(0.9, otlptest.KV("cpu", "cpu0"), otlptest.KV("state", "user"))}}}}
	// A counter with only non-series attributes keeps no attributes.
	reqs := &metricspb.Metric{Name: "http.server.requests", Data: &metricspb.Metric_Sum{Sum: &metricspb.Sum{IsMonotonic: true,
		DataPoints: []*metricspb.NumberDataPoint{dp(5, otlptest.KV("http.route", "/checkout"), otlptest.KV("user.id", "bob"))}}}}
	// postgresql.wal.lag splits by operation; operation elsewhere is dropped.
	wal := &metricspb.Metric{Name: "postgresql.wal.lag", Unit: "s", Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
		DataPoints: []*metricspb.NumberDataPoint{dp(3, otlptest.KV("operation", "replay"), otlptest.KV("replication_client", "10.0.0.7"))}}}}
	other := &metricspb.Metric{Name: "queue.ops", Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
		DataPoints: []*metricspb.NumberDataPoint{dp(3, otlptest.KV("operation", "GET"))}}}}
	md := &metricspb.MetricsData{ResourceMetrics: []*metricspb.ResourceMetrics{{Resource: rabbit,
		ScopeMetrics: []*metricspb.ScopeMetrics{{Metrics: []*metricspb.Metric{current, cpu, reqs, wal, other}}}}}}
	body, _ := proto.Marshal(md)
	b, err := telemetry.Decode(telemetry.Metrics, body, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Points) != 6 {
		t.Fatalf("points %d", len(b.Points))
	}
	want := []map[string]string{
		{"rabbitmq.queue.name": "orders", "state": "ready"},
		{"rabbitmq.queue.name": "orders", "state": "unacknowledged"},
		{"state": "user"},
		nil,
		{"operation": "replay", "replication_client": "10.0.0.7"},
		nil,
	}
	for i, p := range b.Points {
		if len(p.Attrs) != len(want[i]) {
			t.Errorf("%s attrs %v, want %v", p.Name, p.Attrs, want[i])
			continue
		}
		for k, v := range want[i] {
			if p.Attrs[k] != v {
				t.Errorf("%s attrs %v, want %v", p.Name, p.Attrs, want[i])
			}
		}
	}
	if b.Points[0].Res.Service != "unknown_service" || b.Points[0].Monotonic || !b.Points[3].Monotonic {
		t.Errorf("resource or monotonic: %+v %+v", b.Points[0], b.Points[3])
	}
}

func TestLogExceptionIsKeptRedactedBesideTheTemplate(t *testing.T) {
	body := otlptest.Logs(res, otlptest.LogSpec{Severity: 17, Body: "agent run failed",
		Attrs: []*commonpb.KeyValue{otlptest.KV("exception.type", "langgraph.errors.GraphRecursionError"),
			otlptest.KV("exception.message", "Recursion limit of 25 reached for user bob@y.org")}})
	b, err := telemetry.Decode(telemetry.Logs, body, false)
	if err != nil {
		t.Fatal(err)
	}
	l := b.Logs[0]
	if l.Template != "agent run failed" || l.Exception == nil || l.Exception.Type != "langgraph.errors.GraphRecursionError" ||
		l.Exception.Message != "Recursion limit of <num> reached for user <email>" {
		t.Fatalf("log %+v exc %+v", l, l.Exception)
	}
}
