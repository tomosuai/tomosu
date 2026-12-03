// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// guidanceID scans the marker fixture (no fix template) and returns its one
// finding's id.
func guidanceID(t *testing.T, rulesDir, src, data string) string {
	t.Helper()
	out, err := cli(t, "scan", src, "--rules", rulesDir, "--data-dir", data, "--format", "json")
	if err != nil && !strings.Contains(err.Error(), "exit") {
		t.Fatal(err)
	}
	var rep struct {
		Findings []struct {
			ID  string
			Fix struct{ Kind string }
		}
	}
	json.Unmarshal([]byte(out[:strings.LastIndex(out, "}")+1]), &rep)
	if len(rep.Findings) != 1 || rep.Findings[0].Fix.Kind != "guidance" {
		t.Fatalf("want one guidance-only finding:\n%s", out)
	}
	return rep.Findings[0].ID
}

// fakeModel answers like an OpenAI-compatible endpoint with code, recording
// what it was sent.
func fakeModel(t *testing.T, code string, hits *int32, body *string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(hits, 1)
		b, _ := io.ReadAll(r.Body)
		*body = string(b)
		reply, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": "```python\n" + code + "\n```"}}}})
		w.Write(reply)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFixDraftOffSendsNothing(t *testing.T) {
	rulesDir, src := scanFixture(t)
	data := t.TempDir()
	id := guidanceID(t, rulesDir, src, data)
	var hits int32
	var body string
	srv := fakeModel(t, "", &hits, &body)
	t.Setenv(brand.Env("MODELS_PROVIDER"), "")
	t.Setenv(brand.Env("MODELS_BASE_URL"), srv.URL)
	out, err := cli(t, "fix", "draft", id, src, "--rules", rulesDir, "--data-dir", data)
	if err == nil || !strings.Contains(err.Error(), "off") {
		t.Fatalf("want an 'off' error, got %v\n%s", err, out)
	}
	if hits != 0 {
		t.Fatal("a request was sent while drafts are off")
	}
}

func TestFixDraftVerifiedAndNeverApplied(t *testing.T) {
	rulesDir, src := scanFixture(t)
	data := t.TempDir()
	id := guidanceID(t, rulesDir, src, data)
	before, _ := os.ReadFile(filepath.Join(src, "svc", "client.py"))
	var hits int32
	var body string
	srv := fakeModel(t, "def fetch(u):\n    return requests.get(u, timeout=10)", &hits, &body)
	patch := filepath.Join(t.TempDir(), "draft.patch")
	out, err := cli(t, "fix", "draft", id, src, "--rules", rulesDir, "--data-dir", data,
		"--provider", "openai-compatible", "--model", "local", "--base-url", srv.URL, "--out", patch)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"AI-drafted", "Unverified", "timeout=10", "only adds code"} {
		if !strings.Contains(out, want) {
			t.Errorf("output misses %q:\n%s", want, out)
		}
	}
	after, _ := os.ReadFile(filepath.Join(src, "svc", "client.py"))
	if string(after) != string(before) {
		t.Fatal("the draft was applied to the checkout")
	}
	if p, _ := os.ReadFile(patch); !strings.Contains(string(p), "+    return requests.get(u, timeout=10)") {
		t.Fatalf("patch file:\n%s", p)
	}
	// Only the function and imports went out; never the detection logic or
	// any other function in the file.
	for _, banned := range []string{"LOGICMARKER", "site.callee", "def ok("} {
		if strings.Contains(body, banned) {
			t.Errorf("the request carried %q:\n%s", banned, body)
		}
	}
	if !strings.Contains(body, "def fetch(u)") || !strings.Contains(body, "import requests") {
		t.Errorf("the request lacks the function or imports:\n%s", body)
	}
}

func TestFixDraftRejectsUnsafeDrafts(t *testing.T) {
	cases := map[string]string{
		"signature changes": "def fetch(u, retries=3):\n    return requests.get(u, timeout=10)",
		"does not resolve":  "def fetch(u):\n    return requests.get(u)  # unchanged",
		"does not parse":    "def fetch(u):\n    return requests.get(u, timeout=10",
	}
	for name, code := range cases {
		rulesDir, src := scanFixture(t)
		data := t.TempDir()
		id := guidanceID(t, rulesDir, src, data)
		before, _ := os.ReadFile(filepath.Join(src, "svc", "client.py"))
		var hits int32
		var body string
		srv := fakeModel(t, code, &hits, &body)
		out, err := cli(t, "fix", "draft", id, src, "--rules", rulesDir, "--data-dir", data,
			"--provider", "openai-compatible", "--model", "local", "--base-url", srv.URL)
		if err == nil || !strings.Contains(err.Error(), "rejected") {
			t.Errorf("%s: want the draft rejected, got %v\n%s", name, err, out)
		}
		if after, _ := os.ReadFile(filepath.Join(src, "svc", "client.py")); string(after) != string(before) {
			t.Errorf("%s: the checkout changed", name)
		}
	}
}

func TestFixDraftPrefersTheTemplate(t *testing.T) {
	rulesDir, src, data := fixFixture(t)
	id := onlyID(t, rulesDir, src, data)
	var hits int32
	var body string
	srv := fakeModel(t, "x", &hits, &body)
	out, err := cli(t, "fix", "draft", id, src, "--rules", rulesDir, "--data-dir", data,
		"--provider", "openai-compatible", "--model", "local", "--base-url", srv.URL)
	if err != nil || !strings.Contains(out, "drop-in template fix") || hits != 0 {
		t.Fatalf("want a pointer to the template and no request; err=%v hits=%d\n%s", err, hits, out)
	}
}
