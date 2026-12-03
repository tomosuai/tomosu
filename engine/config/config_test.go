// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package config

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// write puts a config file in a fresh folder, with a src folder next to it.
func write(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTheTemplateIsAValidConfig(t *testing.T) {
	p := write(t, Template())
	c, err := Load(p)
	if err != nil {
		t.Fatalf("the template that `config init` writes must load: %v", err)
	}
	if c.LLM.Enabled {
		t.Fatal("the template must ship with the model off")
	}
	if got, err := c.ScanPath(); err != nil || got != filepath.Dir(p) {
		t.Fatalf("path . should resolve to the config's folder, got %q, %v", got, err)
	}
}

func TestInvalidConfigsSayWhatIsWrong(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"empty", "", "empty"},
		{"only a comment", "# nothing\n", "empty"},
		{"bad yaml", "version: [1\n", "not valid"},
		{"unknown key", "version: 1\nlanguage: go\n", "out of date"},
		{"no version", "path: .\n", "version is missing"},
		{"old version", "version: 0\n", "version is missing"},
		{"future version", "version: 2\n", "not supported"},
		{"bad format", "version: 1\nformat: xml\n", "format"},
		{"negative cap", "version: 1\nllm:\n  max_calls: -1\n", "negative"},
		{"negative batch size", "version: 1\nllm:\n  max_batch_tokens: -5\n", "negative"},
		{"batch size too small", "version: 1\nllm:\n  max_batch_tokens: 200\n", "too small"},
		{"bad source", "version: 1\nrun:\n  sources: [nodir]\n", "repo=folder"},
		{"enabled without key", "version: 1\nllm:\n  enabled: true\n  model: m\n  api_key: ${TEST_UNSET_KEY_VAR}\n", "no API key"},
		{"enabled without model", "version: 1\nllm:\n  enabled: true\n  api_key: abc\n", "model"},
	}
	t.Setenv("OPENAI_API_KEY", "")
	for _, tc := range cases {
		_, err := Load(write(t, tc.body))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want an error containing %q, got %v", tc.name, tc.want, err)
		}
	}
}

