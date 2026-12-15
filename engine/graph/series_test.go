// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

import (
	"path/filepath"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/slim/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/slim/otlp/logs/v1"
	tracepb "go.opentelemetry.io/proto/slim/otlp/trace/v1"

	"github.com/tomosuai/tomosu/engine/internal/otlptest"
	"github.com/tomosuai/tomosu/engine/telemetry"
)

func window(now time.Time) Window {
	return Window{Now: now, Recent: 5 * time.Minute, Baseline: 60 * time.Minute, Long: 30 * time.Minute}
}

func subjectsBy(t *testing.T, st *Store, target string, now time.Time) map[string]Subject {
	t.Helper()
	subs, err := st.Subjects(target, window(now))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Subject{}
	for _, s := range subs {
		out[s.Label] = s
	}
	return out
}

func TestMetricSeriesStayApartAndBareMetricsAreUnchanged(t *testing.T) {
	st, w, _ := setup(t)
	now := time.Now()
	rabbit := &telemetry.Resource{Service: "unknown_service", Instance: "mq-0"}
	app := &telemetry.Resource{Service: "shop", Instance: "shop-1"}
	var pts []telemetry.Point
	for i := 20; i >= 0; i-- {
		at := now.Add(-time.Duration(i) * time.Minute)
		pts = append(pts,
			telemetry.Point{Res: rabbit, Name: "rabbitmq.message.current", Kind: "sum", Time: at, Value: 10,
				Attrs: map[string]string{"rabbitmq.queue.name": "orders", "state": "ready"}},
			telemetry.Point{Res: rabbit, Name: "rabbitmq.message.current", Kind: "sum", Time: at, Value: float64(100 + 50*(20-i)),
				Attrs: map[string]string{"rabbitmq.queue.name": "orders", "state": "unacknowledged"}},
			telemetry.Point{Res: app, Name: "process.memory.usage", Unit: "By", Kind: "gauge", Time: at, Value: 1e8},
			telemetry.Point{Res: app, Name: "http.server.requests", Kind: "sum", Time: at, Value: float64(i), Monotonic: true, Cumulative: true})
	}
	if err := w.Add(&telemetry.Batch{Points: pts}); err != nil {
		t.Fatal(err)
	}
	if err := w.FlushAll(); err != nil {
		t.Fatal(err)
	}
	subs, err := st.Subjects(TargetMetric, window(now))
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Subject{}
	for _, s := range subs {
		by[s.Facts["series"].(string)] = s
	}
	unacked, ok := by["rabbitmq.message.current{rabbitmq.queue.name=orders,state=unacknowledged}"]
	ready, ok2 := by["rabbitmq.message.current{rabbitmq.queue.name=orders,state=ready}"]
	if !ok || !ok2 {
		t.Fatalf("series %v", keys(by))
	}
	if unacked.Facts["name"] != "rabbitmq.message.current" || unacked.Facts["attrs"].(map[string]any)["state"] != "unacknowledged" ||
		unacked.Facts["last"].(float64) != 1100 || unacked.Facts["rising_share"].(float64) < 0.9 {
		t.Errorf("unacked facts %v", unacked.Facts)
	}
	if ready.Facts["last"].(float64) != 10 || ready.Facts["growth"].(float64) != 0 {
		t.Errorf("ready facts %v", ready.Facts)
	}
	// A bare metric keeps its stored name, subject key and an empty attrs map.
	mem := by["process.memory.usage"]
	if mem.Facts["name"] != "process.memory.usage" || len(mem.Facts["attrs"].(map[string]any)) != 0 || mem.Facts["monotonic"] != false ||
		mem.Key != "metric:"+itoa(mem.Service.ID)+":shop-1:process.memory.usage" {
		t.Errorf("bare metric %+v", mem)
	}
	if by["http.server.requests"].Facts["monotonic"] != true {
		t.Errorf("counter not monotonic: %v", by["http.server.requests"].Facts)
	}
}

