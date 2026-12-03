// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

import (
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/slim/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/slim/otlp/trace/v1"

	"github.com/tomosuai/tomosu/engine/internal/otlptest"
	"github.com/tomosuai/tomosu/engine/telemetry"
)

// The error breakdown, per version and per instance: v2 on one instance
// fails with database serialization failures; v1 is healthy.
func TestEndpointErrorBreakdown(t *testing.T) {
	st, w, _ := setup(t)
	t0 := time.Now().Add(-time.Minute).Truncate(time.Minute).Add(5 * time.Second)
	send := func(res otlptest.Res, n int, status int64, extra ...*commonpb.KeyValue) {
		var spans []otlptest.SpanSpec
		for i := 0; i < n; i++ {
			s := server("/pay", 20*time.Millisecond, status, status >= 500)
			s.TraceID, s.SpanID, s.Start = otlptest.ID(16), otlptest.ID(8), t0.Add(time.Duration(i)*time.Millisecond)
			s.Attrs = append(s.Attrs, extra...)
			spans = append(spans, s)
		}
		add(t, w, telemetry.Traces, otlptest.Traces(res, spans...))
	}
	v1 := otlptest.Res{Service: "shop", Version: "v1", Env: "prod", Instance: "a"}
	v2 := otlptest.Res{Service: "shop", Version: "v2", Env: "prod", Instance: "b"}
	send(v1, 10, 200)
	send(v2, 6, 200)
	send(v2, 4, 500, otlptest.KV("error.type", "psycopg.errors.SerializationFailure"), otlptest.KV("db.response.status_code", "40001"))
	if err := w.FlushAll(); err != nil {
		t.Fatal(err)
	}
	subs, err := st.Subjects(TargetEndpoint, window(time.Now()))
	if err != nil || len(subs) != 1 {
		t.Fatalf("subjects %v %v", len(subs), err)
	}
	f := subs[0].Facts
	if f["status_counts"].(map[string]any)["500"] != int64(4) || f["status_shares"].(map[string]any)["500"] != ratio(4, 20) {
		t.Errorf("status: %v %v", f["status_counts"], f["status_shares"])
	}
	if f["error_types"].(map[string]any)["SerializationFailure"] != int64(4) || f["db_codes"].(map[string]any)["40001"] != int64(4) {
		t.Errorf("types %v db %v", f["error_types"], f["db_codes"])
	}
	if f["versions_seen"] != int64(2) || f["worst_version"] != "v2" || f["worst_version_error_rate"] != ratio(4, 10) || f["best_version_error_rate"] != 0.0 {
		t.Errorf("versions: %v %v %v %v", f["versions_seen"], f["worst_version"], f["worst_version_error_rate"], f["best_version_error_rate"])
	}
	if f["service_instances"] != int64(2) || f["error_instances"] != int64(1) || f["top_instance_error_share"] != 1.0 {
		t.Errorf("instances: %v %v %v", f["service_instances"], f["error_instances"], f["top_instance_error_share"])
	}
}

func TestCallGRPCBreakdown(t *testing.T) {
	st, w, _ := setup(t)
	res := otlptest.Res{Service: "api", Version: "v1", Env: "prod"}
	t0 := time.Now().Add(-time.Minute).Truncate(time.Minute).Add(5 * time.Second)
	tr := otlptest.ID(16)
	srv := server("/get", time.Second, 200, false)
	srv.TraceID, srv.SpanID, srv.Start = tr, otlptest.ID(8), t0
	spans := []otlptest.SpanSpec{srv}
	for i, code := range []int64{14, 14, 4, 0} {
		spans = append(spans, otlptest.SpanSpec{TraceID: tr, SpanID: otlptest.ID(8), ParentID: srv.SpanID, Name: "inventory.Get",
			Kind: tracepb.Span_SPAN_KIND_CLIENT, Start: t0.Add(time.Duration(i*50) * time.Millisecond), Dur: 20 * time.Millisecond, Error: code != 0,
			Attrs: []*commonpb.KeyValue{otlptest.KV("rpc.system", "grpc"), otlptest.KV("rpc.service", "inventory"),
				otlptest.KV("server.address", "inventory"), otlptest.IntKV("rpc.grpc.status_code", code)}})
	}
	add(t, w, telemetry.Traces, otlptest.Traces(res, spans...))
	if err := w.FlushAll(); err != nil {
		t.Fatal(err)
	}
	subs, err := st.Subjects(TargetCall, window(time.Now()))
	if err != nil || len(subs) != 1 {
		t.Fatalf("subjects %v %v", len(subs), err)
	}
	g := subs[0].Facts["grpc_counts"].(map[string]any)
	if g["UNAVAILABLE"] != int64(2) || g["DEADLINE_EXCEEDED"] != int64(1) || len(g) != 2 {
		t.Errorf("grpc counts %v", g)
	}
}

func TestErrorKeysAreBounded(t *testing.T) {
	codes := map[string]int64{}
	for i := 0; i < 200; i++ {
		addKey(codes, "type:E"+string(rune('a'+i%26))+string(rune('a'+i/26)), 1)
	}
	if len(codes) != maxCodeKeys {
		t.Fatalf("keys %d, want %d", len(codes), maxCodeKeys)
	}
	s := telemetry.Span{Error: true, Attrs: map[string]string{"error.type": "drop table; --", "db.response.status_code": "40P01"}}
	if k := errorKeys(&s); len(k) != 1 || k[0] != "db:40P01" {
		t.Fatalf("keys %v: free text must not become a key", k)
	}
}

func TestRedisReplyFromMessage(t *testing.T) {
	s := telemetry.Span{Error: true, Attrs: map[string]string{"db.system": "redis", "error.type": "ResponseError"},
		Exceptions: []telemetry.Exception{{Type: "redis.exceptions.ResponseError", Message: "CROSSSLOT Keys in request don't hash to the same slot"}}}
	k := errorKeys(&s)
	if len(k) != 2 || k[0] != "db:CROSSSLOT" || k[1] != "type:ResponseError" {
		t.Fatalf("keys %v", k)
	}
}
