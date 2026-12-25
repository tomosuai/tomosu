// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package datadog

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/telemetry"
)

// A span and a log written from scratch in the shape Datadog's search APIs
// return.
const spanJSON = `{"id":"AAA","type":"spans","attributes":{
 "service":"checkout","env":"prod","host":"web-1","type":"web",
 "resource_name":"POST /orders","trace_id":"1234567890123456789","span_id":"987654321","parent_id":"0",
 "start_timestamp":"2026-12-25T10:00:00.000Z","end_timestamp":"2026-12-25T10:00:00.250Z",
 "tags":["version:abc123","env:prod"],
 "custom":{"http":{"method":"POST","status_code":"500","route":"/orders"},
           "error":{"type":"psycopg2.errors.UniqueViolation","message":"duplicate key value","stack":"Traceback..."}}}}`

const dbSpanJSON = `{"id":"BBB","type":"spans","attributes":{
 "service":"checkout","env":"prod","type":"db","resource_name":"INSERT INTO orders",
 "trace_id":"1234567890123456789","span_id":"55","parent_id":"987654321",
 "start_timestamp":"2026-12-25T10:00:00.010Z","end_timestamp":"2026-12-25T10:00:00.200Z",
 "tags":["version:abc123"],"custom":{"db":{"type":"postgresql","instance":"shop"}}}}`

const logJSON = `{"id":"L1","type":"log","attributes":{
 "service":"checkout","status":"error","message":"order failed: duplicate key","timestamp":"2026-12-25T10:00:00.240Z",
 "host":"web-1","tags":["version:abc123","env:prod"],
 "attributes":{"dd":{"trace_id":"1234567890123456789","span_id":"987654321"},"error":{"kind":"UniqueViolation","message":"duplicate key value"}}}}`

func items(t *testing.T, raw ...string) []Item {
	t.Helper()
	var out []Item
	for _, r := range raw {
		var it Item
		if err := json.Unmarshal([]byte(r), &it); err != nil {
			t.Fatal(err)
		}
		out = append(out, it)
	}
	return out
}

func TestSpansBecomeOTLPTheEngineReads(t *testing.T) {
	body, kept := SpansToOTLP(items(t, spanJSON, dbSpanJSON, `{"id":"x","attributes":{"service":""}}`))
	if kept != 2 {
		t.Fatalf("kept %d spans, want 2 (the one without a service is left out)", kept)
	}
	b, err := telemetry.Decode(telemetry.Traces, body, true)
	if err != nil {
		t.Fatalf("the engine cannot read it: %v\n%s", err, body)
	}
	if len(b.Spans) != 2 {
		t.Fatalf("engine read %d spans, want 2", len(b.Spans))
	}
	var server, db *telemetry.Span
	for i := range b.Spans {
		switch b.Spans[i].Name {
		case "POST /orders":
			server = &b.Spans[i]
		case "INSERT INTO orders":
			db = &b.Spans[i]
		}
	}
	if server == nil || db == nil {
		t.Fatalf("spans = %+v", b.Spans)
	}
	if r := server.Res; r == nil || r.Service != "checkout" || r.Version != "abc123" || r.Env != "prod" {
		t.Errorf("resource = %+v, want checkout abc123 prod", server.Res)
	}
	if server.Kind != "server" || db.Kind != "client" {
		t.Errorf("kinds = %s, %s", server.Kind, db.Kind)
	}
	if len(server.Exceptions) == 0 || server.Exceptions[0].Type != "psycopg2.errors.UniqueViolation" {
		t.Errorf("exceptions = %+v", server.Exceptions)
	}
	if server.Attr("http.route") != "/orders" || server.Attr("http.request.method") != "POST" {
		t.Errorf("server span attributes = %v", server.Attrs)
	}
	if !server.Error {
		t.Error("the failed request is not an error")
	}
	if db.Attr("db.system") != "postgresql" || db.ParentID == "" {
		t.Errorf("db span = %+v", db)
	}
}

func TestLogsBecomeOTLPTheEngineReads(t *testing.T) {
	body, kept := LogsToOTLP(items(t, logJSON))
	if kept != 1 {
		t.Fatalf("kept %d logs", kept)
	}
	b, err := telemetry.Decode(telemetry.Logs, body, true)
	if err != nil {
		t.Fatalf("the engine cannot read it: %v\n%s", err, body)
	}
	if len(b.Logs) != 1 {
		t.Fatalf("engine read %d logs", len(b.Logs))
	}
	l := b.Logs[0]
	if l.Res == nil || l.Res.Service != "checkout" || l.TraceID == "" || l.Severity < 17 || l.Exception == nil {
		t.Errorf("log = %+v", l)
	}
}

func TestHexIDs(t *testing.T) {
	for in, want := range map[string]string{
		"":                    "",
		"0":                   "",
		"255":                 "00000000000000ff",
		"ff":                  "00000000000000ff",
		"1234567890123456789": "112210f47de98115",
	} {
		if got := hexID(in, 8); got != want {
			t.Errorf("hexID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestQuery(t *testing.T) {
	for q, want := range map[*Query]string{
		{}:                                     "*",
		{Services: []string{"a"}, Env: "prod"}: "service:a env:prod",
		{Services: []string{"a", "b"}}:         "(service:a OR service:b)",
	} {
		if got := q.String(); got != want {
			t.Errorf("%+v = %q, want %q", *q, got, want)
		}
	}
}

func TestClientPagesAndSendsKeys(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("DD-API-KEY") != "api" || r.Header.Get("DD-APPLICATION-KEY") != "app" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		b, _ := io.ReadAll(r.Body)
		n := calls.Add(1)
		switch r.URL.Path {
		case "/api/v2/spans/events/search":
			if !strings.Contains(string(b), `"search_request"`) || !strings.Contains(string(b), `service:checkout`) {
				t.Errorf("span search body = %s", b)
			}
			if n == 1 {
				io.WriteString(w, `{"data":[`+spanJSON+`],"meta":{"page":{"after":"next"}}}`)
				return
			}
			io.WriteString(w, `{"data":[`+dbSpanJSON+`],"meta":{"page":{}}}`)
		case "/api/v2/logs/events/search":
			io.WriteString(w, `{"data":[`+logJSON+`]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := &Client{APIKey: "api", AppKey: "app", BaseURL: srv.URL}
	now := time.Now()
	spans, _, err := c.Spans(context.Background(), Query{Services: []string{"checkout"}}, now.Add(-time.Hour), now, "", 5000)
	if err != nil || len(spans) != 2 {
		t.Fatalf("spans = %d, %v; want 2 over two pages", len(spans), err)
	}
	logs, _, err := c.Logs(context.Background(), Query{}, now.Add(-time.Hour), now, "", 100)
	if err != nil || len(logs) != 1 {
		t.Fatalf("logs = %d, %v", len(logs), err)
	}
	bad := &Client{APIKey: "wrong", AppKey: "app", BaseURL: srv.URL}
	if _, _, err := bad.Spans(context.Background(), Query{}, now, now, "", 10); err == nil || !strings.Contains(err.Error(), "refused the keys") {
		t.Errorf("wrong keys said %v", err)
	}
}

func TestSiteAddress(t *testing.T) {
	for site, want := range map[string]string{"": "https://api.datadoghq.com", "datadoghq.eu": "https://api.datadoghq.eu", "us3.datadoghq.com": "https://api.us3.datadoghq.com", "api.datadoghq.com": "https://api.datadoghq.com"} {
		if got := (&Client{Site: site}).base(); got != want {
			t.Errorf("site %q -> %s, want %s", site, got, want)
		}
	}
}
