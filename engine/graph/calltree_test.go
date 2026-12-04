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
	"github.com/tomosuai/tomosu/engine/link"
	"github.com/tomosuai/tomosu/engine/telemetry"
)

func callSpan(trace, parent []byte, start time.Time, dur time.Duration, status int64, err bool) otlptest.SpanSpec {
	s := otlptest.SpanSpec{TraceID: trace, SpanID: otlptest.ID(8), ParentID: parent, Name: "POST", Kind: tracepb.Span_SPAN_KIND_CLIENT,
		Start: start, Dur: dur, Error: err, Attrs: []*commonpb.KeyValue{otlptest.KV("http.request.method", "POST"),
			otlptest.KV("server.address", "payments"), otlptest.IntKV("http.response.status_code", status)}}
	return s
}

func TestCallTreeEdges(t *testing.T) {
	st, w, _ := setup(t)
	res := otlptest.Res{Service: "shop", Version: "abc1234", Env: "prod"}
	t0 := time.Now().Add(-time.Minute).Truncate(time.Minute).Add(5 * time.Second)
	var spans []otlptest.SpanSpec

	// Request 1: two failed calls retried immediately, then success, made
	// from an internal span under the server span.
	tr := otlptest.ID(16)
	srv := server("/checkout", 2*time.Second, 200, false)
	srv.TraceID, srv.SpanID, srv.Start = tr, otlptest.ID(8), t0
	internal := otlptest.SpanSpec{TraceID: tr, SpanID: otlptest.ID(8), ParentID: srv.SpanID, Name: "charge", Kind: tracepb.Span_SPAN_KIND_INTERNAL, Start: t0, Dur: time.Second}
	spans = append(spans, srv, internal,
		callSpan(tr, internal.SpanID, t0, 100*time.Millisecond, 503, true),
		callSpan(tr, internal.SpanID, t0.Add(150*time.Millisecond), 100*time.Millisecond, 503, true),
		callSpan(tr, internal.SpanID, t0.Add(300*time.Millisecond), 80*time.Millisecond, 200, false))
	// Request 2: one successful call.
	tr2 := otlptest.ID(16)
	srv2 := server("/checkout", 100*time.Millisecond, 200, false)
	srv2.TraceID, srv2.SpanID, srv2.Start = tr2, otlptest.ID(8), t0
	spans = append(spans, srv2, callSpan(tr2, srv2.SpanID, t0, 80*time.Millisecond, 200, false))
	// A background call with no request.
	spans = append(spans, callSpan(otlptest.ID(16), nil, t0, 50*time.Millisecond, 200, false))

	add(t, w, telemetry.Traces, otlptest.Traces(res, spans...))
	if err := w.FlushAll(); err != nil {
		t.Fatal(err)
	}
	var parents, calls, errs, c5xx, repeats, fast, maxPer int64
	err := st.db.QueryRow(`SELECT sum(parents), sum(calls), sum(errors), sum(c5xx), sum(repeat_parents), sum(fast_retries), max(max_per_request)
		FROM edge_minutes e JOIN operations o ON o.id = e.caller_op WHERE o.name = 'POST /checkout'`).Scan(&parents, &calls, &errs, &c5xx, &repeats, &fast, &maxPer)
	if err != nil {
		t.Fatal(err)
	}
	if parents != 2 || calls != 4 || errs != 2 || c5xx != 2 || repeats != 1 || fast != 2 || maxPer != 3 {
		t.Errorf("edge: parents %d calls %d errors %d 5xx %d repeats %d fast %d max %d", parents, calls, errs, c5xx, repeats, fast, maxPer)
	}
	var bg int64
	st.db.QueryRow(`SELECT count(*) FROM edge_minutes WHERE caller_op = 0`).Scan(&bg)
	if bg != 1 {
		t.Errorf("background calls edge rows %d", bg)
	}
	// The dependency is traced to the checkout handler.
	links, _ := st.links(1)
	var dep *link.Link
	for subj, l := range links {
		var op int64
		st.db.QueryRow(`SELECT id FROM operations WHERE kind='client'`).Scan(&op)
		if subj == "op:"+itoa(op) {
			dep = l
		}
	}
	if dep == nil || dep.Symbol != "checkout" || dep.Method != link.TraceParent {
		t.Fatalf("dependency link %+v", dep)
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		s    telemetry.Span
		want errClass
	}{
		{telemetry.Span{Exceptions: []telemetry.Exception{{Type: "requests.exceptions.ReadTimeout"}}}, errClass{timeout: true}},
		{telemetry.Span{Attrs: map[string]string{"http.response.status_code": "504"}}, errClass{timeout: true}},
		{telemetry.Span{StatusMsg: "Connection refused"}, errClass{refused: true}},
		{telemetry.Span{Exceptions: []telemetry.Exception{{Type: "socket.gaierror", Message: "Name or service not known"}}}, errClass{dns: true}},
		{telemetry.Span{Attrs: map[string]string{"http.response.status_code": "429"}}, errClass{throttled: true}},
		{telemetry.Span{Attrs: map[string]string{"error.type": "RateLimitError"}}, errClass{throttled: true}},
	}
	for i, c := range cases {
		c.s.Attrs = orMap(c.s.Attrs)
		if got := classify(&c.s); got != c.want {
			t.Errorf("%d: %+v want %+v", i, got, c.want)
		}
	}
}

func orMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func itoa(n int64) string {
	b := []byte{}
	for n > 0 || len(b) == 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
