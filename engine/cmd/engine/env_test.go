// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// unsetAfter removes variables a .env file put into the process environment,
// so they do not leak into other tests.
func unsetAfter(t *testing.T, names ...string) {
	t.Cleanup(func() {
		for _, n := range names {
			os.Unsetenv(n)
		}
	})
}

func TestScanSettingsFromDotEnv(t *testing.T) {
	rulesDir, src := scanFixture(t)
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv(brand.Env("CONFIG"), "")
	format, path, rules := brand.Env("SCAN_FORMAT"), brand.Env("PATH"), brand.Env("RULES")
	unsetAfter(t, format, path, rules)
	os.WriteFile(".env", []byte(format+"=json\n"+path+"="+src+"\n"+rules+"="+rulesDir+"\n"), 0o600)

	// No config file and no arguments: everything comes from .env.
	out, err := cli(t, "scan")
	if err != nil && exitCode(err) != exitFindings {
		t.Fatalf("%v\n%s", err, out)
	}
	var rep struct {
		Findings []json.RawMessage `json:"findings"`
	}
	if jerr := json.Unmarshal([]byte(out[strings.Index(out, "{"):]), &rep); jerr != nil || len(rep.Findings) == 0 {
		t.Fatalf("want a JSON report with findings from .env settings: %v\n%s", jerr, out)
	}

	// A flag still wins over .env.
	out, _ = cli(t, "scan", "--format", "text")
	if strings.HasPrefix(strings.TrimSpace(out), "{") {
		t.Fatalf("--format text was overridden by .env:\n%s", out)
	}
}

func TestConfigCheckShowsSourcesAndMasksKeys(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv(brand.Env("CONFIG"), "")
	if _, err := cli(t, "config", "init"); err != nil {
		t.Fatal(err)
	}
	key := "sk-secret-value-1234567890"
	t.Setenv(brand.Env("LLM_API_KEY"), key)
	t.Setenv(brand.Env("LLM_MAX_CALLS"), "7")
	out, err := cli(t, "config", "check")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, key) {
		t.Fatalf("config check printed the key:\n%s", out)
	}
	for _, want := range []string{"llm.max_calls", "7", "env " + brand.Env("LLM_MAX_CALLS"), "llm.api_key"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	all, _ := cli(t, "config", "check", "--all")
	if !strings.Contains(all, "llm.show_suggested") || !strings.Contains(all, "default") {
		t.Errorf("--all should list defaults:\n%s", all)
	}
}

func TestConfigInitEnv(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	out, err := cli(t, "config", "init", "--env")
	if err != nil || !strings.Contains(out, ".env.example") {
		t.Fatalf("%v\n%s", err, out)
	}
	b, _ := os.ReadFile(".env.example")
	for _, v := range []string{"LLM_ENABLED=", "LLM_VALIDATE=", "RUN_LISTEN=", "DATA_DIR="} {
		if !strings.Contains(string(b), brand.Env(v)) {
			t.Errorf("%s missing", v)
		}
	}
	if _, err := cli(t, "config", "init", "--env"); exitCode(err) != exitScanError {
		t.Errorf("must not overwrite without --force: %v", err)
	}
}

// app run never reads .env: its working folder is a pull request's code.
func TestNoDotEnvCommands(t *testing.T) {
	for args, want := range map[string]bool{"app run": true, "app run --dry-run": true, "app serve": false, "app": false, "scan": false, "run": false} {
		if got := skipsDotEnv(strings.Fields(args)); got != want {
			t.Errorf("skipsDotEnv(%q) = %v", args, got)
		}
	}
}
