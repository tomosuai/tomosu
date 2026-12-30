// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/slim/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/slim/otlp/trace/v1"

	"github.com/tomosuai/tomosu/engine/internal/otlptest"
)

func freePort(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
}

// testEngine is an engine run started by startEngine.
type testEngine struct {
	hp, gp, up string // OTLP/HTTP, OTLP/gRPC and UI ports
	ui         string // the console's base URL
	done       chan error
	cancel     context.CancelFunc
	out, errw  *syncBuf
}

// startEngine runs the engine with args(hp, gp, up) and waits until its
// console answers. freePort gives a port back before the engine binds it, so
// another process can take it in between; then the engine stops with
// "address already in use" and this tries again on new ports. Any other
// stop fails the test at once, with the engine's output.
func startEngine(t *testing.T, args func(hp, gp, up string) []string) *testEngine {
	t.Helper()
	probe := &http.Client{Timeout: 2 * time.Second}
	for attempt := 1; ; attempt++ {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		e := &testEngine{hp: freePort(t), gp: freePort(t), up: freePort(t), done: make(chan error, 1), cancel: cancel, out: &syncBuf{}, errw: &syncBuf{}}
		e.ui = "http://127.0.0.1:" + e.up
		go func() { e.done <- runEngineCtx(ctx, args(e.hp, e.gp, e.up), e.out, e.errw) }()
		var stopped error
		exited := false
		waitFor(t, func() bool {
			select {
			case stopped = <-e.done:
				exited = true
				return true
			default:
			}
			r, err := probe.Get(e.ui + "/api/runtime/status")
			if err != nil {
				return false
			}
			r.Body.Close()
			return r.StatusCode == 200
		})
		if !exited {
			return e
		}
		if attempt < 3 && errors.Is(stopped, syscall.EADDRINUSE) {
			t.Logf("attempt %d: %v; trying new ports", attempt, stopped)
			continue
		}
		t.Fatalf("engine stopped before the console came up: %v\n%s%s", stopped, e.out, e.errw)
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// TestRunReceivesAndLinks starts the engine, indexes a service, sends it
// OTLP/HTTP and checks the UI API shows the endpoint linked to its handler.
func TestRunReceivesAndLinks(t *testing.T) {
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "app.py"), []byte("from fastapi import FastAPI\napp = FastAPI()\n\n\n@app.post(\"/pay\")\ndef pay():\n    return 1\n"), 0o644)
	data := t.TempDir()
	if _, err := cli(t, "index", src, "--service", "shop", "--version", "v7", "--out", filepath.Join(data, "indexes", "shop.json")); err != nil {
		t.Fatal(err)
	}
	eng := startEngine(t, func(hp, gp, up string) []string {
		return []string{"--data-dir", data, "--otlp-http-port", hp, "--otlp-grpc-port", gp, "--ui", "127.0.0.1:" + up, "--trust", "/nonexistent"}
	})
	hp, ui, cancel, done := eng.hp, eng.ui, eng.cancel, eng.done

	body := otlptest.Traces(otlptest.Res{Service: "shop", Version: "v7", Env: "test"}, otlptest.SpanSpec{Name: "POST /pay", Kind: tracepb.Span_SPAN_KIND_SERVER,
		Dur: 20 * time.Millisecond, Attrs: []*commonpb.KeyValue{otlptest.KV("http.request.method", "POST"), otlptest.KV("http.route", "/pay")}})
	resp, err := http.Post("http://127.0.0.1:"+hp+"/v1/traces", "application/x-protobuf", bytes.NewReader(body))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("export: %v %v", err, resp)
	}
	var svcs struct {
		Services []struct {
			ID              int64
			Name            string
			LinkedEndpoints int `json:"linked_endpoints"`
			Code            struct{ Match string }
		}
	}
	waitFor(t, func() bool {
		r, err := http.Get(ui + "/api/runtime/services")
		if err != nil {
			return false
		}
		defer r.Body.Close()
		json.NewDecoder(r.Body).Decode(&svcs)
		return len(svcs.Services) == 1 && svcs.Services[0].LinkedEndpoints == 1
	})
	if svcs.Services[0].Code.Match != "version" {
		t.Errorf("code match %q", svcs.Services[0].Code.Match)
	}
	page, _ := http.Get(ui + fmt.Sprintf("/services/%d", svcs.Services[0].ID))
	b, _ := io.ReadAll(page.Body)
	if !bytes.Contains(b, []byte("pay</strong>")) {
		t.Errorf("service page does not show the linked handler")
	}
	// Runtime leads to fixes the way Pre-Merge does.
	if !bytes.Contains(b, []byte(`id="fix">What to fix`)) || !bytes.Contains(b, []byte("No signal is firing on this service.")) {
		t.Errorf("service page has no What to fix section")
	}
	list, _ := http.Get(ui + "/")
	lb, _ := io.ReadAll(list.Body)
	if !bytes.Contains(lb, []byte("<th>To fix</th>")) {
		t.Errorf("runtime list has no To fix column")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(200 * time.Millisecond)
	}
}
