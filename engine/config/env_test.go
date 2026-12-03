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

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

func TestParseDotEnv(t *testing.T) {
	in := `# comment
A=1
export B = two
C="quoted # not a comment\nnext"
D='single $x'
E=value # trailing comment
EMPTY=
`
	got, err := ParseDotEnv(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"A": "1", "B": "two", "C": "quoted # not a comment\nnext", "D": "single $x", "E": "value", "EMPTY": ""}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if _, err := ParseDotEnv(strings.NewReader("not a line\n")); err == nil {
		t.Error("a line without = should be an error")
	}
}

func TestLoadDotEnvNeverOverridesEnvironment(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".env")
	shell, file := brand.Env("TEST_SHELL_VAR"), brand.Env("TEST_FILE_VAR")
	os.WriteFile(p, []byte(shell+"=from-file\n"+file+"=from-file\n"), 0o600)
	t.Setenv(shell, "from-shell")
	t.Setenv(file, "") // registers cleanup
	os.Unsetenv(file)
	if _, err := LoadDotEnv(p); err != nil {
		t.Fatal(err)
	}
	if os.Getenv(shell) != "from-shell" {
		t.Errorf(".env replaced a real environment variable")
	}
	if os.Getenv(file) != "from-file" || Source(file) != DotEnvFile {
		t.Errorf("file var = %q source %q", os.Getenv(file), Source(file))
	}
	if Source(shell) != "env" {
		t.Errorf("shell var source = %q", Source(shell))
	}
	if _, err := LoadDotEnv(filepath.Join(dir, "missing")); err == nil {
		t.Error("a named file that does not exist should be an error")
	}
}

func TestApplyEnvFlagsPrecedence(t *testing.T) {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	format := fs.String("format", "text", "")
	repo := fs.String("repo", "", "")
	dataDir := fs.String("data-dir", "", "")
	t.Setenv(brand.Env("SCAN_FORMAT"), "json")
	t.Setenv(brand.Env("REPO"), "from-env")
	t.Setenv(brand.Env("SCAN_DATA_DIR"), "/specific")
	t.Setenv(brand.Env("DATA_DIR"), "/generic")
	if err := fs.Parse([]string{"--repo", "from-flag"}); err != nil {
		t.Fatal(err)
	}
	if err := ApplyEnvFlags(fs); err != nil {
		t.Fatal(err)
	}
	if *format != "json" || *repo != "from-flag" || *dataDir != "/specific" {
		t.Errorf("format=%q repo=%q data-dir=%q", *format, *repo, *dataDir)
	}
	if FlagSource("scan", "format") != brand.Env("SCAN_FORMAT") || FlagSource("scan", "repo") != "" {
		t.Errorf("sources: %q %q", FlagSource("scan", "format"), FlagSource("scan", "repo"))
	}
	// A flag set from the environment is "set", so config.yaml no longer fills it.
	if err := Overlay(fs, "config.yaml", []Setting{{Flag: "format", Value: "sarif"}}); err != nil {
		t.Fatal(err)
	}
	if *format != "json" {
		t.Errorf("config file overrode the environment: %q", *format)
	}
}

func TestApplyEnvFlagsBadValue(t *testing.T) {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	fs.Bool("include-tests", false, "")
	t.Setenv(brand.Env("SCAN_INCLUDE_TESTS"), "maybe")
	fs.Parse(nil)
	if err := ApplyEnvFlags(fs); err == nil || !strings.Contains(err.Error(), "SCAN_INCLUDE_TESTS") {
		t.Errorf("want an error naming the variable, got %v", err)
	}
}

const minimal = "version: 1\nllm:\n  enabled: false\n  max_calls: 5\n"

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEnvOverridesConfigFile(t *testing.T) {
	p := writeConfig(t, minimal)
	t.Setenv(KeyEnv("llm.max_calls"), "9")
	t.Setenv(KeyEnv("llm.hide_doubted"), "true")
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.LLM.MaxCalls != 9 || !c.LLM.HideDoubted {
		t.Errorf("max_calls=%d hide_doubted=%v", c.LLM.MaxCalls, c.LLM.HideDoubted)
	}
	got := map[string]Effective{}
	for _, s := range c.Settings() {
		got[s.Key] = s
	}
	if !strings.HasPrefix(got["llm.max_calls"].Source, "env ") {
		t.Errorf("max_calls source = %q", got["llm.max_calls"].Source)
	}
	if got["llm.repair_attempts"].Value != "2" || got["llm.memory_days"].Value != "180" {
		t.Errorf("defaults: %+v %+v", got["llm.repair_attempts"], got["llm.memory_days"])
	}
}

func TestEnvBadValueNamesVariable(t *testing.T) {
	p := writeConfig(t, minimal)
	t.Setenv(KeyEnv("llm.max_calls"), "lots")
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), KeyEnv("llm.max_calls")) {
		t.Errorf("want an error naming the variable, got %v", err)
	}
}