func TestMetricSeriesAreCapped(t *testing.T) {
	st, w, _ := setup(t)
	w.cfg.MaxSeriesPerMetric = 3
	now := time.Now()
	r := &telemetry.Resource{Service: "unknown_service", Instance: "mq-0"}
	var pts []telemetry.Point
	for _, q := range []string{"a", "b", "c", "d", "e"} {
		pts = append(pts, telemetry.Point{Res: r, Name: "rabbitmq.message.current", Kind: "sum", Time: now, Value: 1,
			Attrs: map[string]string{"rabbitmq.queue.name": q}})
	}
	// Bare points of the same metric are never capped by the series cap.
	pts = append(pts, telemetry.Point{Res: r, Name: "rabbitmq.message.current", Kind: "sum", Time: now, Value: 1})
	if err := w.Add(&telemetry.Batch{Points: pts}); err != nil {
		t.Fatal(err)
	}
	if err := w.FlushAll(); err != nil {
		t.Fatal(err)
	}
	var n int
	st.db.QueryRow(`SELECT count(DISTINCT name) FROM metric_minutes`).Scan(&n)
	if n != 4 || w.Stats().Overflow != 2 {
		t.Errorf("series %d overflow %d", n, w.Stats().Overflow)
	}
}

func TestSeriesNameRoundTrip(t *testing.T) {
	s := SeriesName("jvm.memory.used", map[string]string{"jvm.memory.type": "heap", "jvm.memory.pool.name": "G1 Old Gen,x={y}"})
	if s != "jvm.memory.used{jvm.memory.pool.name=G1 Old Gen_x__y_,jvm.memory.type=heap}" {
		t.Fatalf("series %q", s)
	}
	name, attrs := ParseSeries(s)
	if name != "jvm.memory.used" || attrs["jvm.memory.type"] != "heap" || attrs["jvm.memory.pool.name"] != "G1 Old Gen_x__y_" {
		t.Fatalf("parse %q %v", name, attrs)
	}
	if n, a := ParseSeries("process.memory.usage"); n != "process.memory.usage" || a != nil {
		t.Fatalf("bare %q %v", n, a)
	}
}

func TestLogSubjectsCarryTheLatestException(t *testing.T) {
	st, w, _ := setup(t)
	res := otlptest.Res{Service: "agent", Version: "v1", Env: "prod"}
	now := time.Now()
	add(t, w, telemetry.Logs, otlptest.Logs(res,
		otlptest.LogSpec{Time: now.Add(-2 * time.Minute), Severity: logspb.SeverityNumber_SEVERITY_NUMBER_ERROR, Body: "agent run failed",
			Attrs: []*commonpb.KeyValue{otlptest.KV("exception.type", "ValueError"), otlptest.KV("exception.message", "bad input 7")}},
		otlptest.LogSpec{Time: now.Add(-time.Minute), Severity: logspb.SeverityNumber_SEVERITY_NUMBER_ERROR, Body: "agent run failed",
			Attrs: []*commonpb.KeyValue{otlptest.KV("exception.type", "langgraph.errors.GraphRecursionError"),
				otlptest.KV("exception.message", "Recursion limit of 25 reached")}},
		otlptest.LogSpec{Time: now, Severity: logspb.SeverityNumber_SEVERITY_NUMBER_ERROR, Body: "agent run failed"},
		otlptest.LogSpec{Time: now, Severity: logspb.SeverityNumber_SEVERITY_NUMBER_INFO, Body: "agent run started"}))
	if err := w.FlushAll(); err != nil {
		t.Fatal(err)
	}
	// An older exception flushed later never replaces a newer one.
	add(t, w, telemetry.Logs, otlptest.Logs(res,
		otlptest.LogSpec{Time: now.Add(-10 * time.Minute), Severity: logspb.SeverityNumber_SEVERITY_NUMBER_ERROR, Body: "agent run failed",
			Attrs: []*commonpb.KeyValue{otlptest.KV("exception.type", "KeyError")}}))
	if err := w.FlushAll(); err != nil {
		t.Fatal(err)
	}
	by := subjectsBy(t, st, TargetLog, now)
	failed, started := by["agent run failed"], by["agent run started"]
	if failed.Facts["template"] != "agent run failed" || failed.Facts["exception_type"] != "langgraph.errors.GraphRecursionError" ||
		failed.Facts["exception_message"] != "Recursion limit of <num> reached" || failed.Facts["count"] != int64(3) {
		t.Errorf("failed facts %v", failed.Facts)
	}
	if started.Facts["exception_type"] != "" || started.Facts["exception_message"] != "" {
		t.Errorf("started facts %v", started.Facts)
	}
}

