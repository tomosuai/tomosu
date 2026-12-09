// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ingest

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tracepb "go.opentelemetry.io/proto/slim/otlp/trace/v1"

	"github.com/tomosuai/tomosu/engine/internal/otlptest"
	"github.com/tomosuai/tomosu/engine/telemetry"
)

var res = otlptest.Res{Service: "shop", Version: "v1"}

func okSpan() otlptest.SpanSpec {
	return otlptest.SpanSpec{Name: "GET /x", Kind: tracepb.Span_SPAN_KIND_SERVER, Dur: 5 * time.Millisecond}
}

func errSpan() otlptest.SpanSpec {
	s := okSpan()
	s.Error = true
	return s
}

func gz(b []byte) []byte {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	w.Write(b)
	w.Close()
	return buf.Bytes()
}

func post(t *testing.T, url string, body []byte, hdr map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/x-protobuf")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp
}

func TestHTTPProtobufGzipAndJSON(t *testing.T) {
	r := New(Config{})
	srv := httptest.NewServer(r.HTTPHandler())
	defer srv.Close()
	if resp := post(t, srv.URL+"/v1/traces", gz(otlptest.Traces(res, okSpan(), errSpan())), map[string]string{"Content-Encoding": "gzip"}); resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	js := `{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"api"}}]},"scopeLogs":[{"logRecords":[{"severityNumber":17,"body":{"stringValue":"boom 42"}}]}]}]}`
	resp := post(t, srv.URL+"/v1/logs", []byte(js), map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("json status %d", resp.StatusCode)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var spans, logs int
	for i := 0; i < 3; i++ {
		b, ok := r.Next(ctx)
		if !ok {
			break
		}
		spans += len(b.Spans)
		logs += len(b.Logs)
	}
	if spans != 2 || logs != 1 {
		t.Fatalf("spans %d logs %d", spans, logs)
	}
	if resp := post(t, srv.URL+"/v1/traces", []byte("not protobuf at all \xff\xff"), nil); resp.StatusCode != 400 {
		t.Errorf("bad body: %d", resp.StatusCode)
	}
	if st := r.Stats(); st.Rejected[RejectDecode] != 1 || st.Spans != 2 {
		t.Errorf("stats %+v", st)
	}
}

func TestAuthAndSizeLimits(t *testing.T) {
	r := New(Config{Token: "collector-token-123", MaxBodyBytes: 1024})
	srv := httptest.NewServer(r.HTTPHandler())
	defer srv.Close()
	if resp := post(t, srv.URL+"/v1/traces", otlptest.Traces(res, okSpan()), nil); resp.StatusCode != 401 {
		t.Errorf("no token: %d", resp.StatusCode)
	}
	auth := map[string]string{"Authorization": "Bearer collector-token-123"}
	if resp := post(t, srv.URL+"/v1/traces", otlptest.Traces(res, okSpan()), auth); resp.StatusCode != 200 {
		t.Errorf("token: %d", resp.StatusCode)
	}
	big := otlptest.Traces(res, func() []otlptest.SpanSpec {
		var s []otlptest.SpanSpec
		for i := 0; i < 50; i++ {
			s = append(s, okSpan())
		}
		return s
	}()...)
	if resp := post(t, srv.URL+"/v1/traces", big, auth); resp.StatusCode != 413 {
		t.Errorf("too large: %d", resp.StatusCode)
	}
	// A small gzip body that inflates past the limit is also refused.
	if resp := post(t, srv.URL+"/v1/traces", gz(big), map[string]string{"Authorization": "Bearer collector-token-123", "Content-Encoding": "gzip"}); resp.StatusCode != 413 {
		t.Errorf("gzip bomb: %d", resp.StatusCode)
	}
}

// With nobody consuming, the sender still gets an immediate success,
// ordinary data is shed and errors are kept.
func TestNeverBlocksAndKeepsErrors(t *testing.T) {
	r := New(Config{QueueBatches: 8, PriorityBatches: 64})
	srv := httptest.NewServer(r.HTTPHandler())
	defer srv.Close()
	start := time.Now()
	for i := 0; i < 2000; i++ {
		if resp := post(t, srv.URL+"/v1/traces", otlptest.Traces(res, okSpan()), nil); resp.StatusCode != 200 {
			t.Fatalf("request %d: %d", i, resp.StatusCode)
		}
	}
	if el := time.Since(start); el > 10*time.Second {
		t.Fatalf("2000 requests took %v", el)
	}
	if m := r.Mode(); m != Protective {
		t.Errorf("mode %s with a full queue", m)
	}
	for i := 0; i < 10; i++ {
		post(t, srv.URL+"/v1/traces", otlptest.Traces(res, errSpan()), nil)
	}
	st := r.Stats()
	if st.Dropped[DropProtective]+st.Dropped[DropReduced]+st.Dropped[DropQueueFull] == 0 {
		t.Errorf("expected drops, got %+v", st.Dropped)
	}
	if len(r.prio) != 10 {
		t.Errorf("error spans kept: %d of 10", len(r.prio))
	}
}

func TestSourceRateLimit(t *testing.T) {
	r := New(Config{SourceItemsPerSec: 5})
	srv := httptest.NewServer(r.HTTPHandler())
	defer srv.Close()
	for i := 0; i < 30; i++ {
		post(t, srv.URL+"/v1/traces", otlptest.Traces(res, okSpan()), map[string]string{"X-Source": "noisy"})
	}
	post(t, srv.URL+"/v1/traces", otlptest.Traces(res, errSpan()), map[string]string{"X-Source": "noisy"})
	st := r.Stats()
	if st.Dropped[DropRateLimited] == 0 || len(r.prio) != 1 {
		t.Fatalf("rate limit: %+v, prio %d", st.Dropped, len(r.prio))
	}
}

func grpcFrame(msg []byte, compressed bool) []byte {
	var hdr [5]byte
	if compressed {
		hdr[0] = 1
	}
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(msg)))
	return append(hdr[:], msg...)
}

