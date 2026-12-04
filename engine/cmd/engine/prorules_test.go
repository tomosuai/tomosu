// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/models"
	"github.com/tomosuai/tomosu/engine/prorules"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Pro rules join the rules every scan uses, and nothing the console shows
// about them holds their detection logic.
func TestProRulesJoinTheRulesAndNeverShowTheirLogic(t *testing.T) {
	dir := t.TempDir()
	kit, err := prorules.NewTestKit(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	live := &liveRules{}
	live.set(&ruleSource{version: "community/1", checks: []*rules.Check{{ID: "01.timeout", Name: "Timeout", Kind: rules.KindPreMerge, Tier: rules.TierCommunity, Status: rules.StatusActive}}})
	before, v0 := live.Current()

	pro := prorules.ProChecks(kit.Bundle)
	live.setPro(pro, "pro-test-1")
	all, v1 := live.Current()
	if len(all) != len(before)+1 || v1 != v0+"+pro:pro-test-1" {
		t.Fatalf("current: %d checks, version %s", len(all), v1)
	}

	store, err := graph.Open(filepath.Join(dir, "graph.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	code := codestore.Open(filepath.Join(dir, "idx"), nil)
	recs := book.New(book.Config{Code: code, Rules: live, Store: store, Runtime: func(string) ([]finding.Finding, error) { return nil, nil }})
	c := &console{dataDir: dir, live: live, recs: recs, store: store}
	var found bool
	for _, r := range c.Rules() {
		if r.ID == "08.redis-no-timeout" {
			found = r.Pro
		}
	}
	if !found {
		t.Fatal("the Pro rule is in the catalogue, marked Pro")
	}
	d, err := c.Rule("08.redis-no-timeout")
	if err != nil || d == nil {
		t.Fatalf("rule detail: %v", err)
	}
	b, _ := json.Marshal(d)
	if strings.Contains(string(b), "pro-secret-marker") || d.YAML != "" {
		t.Fatal("the rule page shows Pro detection logic")
	}
	if _, err := c.CustomizeRule("08.redis-no-timeout", "test"); err == nil {
		t.Error("a Pro rule cannot be copied")
	}
	// Taking them out leaves the community rules as they were.
	live.setPro(nil, "")
	if after, v := live.Current(); len(after) != len(before) || v != v0 {
		t.Error("without Pro rules the rules are as before")
	}
}

// `scan` (CI, servers) gets the Pro rules and prompts with a license key, from the cloud, and shows no Pro logic. Without
// a key, scan is exactly as before and never asks the cloud.
func TestScanUsesProRulesOnlyWithALicenseKey(t *testing.T) {
	rulesDir, src := scanFixture(t)
	os.WriteFile(filepath.Join(src, "svc", "cache.py"), []byte("import redis\n\n\ndef conn():\n    return redis.Redis(host=\"x\")\n"), 0o644)
	keyDir := t.TempDir()
	kit, err := prorules.NewTestKit(keyDir)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var auth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		auth.Store(r.Header.Get("Authorization"))
		var req prorules.Request
		_ = json.NewDecoder(r.Body).Decode(&req)
		yaml, _ := os.ReadFile(filepath.Join("..", "..", "prorules", "testdata", "node-golden", "rules", "relpatterndetectors", "08.redis-no-timeout", "check.yaml"))
		files := map[string]string{"redis/check.yaml": string(yaml), "prompts/review.txt": "{{default}}\nPRO-PROMPT-SECRET"}
		e, err := prorules.SealFiles(kit.Signer, files, []prorules.RuleInfo{{ID: "08.redis-no-timeout", Name: "Redis client without a socket timeout"}}, req.InstallKey, "pro-t1", "acct", "wm", time.Now(), time.Now().Add(24*time.Hour))
		if err != nil {
			t.Error(err)
		}
		_ = json.NewEncoder(w).Encode(prorules.Response{Status: prorules.AnswerOK, Envelope: e})
	}))
	defer srv.Close()
	t.Setenv(brand.Env("CLOUD_URL"), srv.URL)
	data := t.TempDir()
	pub := filepath.Join(keyDir, "signing-key.pub.json")

	// Without a license key: unchanged, and the cloud is never asked.
	out, err := cli(t, "scan", src, "--rules", rulesDir, "--format", "json", "--data-dir", data, "--trust", pub)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "08.redis-no-timeout") || calls.Load() != 0 {
		t.Fatalf("Pro rules without a license key (calls %d)", calls.Load())
	}

	t.Setenv(brand.Env("CLOUD_LICENSE_KEY"), "tmsk_test")
	defer models.SetPromptOverrides(nil)
	for _, f := range []string{"json", "sarif", "text"} {
		out, err = cli(t, "scan", src, "--rules", rulesDir, "--format", f, "--data-dir", data, "--trust", pub)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if !strings.Contains(out, "08.redis-no-timeout") {
			t.Fatalf("%s: the Pro rule did not run:\n%s", f, out)
		}
		if strings.Contains(out, "socket_timeout\" in") || strings.Contains(out, "pro-secret-marker") || strings.Contains(out, "PRO-PROMPT-SECRET") {
			t.Fatalf("%s output shows Pro logic or prompt text", f)
		}
	}
	if a, _ := auth.Load().(string); a != "License tmsk_test" {
		t.Errorf("header %q", a)
	}
	if !models.ProPromptsActive() {
		t.Error("the Pro prompts were not put in use")
	}
	// Nothing readable in the data folder.
	_ = filepath.Walk(data, func(p string, fi os.FileInfo, _ error) error {
		if fi != nil && !fi.IsDir() {
			b, _ := os.ReadFile(p)
			if strings.Contains(string(b), "pro-secret-marker") || strings.Contains(string(b), "PRO-PROMPT-SECRET") {
				t.Errorf("%s holds Pro content in the clear", p)
			}
		}
		return nil
	})
}

func TestProHealthSaysWhatToFix(t *testing.T) {
	now := time.Now()
	if name, _, _, _, _ := proHealth(prorules.Status{}, now); name != "" {
		t.Error("a community install without Pro has no Pro line")
	}
	_, d, fix, ok, _ := proHealth(prorules.Status{Entitled: true, Active: true, Checks: 3, Version: "v", Source: "license key", Prompts: 2, ExpiresAt: now.Add(10 * 24 * time.Hour)}, now)
	if !ok || fix != "" || !strings.Contains(d, "3 in use with the license key") || !strings.Contains(d, "2 Pro prompt") {
		t.Errorf("active: %q", d)
	}
	_, _, fix, ok, _ = proHealth(prorules.Status{Entitled: true, LastError: cloudclient.ErrLicenseRefused.Error()}, now)
	if ok || !strings.Contains(fix, "create a new license key") {
		t.Errorf("refused key fix: %q", fix)
	}
	_, _, fix, _, warn := proHealth(prorules.Status{Entitled: true, Active: true, ExpiresAt: now.Add(10 * 24 * time.Hour), LastError: "this license key is already used by its maximum of 10 engines"}, now)
	if !warn || !strings.Contains(fix, "remove an engine") {
		t.Errorf("limit fix: %q", fix)
	}
}