func genaiCall(trace, parent []byte, start time.Time, status int64, errType string) otlptest.SpanSpec {
	attrs := []*commonpb.KeyValue{otlptest.KV("gen_ai.system", "openai"), otlptest.KV("gen_ai.operation.name", "chat"),
		otlptest.KV("http.request.method", "POST")}
	if status != 0 {
		attrs = append(attrs, otlptest.IntKV("http.response.status_code", status))
	}
	if errType != "" {
		attrs = append(attrs, otlptest.KV("error.type", errType))
	}
	return otlptest.SpanSpec{TraceID: trace, SpanID: otlptest.ID(8), ParentID: parent, Name: "chat gpt-4o", Kind: tracepb.Span_SPAN_KIND_CLIENT,
		Start: start, Dur: 200 * time.Millisecond, Error: status >= 400 || errType != "", Attrs: attrs}
}

func TestCallsCountClientAndPermanentErrors(t *testing.T) {
	st, w, _ := setup(t)
	res := otlptest.Res{Service: "agent", Version: "v1", Env: "prod"}
	t0 := time.Now().Add(-time.Minute).Truncate(time.Minute).Add(5 * time.Second)
	tr := otlptest.ID(16)
	srv := server("/ask", 3*time.Second, 500, true)
	srv.TraceID, srv.SpanID, srv.Start = tr, otlptest.ID(8), t0
	spans := []otlptest.SpanSpec{srv,
		// A 400 (context too long) retried three times, then a 401 by error type.
		genaiCall(tr, srv.SpanID, t0, 400, ""),
		genaiCall(tr, srv.SpanID, t0.Add(300*time.Millisecond), 400, ""),
		genaiCall(tr, srv.SpanID, t0.Add(600*time.Millisecond), 400, ""),
		genaiCall(tr, srv.SpanID, t0.Add(900*time.Millisecond), 0, "openai.AuthenticationError"),
		// A 429 and a 504 are transient; the 504 counts once as a failure.
		genaiCall(tr, srv.SpanID, t0.Add(1200*time.Millisecond), 429, ""),
		genaiCall(tr, srv.SpanID, t0.Add(1500*time.Millisecond), 504, ""),
	}
	add(t, w, telemetry.Traces, otlptest.Traces(res, spans...))
	if err := w.FlushAll(); err != nil {
		t.Fatal(err)
	}
	subs, err := st.Subjects(TargetCall, window(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if len(subs) != 1 {
		t.Fatalf("subjects %d", len(subs))
	}
	f := subs[0].Facts
	// calls: 6; 4xx: 400 x3 + 429 = 4; permanent: 400 x3 + auth = 4; retried
	// after a permanent failure: the 2nd and 3rd 400, the auth error, the 429.
	if f["calls"] != int64(6) || f["share_4xx"] != ratio(4, 6) || f["permanent"] != int64(4) || f["permanent_share"] != ratio(4, 6) ||
		f["retries_after_permanent"] != int64(4) || f["share_504"] != ratio(1, 6) || f["share_429"] != ratio(1, 6) ||
		f["failed_share"] != ratio(2, 6) {
		t.Errorf("call facts: calls %v 4xx %v perm %v/%v rap %v 504 %v 429 %v failed %v", f["calls"], f["share_4xx"], f["permanent"],
			f["permanent_share"], f["retries_after_permanent"], f["share_504"], f["share_429"], f["failed_share"])
	}
}

func TestPermanentFailures(t *testing.T) {
	cases := []struct {
		s    telemetry.Span
		want bool
	}{
		{telemetry.Span{Attrs: map[string]string{"http.response.status_code": "422"}}, true},
		{telemetry.Span{Attrs: map[string]string{"rpc.grpc.status_code": "7"}}, true},
		{telemetry.Span{Error: true, Exceptions: []telemetry.Exception{{Type: "openai.BadRequestError", Message: "context_length_exceeded"}}}, true},
		{telemetry.Span{Error: true, Attrs: map[string]string{"error.type": "invalid_api_key"}}, true},
		{telemetry.Span{Attrs: map[string]string{"http.response.status_code": "408"}}, false},
		{telemetry.Span{Attrs: map[string]string{"http.response.status_code": "429"}}, false},
		{telemetry.Span{Attrs: map[string]string{"http.response.status_code": "503"}}, false},
		// getaddrinfo ENOTFOUND is a DNS failure, not a missing resource.
		{telemetry.Span{Error: true, StatusMsg: "getaddrinfo ENOTFOUND api.example.com"}, false},
		// Text on a span that did not fail says nothing.
		{telemetry.Span{StatusMsg: "user not found, created"}, false},
	}
	for i, c := range cases {
		c.s.Attrs = orMap(c.s.Attrs)
		if got := permanent(&c.s, classify(&c.s)); got != c.want {
			t.Errorf("%d: permanent %v, want %v", i, got, c.want)
		}
	}
}

func TestMigrationFromSchema3KeepsRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	all := migrations
	migrations = all[:3]
	st, err := Open(path)
	migrations = all
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO edge_minutes(caller_op, callee_op, minute, parents, calls, errors, timeouts, refused, dns, c429, c5xx,
		sum_ms, err_sum_ms, max_ms, buckets, repeat_parents, fast_retries, max_per_request) VALUES(1,2,60,1,3,1,0,0,0,0,1,30,10,10,'[]',1,0,3)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO metric_minutes(service_id, instance, name, minute, kind, unit, count, sum, min, max, last)
		VALUES(1,'i','process.memory.usage',60,'gauge','By',1,5,5,5,5)`); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var calls, c4xx, perm, mono int64
	var codes string
	if err := st.db.QueryRow(`SELECT calls, c4xx, permanent, codes FROM edge_minutes`).Scan(&calls, &c4xx, &perm, &codes); err != nil {
		t.Fatal(err)
	}
	st.db.QueryRow(`SELECT monotonic FROM metric_minutes`).Scan(&mono)
	if calls != 3 || c4xx != 0 || perm != 0 || codes != "{}" || mono != 0 {
		t.Errorf("migrated row: calls %d 4xx %d permanent %d codes %q monotonic %d", calls, c4xx, perm, codes, mono)
	}
}

func keys(m map[string]Subject) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// A log message knows how much of it came from a release that started in
// the recent window: a crash only the new version writes points at the deploy.
func TestLogSubjectsCompareReleases(t *testing.T) {
	st, w, _ := setup(t)
	now := time.Now()
	errSev := logspb.SeverityNumber_SEVERITY_NUMBER_ERROR
	info := logspb.SeverityNumber_SEVERITY_NUMBER_INFO
	v1 := otlptest.Res{Service: "shop", Version: "v1", Env: "prod", Instance: "shop-1"}
	v2 := otlptest.Res{Service: "shop", Version: "v2", Env: "prod", Instance: "shop-2"}
	solo := otlptest.Res{Service: "cart", Version: "c1", Env: "prod", Instance: "cart-1"}
	add(t, w, telemetry.Logs, otlptest.Logs(v1,
		otlptest.LogSpec{Time: now.Add(-30 * time.Minute), Severity: info, Body: "request served"},
		otlptest.LogSpec{Time: now.Add(-time.Minute), Severity: info, Body: "request served"},
		otlptest.LogSpec{Time: now.Add(-time.Minute), Severity: errSev, Body: "worker died"}))
	add(t, w, telemetry.Logs, otlptest.Logs(v2,
		otlptest.LogSpec{Time: now.Add(-2 * time.Minute), Severity: errSev, Body: "worker died"},
		otlptest.LogSpec{Time: now.Add(-time.Minute), Severity: errSev, Body: "worker died"},
		otlptest.LogSpec{Time: now.Add(-time.Minute), Severity: errSev, Body: "worker died"}))
	add(t, w, telemetry.Logs, otlptest.Logs(solo,
		otlptest.LogSpec{Time: now.Add(-time.Minute), Severity: errSev, Body: "cart failed"}))
	if err := w.FlushAll(); err != nil {
		t.Fatal(err)
	}
	by := subjectsBy(t, st, TargetLog, now)
	died, served, cart := by["worker died"], by["request served"], by["cart failed"]
	if died.Facts["new_version"] != "v2" || died.Facts["new_version_count"] != int64(3) || died.Facts["old_version_count"] != int64(1) {
		t.Errorf("worker died facts %v", died.Facts)
	}
	if served.Facts["new_version"] != "v2" || served.Facts["new_version_count"] != int64(0) || served.Facts["old_version_count"] != int64(1) {
		t.Errorf("request served facts %v", served.Facts)
	}
	// A service with no earlier version has no new one.
	if cart.Facts["new_version"] != "" || cart.Facts["new_version_count"] != int64(0) || cart.Facts["old_version_count"] != int64(1) {
		t.Errorf("cart facts %v", cart.Facts)
	}
}