func TestTheKeyComesFromTheEnvironmentAndIsNeverInAnError(t *testing.T) {
	t.Setenv("MY_TEST_KEY", "sk-test-secret-value-1234567890")
	c, err := Load(write(t, "version: 1\nllm:\n  enabled: true\n  model: m\n  api_key: ${MY_TEST_KEY}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.ModelsConfig().APIKey != "sk-test-secret-value-1234567890" {
		t.Fatal("${VAR} was not expanded")
	}
	// The provider's usual variable is the fallback for an empty key.
	t.Setenv("OPENAI_API_KEY", "sk-fallback-secret-1234567890")
	c, err = Load(write(t, "version: 1\nllm:\n  enabled: true\n  model: m\n"))
	if err != nil || c.LLM.APIKey != "sk-fallback-secret-1234567890" {
		t.Fatalf("OPENAI_API_KEY should be the fallback: %v", err)
	}
	// A broken config with a literal key must not echo the key.
	_, err = Load(write(t, "version: 1\nformat: xml\nllm:\n  api_key: sk-literal-secret-1234567890\n"))
	if err == nil || strings.Contains(err.Error(), "sk-literal") {
		t.Fatalf("an error must not contain the key: %v", err)
	}
}

func TestADisabledModelNeedsNoKey(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	c, err := Load(write(t, "version: 1\nllm:\n  enabled: false\n"))
	if err != nil {
		t.Fatalf("a config with the model off must not need a key: %v", err)
	}
	if c.LLM.Timeout != DefaultTimeout || c.LLM.MaxFunctions != DefaultMaxFunctions || c.LLM.MaxCalls != DefaultMaxCalls || c.LLM.MaxBatchTokens != DefaultMaxBatchTokens {
		t.Fatalf("defaults not applied: %+v", c.LLM)
	}
}

func TestOpenAICompatibleNeedsABaseURLNotAKey(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	_, err := Load(write(t, "version: 1\nllm:\n  enabled: true\n  provider: openai-compatible\n  model: m\n  base_url: http://llm.internal/v1\n"))
	if err != nil {
		t.Fatalf("a self-hosted endpoint needs no key: %v", err)
	}
}

func TestPathChecks(t *testing.T) {
	c, err := Load(write(t, "version: 1\npath: src\n"))
	if err != nil {
		t.Fatal(err)
	}
	if p, err := c.ScanPath(); err != nil || filepath.Base(p) != "src" {
		t.Fatalf("relative path: %q %v", p, err)
	}
	for name, body := range map[string]string{
		"missing":      "version: 1\npath: nowhere\n",
		"not a folder": "version: 1\npath: config.yaml\n",
		"unset":        "version: 1\n",
	} {
		c, err := Load(write(t, body))
		if err != nil {
			t.Fatalf("%s: loading should succeed; the path is checked when scan needs it: %v", name, err)
		}
		if _, err := c.ScanPath(); err == nil {
			t.Errorf("%s: want an error from ScanPath", name)
		}
	}
}

func TestPortsDistinguishDisabledFromMissing(t *testing.T) {
	c, err := Load(write(t, "version: 1\nrun:\n  otlp_grpc_port: \"\"\n  otlp_http_port: 4318\n"))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, s := range c.RunSettings() {
		got[s.Flag] = s.Value
	}
	if v, ok := got["otlp-grpc-port"]; !ok || v != "" {
		t.Errorf("an empty port must be passed through to disable it: %v", got)
	}
	if got["otlp-http-port"] != "4318" {
		t.Errorf("an unquoted number must still load: %v", got)
	}
	if _, ok := got["ui"]; ok {
		t.Errorf("a missing key must leave the flag's default alone: %v", got)
	}
}

func TestFindOrder(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv(brand.Env("CONFIG"), "")
	if _, _, err := Find(""); err != ErrNotFound {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	os.WriteFile(DefaultFile, []byte("version: 1\n"), 0o600)
	if p, explicit, err := Find(""); err != nil || p != DefaultFile || explicit {
		t.Fatalf("default file: %q %v %v", p, explicit, err)
	}
	other := filepath.Join(dir, "other.yaml")
	os.WriteFile(other, []byte("version: 1\n"), 0o600)
	t.Setenv(brand.Env("CONFIG"), other)
	if p, explicit, err := Find(""); err != nil || p != other || !explicit {
		t.Fatalf("env var: %q %v %v", p, explicit, err)
	}
	flagged := filepath.Join(dir, "flagged.yaml")
	os.WriteFile(flagged, []byte("version: 1\n"), 0o600)
	if p, _, err := Find(flagged); err != nil || p != flagged {
		t.Fatalf("the flag must beat the environment: %q %v", p, err)
	}
	if _, explicit, err := Find(filepath.Join(dir, "gone.yaml")); err == nil || !explicit || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("a named file that is missing must say so: %v", err)
	}
}

func TestAKeyInAReadableFileWarns(t *testing.T) {
	p := write(t, "version: 1\nllm:\n  api_key: sk-literal-secret-1234567890\n")
	os.Chmod(p, 0o644)
	c, err := Load(p)
	if err != nil || len(c.Warnings) != 1 || strings.Contains(c.Warnings[0], "sk-literal") {
		t.Fatalf("want one warning that omits the key: %v %v", err, c)
	}
	os.Chmod(p, 0o600)
	if c, _ := Load(p); len(c.Warnings) != 0 {
		t.Fatalf("a private file must not warn: %v", c.Warnings)
	}
}

func TestOverlayLetsTheCommandLineWin(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	format := fs.String("format", "text", "")
	repo := fs.String("repo", "", "")
	tests := fs.Bool("include-tests", false, "")
	var excl multi
	fs.Var(&excl, "exclude", "")
	if err := fs.Parse([]string{"--format", "text"}); err != nil {
		t.Fatal(err)
	}
	err := Overlay(fs, "config.yaml", []Setting{{"format", "json"}, {"repo", "r"}, {"include-tests", "true"}, {"exclude", "a"}, {"exclude", "b"}})
	if err != nil {
		t.Fatal(err)
	}
	if *format != "text" {
		t.Errorf("an explicit --format text must beat the config, got %q", *format)
	}
	if *repo != "r" || !*tests || len(excl) != 2 {
		t.Errorf("config values should fill unset flags: %q %v %v", *repo, *tests, excl)
	}
	bad := flag.NewFlagSet("t", flag.ContinueOnError)
	bad.Bool("include-tests", false, "")
	if err := Overlay(bad, "config.yaml", []Setting{{"include-tests", "maybe"}}); err == nil || !strings.Contains(err.Error(), "config.yaml") {
		t.Errorf("a bad value must name the file: %v", err)
	}
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func TestTimeoutIsParsed(t *testing.T) {
	c, err := Load(write(t, "version: 1\nllm:\n  timeout: 5s\n"))
	if err != nil || c.LLM.Timeout != 5*time.Second {
		t.Fatalf("%v %v", err, c)
	}
}

func TestKeyFollowsTheProvider(t *testing.T) {
	l := LLM{Provider: "openai", APIKey: "generic", AnthropicAPIKey: "ant", OpenAIAPIKey: "oai"}
	if l.Key() != "oai" {
		t.Fatalf("openai uses its own key: %q", l.Key())
	}
	l.Provider = "anthropic"
	if l.Key() != "ant" {
		t.Fatalf("anthropic uses its own key: %q", l.Key())
	}
	l.AnthropicAPIKey = ""
	if l.Key() != "generic" {
		t.Fatalf("without its own key, api_key is used: %q", l.Key())
	}
}
