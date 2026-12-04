// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

import (
	"fmt"
	"strings"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/slim/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/slim/otlp/trace/v1"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/internal/otlptest"
	"github.com/tomosuai/tomosu/engine/telemetry"
)

// An exception raised from a driver's own callback has no frame in the
// application's code, so its stack links to nothing. When the span that
// raised it says where its code is (code.* attributes), the exception, and
// the investigation that starts from a log signal, point at that function.
func TestExceptionInSpanThatNamesItsCode(t *testing.T) {
	st, w, _ := setup(t)
	prod := otlptest.Res{Service: "shop", Version: "abc1234", Env: "prod", Cluster: "eu1", Instance: "shop-1"}

	var spans []otlptest.SpanSpec
	for i := 0; i < 12; i++ {
		req := server("/checkout", 40*time.Millisecond, 200, true)
		req.TraceID, req.SpanID = otlptest.ID(16), otlptest.ID(8)
		inner := otlptest.SpanSpec{
			Name: "charge", Kind: tracepb.Span_SPAN_KIND_INTERNAL, Dur: 30 * time.Millisecond, Error: true,
			TraceID: req.TraceID, ParentID: req.SpanID,
			Attrs: []*commonpb.KeyValue{otlptest.KV("code.filepath", "/app/shop/app.py"), otlptest.KV("code.function", "charge")},
			// The stack runs through the database driver only: no frame in app.py.
			Exception: &otlptest.ExceptionSpec{Type: "MongoServerError", Message: "Unrecognized pipeline stage name: 'matc' for 42",
				Stack: "MongoServerError: Unrecognized pipeline stage name\n    at Connection.onMessage (/app/node_modules/mongodb/lib/cmap/connection.js:221:20)\n"},
		}
		spans = append(spans, req, inner)
	}
	add(t, w, telemetry.Traces, otlptest.Traces(prod, spans...))
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	svcs, err := st.Services(time.Hour, now)
	if err != nil || len(svcs) != 1 {
		t.Fatalf("services %v %v", svcs, err)
	}
	subj := Subject{Target: TargetLog, Key: "log:1", Service: ServiceRef{ID: svcs[0].ID, Name: "shop"}, LinkSubject: "log:1"}
	win := Window{Now: now, Recent: 5 * time.Minute, Baseline: time.Hour, Long: 30 * time.Minute}

	clues, err := st.Clues(subj, win)
	if err != nil {
		t.Fatal(err)
	}
	var got *finding.Clue
	for i := range clues {
		if clues[i].Kind == finding.ClueException {
			got = &clues[i]
			break
		}
	}
	if got == nil {
		t.Fatalf("no exception clue from a log signal; clues %+v", clues)
	}
	if got.File != "shop/app.py" || got.Symbol != "charge" {
		t.Errorf("clue points at %s %s, want shop/app.py charge", got.File, got.Symbol)
	}
	if got.Weight <= 0.4 {
		t.Errorf("clue weight %.2f is too low for the only exception", got.Weight)
	}

	errs := st.ErrorTexts(subj, win)
	if len(errs) != 1 || !strings.HasPrefix(errs[0], "MongoServerError: Unrecognized pipeline stage name: <str>") {
		t.Errorf("error texts %q", errs)
	}
	for _, e := range errs {
		if strings.Contains(e, "matc") || strings.Contains(e, "42") {
			t.Errorf("error text %q still carries a value", e)
		}
	}
}