func TestLegacyModelsAliases(t *testing.T) {
	p := writeConfig(t, minimal)
	t.Setenv(brand.Env("MODELS_MODEL"), "legacy-model")
	t.Setenv(brand.Env("MODELS_PROVIDER"), "anthropic")
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.LLM.Model != "legacy-model" || c.LLM.Provider != "anthropic" {
		t.Errorf("model=%q provider=%q", c.LLM.Model, c.LLM.Provider)
	}
	// The new name wins over the old one.
	t.Setenv(KeyEnv("llm.model"), "new-model")
	c, _ = Load(p)
	if c.LLM.Model != "new-model" {
		t.Errorf("model=%q", c.LLM.Model)
	}
}

func TestSecretsMasked(t *testing.T) {
	p := writeConfig(t, minimal)
	key := "sk-test-abcdefghijklmnop"
	t.Setenv(KeyEnv("llm.api_key"), key)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range c.Settings() {
		if strings.Contains(s.Value, "abcdefghijklm") {
			t.Fatalf("%s shows the secret: %q", s.Key, s.Value)
		}
	}
}

func TestFromEnvironment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(KeyEnv("path"), dir)
	t.Setenv(KeyEnv("format"), "sarif")
	if !EnvConfigured() {
		t.Fatal("EnvConfigured is false")
	}
	c, err := FromEnvironment(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c.Path != dir || c.Format != "sarif" || c.LLM.Enabled {
		t.Errorf("%+v", c)
	}
	t.Setenv(KeyEnv("format"), "xml")
	if _, err := FromEnvironment(dir); err == nil {
		t.Error("an invalid format should be an error")
	}
}

func TestOldConfigUnchanged(t *testing.T) {
	// A file written before the new keys existed loads with every switch on
	// and the same values as before.
	c, err := Load(writeConfig(t, minimal))
	if err != nil {
		t.Fatal(err)
	}
	if !On(c.LLM.Validate) || !On(c.LLM.Draft) || !On(c.LLM.Review) || c.LLM.HideDoubted || !On(c.LLM.ShowSuggested) || c.LLM.MaxCalls != 5 {
		t.Errorf("%+v", c.LLM)
	}
	if len(c.Sources) != 0 {
		t.Errorf("sources without any variable set: %v", c.Sources)
	}
}

func TestEnvExampleListsEveryKey(t *testing.T) {
	ex := EnvExample()
	for _, v := range EnvVariables() {
		if !strings.Contains(ex, v+"=") {
			t.Errorf("%s missing from .env.example", v)
		}
	}
	// The example itself parses (every line commented).
	vals, err := ParseDotEnv(strings.NewReader(ex))
	if err != nil || len(vals) != 0 {
		t.Errorf("example parses to %v, %v", vals, err)
	}
}

func TestTemplateHasEveryKey(t *testing.T) {
	// config init writes a file that still loads, and it documents the new keys.
	c, err := Load(writeConfig(t, Template()))
	if err != nil {
		t.Fatal(err)
	}
	_ = c
	for _, k := range []string{"validate:", "draft:", "review:", "runtime:", "digest:", "repair_attempts:", "hide_doubted:", "show_suggested:", "memory_days:"} {
		if !strings.Contains(Template(), k) {
			t.Errorf("template lacks %s", k)
		}
	}
}

func TestSaveFileKeepsCommentsAndValidates(t *testing.T) {
	p := writeConfig(t, "# my settings\nversion: 1\nllm:\n  enabled: false # off\n  max_calls: 5\n")
	if err := SaveFile(p, map[string]string{"llm.max_calls": "9", "run.listen": "0.0.0.0", "exclude": "a, b"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "# my settings") || !strings.Contains(string(b), "# off") {
		t.Errorf("comments lost:\n%s", b)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	if c.LLM.MaxCalls != 9 || c.Run.Listen != "0.0.0.0" || len(c.Exclude) != 2 {
		t.Errorf("%+v", c)
	}
	if err := SaveFile(p, map[string]string{"llm.api_key": "x"}); err == nil {
		t.Error("a secret must not go to the config file")
	}
	bad := *c
	if err := bad.Set("llm.max_calls", "lots"); err == nil {
		t.Error("bad value accepted")
	}
	bad.Set("format", "xml")
	if err := bad.Check(); err == nil {
		t.Error("Check accepted an invalid format")
	}
}

func TestSaveDotEnv(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".env")
	os.WriteFile(p, []byte("# keep\nA=1\nTOK=old\n"), 0o600)
	if err := SaveDotEnv(p, map[string]string{"TOK": "new value", "B": "2"}); err != nil {
		t.Fatal(err)
	}
	vals, _ := ParseDotEnv(strings.NewReader(mustRead(t, p)))
	if vals["A"] != "1" || vals["TOK"] != "new value" || vals["B"] != "2" {
		t.Errorf("%v", vals)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
}

func mustRead(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEngineEnvExampleIsCurrent(t *testing.T) {
	// engine/.env.example is EnvExample() written out (`config init --env
	// --out engine/.env.example --force`); a new setting must appear there.
	b, err := os.ReadFile("../.env.example")
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != EnvExample() {
		t.Fatal("engine/.env.example is out of date: run `tomosu config init --env --out engine/.env.example --force`")
	}
}
