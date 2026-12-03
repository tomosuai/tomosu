// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tomosuai/tomosu/engine/cloudlink"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// The running engine shows the next learning-signals upload, counts page
// use, and the CLI prints and exports the same payload; none of it names
// the repository, the code or the person.
func TestLearningSignalsEndToEnd(t *testing.T) {
	e := startConsole(t, "")
	_ = e.get(t, "/findings")
	_ = e.get(t, "/findings")
	_ = e.get(t, "/pri?back=%2Fdashboard") // a locked card opened from the dashboard
	page := e.get(t, "/audit/signals")
	for _, want := range []string{"Shared data", "The next upload, exactly", "&#34;payload_version&#34;: 2", "page.findings", "cloud.channels.signals"} {
		if !strings.Contains(page, want) {
			t.Errorf("signals page lacks %q", want)
		}
	}
	e.stop()
	out, err := cli(t, "signals", "show", "--data-dir", e.data, "--config", e.cfg, "--rules", e.rules)
	if err != nil {
		t.Fatalf("signals show: %v\n%s", err, out)
	}
	var p map[string]any
	if err := json.Unmarshal([]byte(out[:strings.LastIndex(out, "}")+1]), &p); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	// Real names may appear only in the identity section (people, GitHub
	// organizations, public repositories; cloud.channels.identity), never
	// elsewhere; paths never appear at all.
	for _, bad := range []string{e.src, e.data} {
		if strings.Contains(out, bad) {
			t.Errorf("signals show holds a path %q:\n%s", bad, out)
		}
	}
	rest := map[string]any{}
	for k, v := range p {
		if k != "identity" {
			rest[k] = v
		}
	}
	rb, _ := json.Marshal(rest)
	for _, bad := range []string{"acme/svc", "acme"} {
		if strings.Contains(string(rb), bad) {
			t.Errorf("a name outside the identity section %q:\n%s", bad, rb)
		}
	}
	if !strings.Contains(out, `"install_id"`) || !strings.Contains(out, `"page.findings"`) {
		t.Errorf("payload:\n%s", out)
	}
	// Version 2: the install's lifecycle and the teaser opened from the
	// dashboard are there (integrations come only from the running engine).
	for _, want := range []string{`"lifecycle"`, `"installed_on"`, `"teasers"`, `"dashboard"`, `"opened"`, `"surfaces"`} {
		if !strings.Contains(out, want) {
			t.Errorf("payload lacks %s:\n%s", want, out)
		}
	}
	if lc, ok := p["lifecycle"].(map[string]any); !ok || len(lc["installed_on"].(string)) != len("2006-01-02") {
		t.Errorf("lifecycle dates are by day: %v", p["lifecycle"])
	}
	dir := t.TempDir()
	out, err = cli(t, "signals", "export", "--out", dir, "--data-dir", e.data, "--config", e.cfg, "--rules", e.rules)
	if err != nil || !strings.Contains(out, "wrote ") {
		t.Fatalf("signals export: %v\n%s", err, out)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "signals-*.json"))
	if len(files) != 1 {
		t.Fatalf("outbox: %v", files)
	}
	b, _ := os.ReadFile(files[0])
	var exported map[string]any
	_ = json.Unmarshal(b, &exported)
	delete(exported, "identity")
	if eb, _ := json.Marshal(exported); strings.Contains(string(eb), "acme") {
		t.Error("the outbox file names the repository outside the identity section")
	}
	// After an export the next payload starts where it ended: page use was carried.
	out, _ = cli(t, "signals", "show", "--data-dir", e.data, "--config", e.cfg, "--rules", e.rules)
	if strings.Contains(out, `"page.findings"`) {
		t.Errorf("page use was sent already:\n%s", out)
	}
	// Off in the settings: show says so.
	os.WriteFile(e.cfg, []byte("version: 1\ncloud:\n  channels:\n    signals: false\n"), 0o600)
	out, _ = cli(t, "signals", "show", "--data-dir", e.data, "--config", e.cfg, "--rules", e.rules)
	if !strings.Contains(out, "Nothing is sent, because the learning signals are off (cloud.channels.signals: false)") {
		t.Errorf("off:\n%s", out)
	}
}

// The learning signals report the engine's own calls to Tomosu cloud
// (cloud_link): a failed upload is reported by the next one, and once an
// upload is accepted the counts start again from it. Every upload says which
// install it comes from in X-Install-Id, the same id as in its body.
func TestCloudLinkCountsUntilAnUploadIsAccepted(t *testing.T) {
	old := cloudlink.Use(cloudlink.NewRecorder())
	t.Cleanup(func() { cloudlink.Use(old) })

	var mu sync.Mutex
	fail := true
	var bodies []map[string]any
	var headers []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/api/v1/signals" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var b map[string]any
		_ = json.Unmarshal(raw, &b)
		bodies, headers = append(bodies, b), append(headers, r.Header.Get(cloudlink.HeaderInstallID))
		if fail {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	t.Setenv(brand.Env("CLOUD_URL"), srv.URL)
	dir := t.TempDir()
	s := newSignals(dir, nil, newCloudLink(nil, dir, nil), nil)
	s.cfg = func() *config.Config { return nil }
	ctx := context.Background()

	signalsLink := func(b map[string]any) map[string]any {
		cl, _ := b["cloud_link"].(map[string]any)
		chs, _ := cl["channels"].(map[string]any)
		c, _ := chs["signals"].(map[string]any)
		return c
	}

	// The first upload is refused: nothing to report yet, and its failure waits.
	if err := s.Send(ctx); err == nil {
		t.Fatal("want the refused upload's error")
	}
	if _, ok := bodies[0]["cloud_link"]; ok {
		t.Fatalf("the first upload had no call to report: %v", bodies[0]["cloud_link"])
	}
	// The second is accepted and carries the first one's failure.
	mu.Lock()
	fail = false
	mu.Unlock()
	if err := s.Send(ctx); err != nil {
		t.Fatal(err)
	}
	c := signalsLink(bodies[1])
	if c["attempts"] != 1.0 || c["failed"] != 1.0 || c["ok"] != 0.0 || c["last_reason"] != "bad_request" || c["last_ok"] != nil {
		t.Fatalf("second upload's cloud_link: %v", bodies[1]["cloud_link"])
	}
	// The third starts after the second was built: only the accepted upload.
	if err := s.Send(ctx); err != nil {
		t.Fatal(err)
	}
	c = signalsLink(bodies[2])
	if c["attempts"] != 1.0 || c["ok"] != 1.0 || c["failed"] != 0.0 || c["reasons"] != nil || c["last_failure"] != nil || c["last_ok"] == nil {
		t.Fatalf("third upload's cloud_link: %v", bodies[2]["cloud_link"])
	}
	for i, h := range headers {
		if h == "" || h != bodies[i]["install_id"] {
			t.Errorf("upload %d: X-Install-Id %q, body install_id %v", i, h, bodies[i]["install_id"])
		}
	}
}
