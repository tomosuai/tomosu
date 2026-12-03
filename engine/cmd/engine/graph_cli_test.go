// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGraphCLI(t *testing.T) {
	dir := t.TempDir()
	ix := filepath.Join(dir, "index.json")
	var out, errw bytes.Buffer
	if err := run([]string{"index", "--repo", "demo/shop", "--out", ix, "../../../demo/shop"}, &out, &errw); err != nil {
		t.Fatalf("index: %v %s", err, errw.String())
	}
	out.Reset()
	if err := run([]string{"graph", ix}, &out, &errw); err != nil || !strings.Contains(out.String(), "function") || !strings.Contains(out.String(), "connections") {
		t.Fatalf("summary: %v %s", err, out.String())
	}
	cy := filepath.Join(dir, "g.cypher")
	out.Reset()
	if err := run([]string{"graph", "--format", "cypher", "--out", cy, ix}, &out, &errw); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(cy); !strings.Contains(string(b), "MERGE (n:Repository {id: 'repo:demo/shop'})") {
		t.Fatalf("cypher: %.200s", b)
	}
	out.Reset()
	if err := run([]string{"graph", "--view", "system", "--format", "json", ix}, &out, &errw); err != nil || !strings.Contains(out.String(), `"type": "area"`) || !strings.Contains(out.String(), "Checkout") {
		t.Fatalf("system view: %v %.300s", err, out.String())
	}
	out.Reset()
	if err := run([]string{"graph", ix}, &out, &errw); err != nil || !strings.Contains(out.String(), "business areas: ") {
		t.Fatalf("summary lists the areas: %v %s", err, out.String())
	}
	if err := run([]string{"graph", "--view", "area", "--area", "nope", ix}, &out, &errw); err == nil {
		t.Fatal("unknown area")
	}
	if err := run([]string{"graph"}, &out, &errw); err == nil {
		t.Fatal("no source is a usage error")
	}
	if err := run([]string{"graph", "--focus", "nope", ix}, &out, &errw); err == nil {
		t.Fatal("unknown focus")
	}
}

func TestGraphCLIActions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/graph/actions" || r.URL.Query().Get("area") != "Checkout" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"total":1,"actions":[{"lane_label":"Fix now · runtime","title":"Retry without backoff","detail":"Critical · Checkout","button":"Accept fix →","href":"/findings/f-1"}]}`))
	}))
	defer srv.Close()
	var out bytes.Buffer
	if err := runGraph([]string{"--engine", srv.URL, "--actions", "--area", "Checkout"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Needs you: 1", "[Fix now · runtime] Retry without backoff", "Accept fix /findings/f-1"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if err := runGraph([]string{"--actions"}, io.Discard, io.Discard); err == nil {
		t.Error("--actions without --engine is a usage error")
	}
}