// TestGRPCOverCleartextHTTP2 speaks gRPC the way the collector's otlp
// exporter does: HTTP/2 without TLS, gzip-compressed messages, trailers.
func TestGRPCOverCleartextHTTP2(t *testing.T) {
	r := New(Config{})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := Server(r.GRPCHandler())
	go srv.Serve(ln)
	defer srv.Close()

	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true)
	client := &http.Client{Transport: &http.Transport{Protocols: p}}
	call := func(path string, body []byte, enc string) (*http.Response, []byte) {
		req, _ := http.NewRequest(http.MethodPost, "http://"+ln.Addr().String()+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/grpc")
		req.Header.Set("TE", "trailers")
		if enc != "" {
			req.Header.Set("Grpc-Encoding", enc)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.ProtoMajor != 2 {
			t.Fatalf("expected HTTP/2, got %s", resp.Proto)
		}
		return resp, b
	}
	resp, body := call("/opentelemetry.proto.collector.trace.v1.TraceService/Export", grpcFrame(gz(otlptest.Traces(res, okSpan(), errSpan())), true), "gzip")
	if resp.Trailer.Get("Grpc-Status") != "0" || !bytes.Equal(body, []byte{0, 0, 0, 0, 0}) {
		t.Fatalf("status %q body %v", resp.Trailer.Get("Grpc-Status"), body)
	}
	resp, _ = call("/opentelemetry.proto.collector.logs.v1.LogsService/Export", grpcFrame([]byte("\xff\xff\xff"), false), "")
	if g := resp.Header.Get("Grpc-Status") + resp.Trailer.Get("Grpc-Status"); g != "3" {
		t.Errorf("bad payload status %q", g)
	}
	resp, _ = call("/some.Other/Method", grpcFrame(nil, false), "")
	if !strings.Contains(resp.Header.Get("Grpc-Status"), "12") {
		t.Errorf("unknown method status %q", resp.Header.Get("Grpc-Status"))
	}
	if st := r.Stats(); st.Spans != 2 {
		t.Errorf("spans %d", st.Spans)
	}
}

// Paused, every batch is dropped and counted as it arrives, nothing is
// queued, and the receiver still reports the data as received.
func TestPausedDropsEverythingAndCountsIt(t *testing.T) {
	r := New(Config{QueueBatches: 4})
	r.SetPaused(true)
	r.Offer(&telemetry.Batch{Spans: []telemetry.Span{{Name: "a"}, {Name: "b", Error: true}}})
	st := r.Stats()
	if !st.Paused || st.Dropped[DropPaused] != 2 || st.Accepted != 0 || st.Spans != 2 || st.LastReceived.IsZero() {
		t.Fatalf("paused stats = %+v", st)
	}
	r.SetPaused(false)
	r.Offer(&telemetry.Batch{Spans: []telemetry.Span{{Name: "c"}}})
	if st := r.Stats(); st.Paused || st.Accepted != 1 {
		t.Fatalf("after resuming = %+v", st)
	}
}

// Review C4: when every request slot is held (slow or stuck senders), a new
// export is answered "unavailable, retry" at once instead of waiting.
func TestBusyReceiverAnswersRetryAtOnce(t *testing.T) {
	r := New(Config{MaxConcurrent: 1})
	r.inflight <- struct{}{} // a slow sender holds the only slot
	httpSrv := httptest.NewServer(r.HTTPHandler())
	defer httpSrv.Close()
	start := time.Now()
	resp := post(t, httpSrv.URL+"/v1/traces", []byte("x"), nil)
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" || time.Since(start) > time.Second {
		t.Fatalf("busy HTTP: %d after %s", resp.StatusCode, time.Since(start))
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/opentelemetry.proto.collector.trace.v1.TraceService/Export", strings.NewReader(""))
	req.Header.Set("Content-Type", "application/grpc")
	r.GRPCHandler().ServeHTTP(rec, req)
	if rec.Header().Get("Grpc-Status") != "14" {
		t.Fatalf("busy gRPC status = %q", rec.Header().Get("Grpc-Status"))
	}
	<-r.inflight // the slow sender finishes
	if resp := post(t, httpSrv.URL+"/v1/traces", []byte("not protobuf"), nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("after the slot is free the request is read: %d", resp.StatusCode)
	}
	r.mu.Lock()
	busy := r.rejected[RejectBusy]
	r.mu.Unlock()
	if busy != 2 {
		t.Errorf("busy answers are counted: %d", busy)
	}
}

func TestServerBoundsSlowBodies(t *testing.T) {
	s := Server(http.NotFoundHandler())
	if s.ReadTimeout <= 0 || s.IdleTimeout <= 0 || s.ReadHeaderTimeout <= 0 || s.MaxHeaderBytes <= 0 {
		t.Fatalf("server limits: %+v", s)
	}
}