// An endpoint signal (its error rate) reaches the function the handler
// called too, which raised the exception under an operation of its own.
func TestEndpointSignalReachesTheCalledFunction(t *testing.T) {
	st, w, _ := setup(t)
	prod := otlptest.Res{Service: "shop", Version: "abc1234", Env: "prod", Cluster: "eu1", Instance: "shop-1"}
	var spans []otlptest.SpanSpec
	for i := 0; i < 8; i++ {
		req := server("/checkout", 40*time.Millisecond, 200, true)
		req.TraceID, req.SpanID = otlptest.ID(16), otlptest.ID(8)
		spans = append(spans, req, otlptest.SpanSpec{
			Name: "charge", Kind: tracepb.Span_SPAN_KIND_INTERNAL, Dur: 30 * time.Millisecond, Error: true,
			TraceID: req.TraceID, ParentID: req.SpanID,
			Attrs: []*commonpb.KeyValue{otlptest.KV("code.filepath", "/app/shop/app.py"), otlptest.KV("code.function", "charge")},
			Exception: &otlptest.ExceptionSpec{Type: "MongoServerError", Message: "bad stage 'x'",
				Stack: "MongoServerError: bad stage\n    at Connection.onMessage (/app/node_modules/mongodb/lib/cmap/connection.js:221:20)\n"},
		})
	}
	add(t, w, telemetry.Traces, otlptest.Traces(prod, spans...))
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	var svc, op int64
	if err := st.db.QueryRow(`SELECT service_id, id FROM operations WHERE name = 'POST /checkout' AND kind = 'server'`).Scan(&svc, &op); err != nil {
		t.Fatal(err)
	}
	subj := Subject{Target: TargetEndpoint, Key: fmt.Sprintf("endpoint:%d", op), Service: ServiceRef{ID: svc, Name: "shop"}, LinkSubject: fmt.Sprintf("op:%d", op)}
	win := Window{Now: time.Now(), Recent: 5 * time.Minute, Baseline: time.Hour, Long: 30 * time.Minute}
	clues, err := st.Clues(subj, win)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range clues {
		if c.Kind == finding.ClueException && c.Symbol == "charge" {
			found = true
		}
	}
	if !found {
		t.Errorf("no clue at charge; clues %+v", clues)
	}
	if errs := st.ErrorTexts(subj, win); len(errs) != 1 || !strings.HasPrefix(errs[0], "MongoServerError: bad stage") {
		t.Errorf("error texts %q", errs)
	}
}

// A span with no code attributes keeps behaving as before: an exception with
// no frame in the code stays unlinked.
func TestExceptionWithoutCodeAttributesStaysUnlinked(t *testing.T) {
	st, w, _ := setup(t)
	prod := otlptest.Res{Service: "shop", Version: "abc1234", Env: "prod", Cluster: "eu1", Instance: "shop-1"}
	req := server("/checkout", 40*time.Millisecond, 200, true)
	req.Exception = &otlptest.ExceptionSpec{Type: "MongoServerError", Message: "bad",
		Stack: "MongoServerError: bad\n    at Connection.onMessage (/app/node_modules/mongodb/lib/cmap/connection.js:221:20)\n"}
	add(t, w, telemetry.Traces, otlptest.Traces(prod, req))
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := st.db.QueryRow(`SELECT count(*) FROM links WHERE subject LIKE 'exc:%'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d exception links, want none", n)
	}
}

// A Node.js exception whose stack names a function of the application links
// to that function, and the investigation of a log signal gets the clue, with
// no code.* attributes on the span.
func TestNodeStackLinksTheExceptionToItsFunction(t *testing.T) {
	st, w, _ := setup(t)
	prod := otlptest.Res{Service: "shop", Version: "abc1234", Env: "prod", Cluster: "eu1", Instance: "shop-1"}
	var spans []otlptest.SpanSpec
	for i := 0; i < 10; i++ {
		req := server("/checkout", 40*time.Millisecond, 200, true)
		req.Exception = &otlptest.ExceptionSpec{Type: "TypeError", Message: "Cannot read properties of undefined (reading 'x')",
			// shop/app.py line 17 is inside charge; the library frames are not the application's.
			Stack: "TypeError: Cannot read properties of undefined (reading 'x')\n" +
				"    at charge (/srv/shop/app.py:17:5)\n" +
				"    at Array.map (<anonymous>)\n" +
				"    at process.processTicksAndRejections (node:internal/process/task_queues:105:5)\n"}
		spans = append(spans, req)
	}
	add(t, w, telemetry.Traces, otlptest.Traces(prod, spans...))
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	var n int
	var symbol, method string
	if err := st.db.QueryRow(`SELECT count(*), coalesce(max(symbol), ''), coalesce(max(method), '') FROM links WHERE subject LIKE 'exc:%'`).Scan(&n, &symbol, &method); err != nil {
		t.Fatal(err)
	}
	if n == 0 || symbol != "charge" || method != "stack-trace" {
		t.Errorf("exception links %d, symbol %q, method %q; want a stack-trace link to charge", n, symbol, method)
	}
}
