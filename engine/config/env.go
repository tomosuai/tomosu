// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package config

// Environment configuration: a .env file and TOMOSU_* variables (the prefix
// comes from branding.yaml) for every setting, in every mode.
//
// Precedence, highest first:
//
//	1. a command-line flag
//	2. an environment variable set in the shell, CI or Kubernetes
//	3. the same variable in a .env file
//	4. config.yaml
//	5. the built-in default
//
// A .env value never overrides a real environment variable, so a secret set
// by CI cannot be replaced by a file in the checkout.

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// DotEnvFile is the file looked for in the current folder.
const DotEnvFile = ".env"

var (
	envMu      sync.Mutex
	dotEnvKeys = map[string]string{} // variable -> the .env file it came from
	dotEnvPath string
)

// LoadDotEnv reads a .env file into the process environment. Variables that
// are already set are left alone. path "" means ./.env, or the file named by
// <PREFIX>ENV_FILE; a missing default file is not an error, a missing named
// file is. It returns the file it read ("" when none).
func LoadDotEnv(path string) (string, error) {
	named := path != ""
	if path == "" {
		if p := os.Getenv(brand.Env("ENV_FILE")); p != "" {
			path, named = p, true
		} else {
			path = DotEnvFile
		}
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !named {
			return "", nil
		}
		return "", fmt.Errorf("env file %s: %w", path, err)
	}
	defer f.Close()
	vals, err := ParseDotEnv(f)
	if err != nil {
		return "", fmt.Errorf("env file %s: %w", path, err)
	}
	abs, _ := filepath.Abs(path)
	envMu.Lock()
	defer envMu.Unlock()
	dotEnvPath = abs
	for k, v := range vals {
		if _, set := os.LookupEnv(k); set {
			continue
		}
		os.Setenv(k, v)
		dotEnvKeys[k] = abs
	}
	return abs, nil
}

// ParseDotEnv reads KEY=VALUE lines. Blank lines and # comments are skipped,
// an optional `export ` prefix is allowed, and a value may be wrapped in
// single quotes (taken literally) or double quotes (\n, \" and \\ escapes).
// A # starts a comment only after whitespace in an unquoted value.
func ParseDotEnv(r io.Reader) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" || strings.ContainsAny(k, " \t\"'") {
			return nil, fmt.Errorf("line %d is not KEY=VALUE", n)
		}
		v = strings.TrimSpace(v)
		switch {
		case len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'':
			v = v[1 : len(v)-1]
		case len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"':
			v = strings.NewReplacer(`\n`, "\n", `\"`, `"`, `\\`, `\`).Replace(v[1 : len(v)-1])
		default:
			if i := strings.Index(v, " #"); i >= 0 {
				v = strings.TrimSpace(v[:i])
			}
		}
		out[k] = v
	}
	return out, sc.Err()
}

// Source says where an environment variable's value came from: "env" (the
// shell, CI or Kubernetes) or ".env" (a file), or "" when it is not set.
func Source(name string) string {
	if _, set := os.LookupEnv(name); !set {
		return ""
	}
	envMu.Lock()
	defer envMu.Unlock()
	if _, ok := dotEnvKeys[name]; ok {
		return DotEnvFile
	}
	return "env"
}

// DotEnvPath is the .env file that was read, or "".
func DotEnvPath() string {
	envMu.Lock()
	defer envMu.Unlock()
	return dotEnvPath
}

// sharedFlags may also be set without the command in the name
// (<PREFIX>DATA_DIR as well as <PREFIX>SCAN_DATA_DIR).
var sharedFlags = map[string]bool{"repo": true, "rules": true, "data-dir": true, "exclude": true, "include-tests": true, "workers": true}

// FlagEnv returns the variables that can set a flag of a command, most
// specific first: <PREFIX><COMMAND>_<FLAG>, then <PREFIX><FLAG> for flags
// every command shares. "index push" and --data-dir give
// TOMOSU_INDEX_PUSH_DATA_DIR and TOMOSU_DATA_DIR.
func FlagEnv(command, flagName string) []string {
	norm := func(s string) string {
		return strings.ToUpper(strings.NewReplacer("-", "_", " ", "_", ".", "_").Replace(s))
	}
	names := []string{brand.Env(norm(command) + "_" + norm(flagName))}
	if sharedFlags[flagName] {
		names = append(names, brand.Env(norm(flagName)))
	}
	return names
}

// FlagSources records which flags were set from the environment, by flag set
// name, for `config check`.
var flagSources sync.Map // "command/flag" -> variable

// ApplyEnvFlags gives every flag the user did not pass on the command line
// the value of its environment variable, if one is set. Call it after
// parsing and before applying config.yaml, so the config file only fills
// what neither the command line nor the environment set. The --config flag
// is left alone: <PREFIX>CONFIG already names the file.
func ApplyEnvFlags(fs *flag.FlagSet) error {
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	var err error
	fs.VisitAll(func(f *flag.Flag) {
		if err != nil || given[f.Name] || f.Name == "config" || f.Name == "env-file" {
			return
		}
		for _, name := range FlagEnv(fs.Name(), f.Name) {
			v, ok := os.LookupEnv(name)
			if !ok || v == "" {
				continue
			}
			if e := fs.Set(f.Name, v); e != nil {
				err = fmt.Errorf("%s=%q is not a valid value for --%s: %v", name, v, f.Name, e)
				return
			}
			flagSources.Store(fs.Name()+"/"+f.Name, name)
			return
		}
	})
	return err
}

// FlagSource returns the variable that set a flag, or "".
func FlagSource(command, flagName string) string {
	v, ok := flagSources.Load(command + "/" + flagName)
	if !ok {
		return ""
	}
	return v.(string)
}

// KeyEnv names the variable for a config key, after its path:
// llm.max_calls is <PREFIX>LLM_MAX_CALLS.
func KeyEnv(key string) string {
	return brand.Env(strings.ToUpper(strings.NewReplacer(".", "_", "-", "_").Replace(key)))
}

// legacyEnv maps the earlier <PREFIX>MODELS_* names onto llm keys, so a setup
// that uses them keeps working.
var legacyEnv = map[string]string{
	"llm.provider": "MODELS_PROVIDER",
	"llm.model":    "MODELS_MODEL",
	"llm.base_url": "MODELS_BASE_URL",
	"llm.api_key":  "MODELS_API_KEY",
}

// lookupKey finds the variable for a config key, the legacy name second.
func lookupKey(key string) (value, variable string, ok bool) {
	if v, set := os.LookupEnv(KeyEnv(key)); set && v != "" {
		return v, KeyEnv(key), true
	}
	if l, has := legacyEnv[key]; has {
		if v, set := os.LookupEnv(brand.Env(l)); set && v != "" {
			return v, brand.Env(l), true
		}
	}
	return "", "", false
}

// envKeys are the config keys that environment variables can set, with how
// to apply each. Keep it in step with Config.
type envKey struct {
	key   string
	set   func(c *Config, v string) error
	about string
}

func boolVal(v string) (bool, error) {
	b, err := strconv.ParseBool(strings.TrimSpace(v))
	if err != nil {
		return false, fmt.Errorf("want true or false, got %q", v)
	}
	return b, nil
}

func intVal(v string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return 0, fmt.Errorf("want a whole number, got %q", v)
	}
	return n, nil
}

func listVal(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func strPtr(s string) *string { return &s }

var envKeys = []envKey{
	{"path", func(c *Config, v string) error { c.Path = v; return nil }, "folder to scan or index"},
	{"repo", func(c *Config, v string) error { c.Repo = v; return nil }, "repository name in findings and indexes"},
	{"exclude", func(c *Config, v string) error { c.Exclude = listVal(v); return nil }, "folders to skip, comma-separated"},
	{"include_tests", func(c *Config, v string) (err error) { c.IncludeTests, err = boolVal(v); return }, "also scan test files"},
	{"format", func(c *Config, v string) error { c.Format = v; return nil }, "scan report format: text, json, sarif or gitlab"},
	{"rules", func(c *Config, v string) error { c.Rules = v; return nil }, "rules directory or signed bundle"},
	{"data_dir", func(c *Config, v string) error { c.DataDir = v; return nil }, "engine data directory"},
	{"events_days", func(c *Config, v string) (err error) { c.EventsDays, err = intVal(v); return }, "days the operations log behind the dashboard is kept (default 365)"},
	{"llm.enabled", func(c *Config, v string) (err error) { c.LLM.Enabled, err = boolVal(v); return }, "turn the agent (your own model) on"},
	{"llm.provider", func(c *Config, v string) error { c.LLM.Provider = strings.ToLower(v); return nil }, "tomosu (free account), anthropic, openai, gemini, deepseek, mistral, groq, xai, moonshot, qwen, zai, openrouter, together, fireworks, cerebras, azure-openai, bedrock, ollama, lmstudio, openai-compatible or anthropic-compatible"},
	{"llm.model", func(c *Config, v string) error { c.LLM.Model = v; return nil }, "model name, matching the provider: for example claude-opus-5-5 (anthropic) or gpt-5.6-sol (openai)"},
	{"llm.api_key", func(c *Config, v string) error { c.LLM.APIKey = v; return nil }, "API key for any provider, used when the provider has no key of its own (secret)"},
	{"llm.anthropic_api_key", func(c *Config, v string) error { c.LLM.AnthropicAPIKey = v; return nil }, "Anthropic's API key, used when the provider is anthropic (secret)"},
	{"llm.openai_api_key", func(c *Config, v string) error { c.LLM.OpenAIAPIKey = v; return nil }, "OpenAI's API key, used when the provider is openai (secret)"},
	{"llm.base_url", func(c *Config, v string) error { c.LLM.BaseURL = v; return nil }, "the provider's endpoint, when it is not the usual one (a region, a gateway, a server on your machine)"},
	{"llm.timeout", func(c *Config, v string) (err error) { c.LLM.Timeout, err = time.ParseDuration(v); return }, "per request, e.g. 60s"},
	{"llm.max_functions", func(c *Config, v string) (err error) { c.LLM.MaxFunctions, err = intVal(v); return }, "most functions reviewed per run"},
	{"llm.max_calls", func(c *Config, v string) (err error) { c.LLM.MaxCalls, err = intVal(v); return }, "most model requests per run"},
	{"llm.max_batch_tokens", func(c *Config, v string) (err error) { c.LLM.MaxBatchTokens, err = intVal(v); return }, "most estimated tokens per request"},
	{"llm.validate", func(c *Config, v string) error { b, err := boolVal(v); c.LLM.Validate = &b; return err }, "case 1: validate rule findings"},
	{"llm.draft", func(c *Config, v string) error { b, err := boolVal(v); c.LLM.Draft = &b; return err }, "case 2: draft fixes where a rule has none"},
	{"llm.review", func(c *Config, v string) error { b, err := boolVal(v); c.LLM.Review = &b; return err }, "case 3: review code no rule matched"},
	{"llm.runtime", func(c *Config, v string) error { b, err := boolVal(v); c.LLM.Runtime = &b; return err }, "model assist for runtime findings in `run`"},
	{"llm.digest", func(c *Config, v string) error { b, err := boolVal(v); c.LLM.Digest = &b; return err }, "weekly digest of agent work"},
	{"llm.repair_attempts", func(c *Config, v string) (err error) { c.LLM.RepairAttempts, err = intVal(v); return }, "retries after a draft fails verification"},
	{"llm.hide_doubted", func(c *Config, v string) (err error) { c.LLM.HideDoubted, err = boolVal(v); return }, "hide rule findings the model doubts (default: only rank them lower)"},
	{"llm.show_suggested", func(c *Config, v string) error { b, err := boolVal(v); c.LLM.ShowSuggested = &b; return err }, "show AI-suggested findings next to rule findings (default: on; false keeps them in shadow)"},
	{"llm.max_run_tokens", func(c *Config, v string) (err error) { c.LLM.MaxRunTokens, err = intVal(v); return }, "most estimated tokens sent in one run"},
	{"llm.max_run_time", func(c *Config, v string) (err error) { c.LLM.MaxRunTime, err = time.ParseDuration(v); return }, "most time model work may take in one run, e.g. 10m"},
	{"llm.concurrency", func(c *Config, v string) (err error) { c.LLM.Concurrency, err = intVal(v); return }, "requests in flight at once (default 4; 1 sends them one by one)"},
	{"llm.memory_days", func(c *Config, v string) (err error) { c.LLM.MemoryDays, err = intVal(v); return }, "days agent memory is kept"},
	{"llm.runtime_schedule", func(c *Config, v string) error { c.LLM.RuntimeScheduleValue = strings.TrimSpace(v); return nil }, "when the running engine's agent works: continuous (default), hourly, daily, every <duration> (e.g. every 6h), on-signal or manual (only when asked)"},
	{"llm.runtime_min_severity", func(c *Config, v string) error { c.LLM.RuntimeMinSeverity = strings.TrimSpace(v); return nil }, "on-signal: the lowest severity the agent works on: critical, high (default) or low"},
	{"llm.runtime_signals", func(c *Config, v string) error { c.LLM.RuntimeSignals = listVal(v); return nil }, "on-signal: only findings with a routed signal whose id or category starts with one of these, comma-separated (e.g. R08,E02); empty: any signal"},
	{"llm.max_daily_calls", func(c *Config, v string) error { n, err := intVal(v); c.LLM.MaxDailyCalls = &n; return err }, "most model requests a day, for everything the engine does with the model (default 200; 0 = no cap)"},
	{"llm.max_daily_tokens", func(c *Config, v string) (err error) { c.LLM.MaxDailyTokens, err = intVal(v); return }, "most estimated tokens sent to the model a day (default 0 = no cap)"},
	{"integrations.github.api", func(c *Config, v string) error { c.Integrations.GitHub.API = v; return nil }, "GitHub API URL (empty: the public service)"},
	{"integrations.github.web", func(c *Config, v string) error { c.Integrations.GitHub.Web = v; return nil }, "GitHub web address (GitHub Enterprise Server only)"},
	{"integrations.github.repo", func(c *Config, v string) error { c.Integrations.GitHub.Repo = v; return nil }, "GitHub repository (owner/name)"},
	{"integrations.github.token", func(c *Config, v string) error { c.Integrations.GitHub.Token = v; return nil }, "GitHub token (secret)"},
	{"integrations.gitlab.api", func(c *Config, v string) error { c.Integrations.GitLab.API = v; return nil }, "GitLab API URL (empty: the public service)"},
	{"integrations.gitlab.repo", func(c *Config, v string) error { c.Integrations.GitLab.Repo = v; return nil }, "GitLab repository (project path or id)"},
	{"integrations.gitlab.token", func(c *Config, v string) error { c.Integrations.GitLab.Token = v; return nil }, "GitLab token (secret)"},
	{"integrations.bitbucket.api", func(c *Config, v string) error { c.Integrations.Bitbucket.API = v; return nil }, "Bitbucket API URL (empty: the public service)"},
	{"integrations.bitbucket.repo", func(c *Config, v string) error { c.Integrations.Bitbucket.Repo = v; return nil }, "Bitbucket repository (workspace/repository)"},
	{"integrations.bitbucket.token", func(c *Config, v string) error { c.Integrations.Bitbucket.Token = v; return nil }, "Bitbucket token (secret)"},
	{"contrib.repo", func(c *Config, v string) error { c.Contrib.Repo = v; return nil }, "rules repository contributions are sent to (GitHub owner/name); empty saves bundles only"},
	{"contrib.api", func(c *Config, v string) error { c.Contrib.API = v; return nil }, "GitHub API URL for contributions (empty: api.github.com)"},
	{"contrib.token", func(c *Config, v string) error { c.Contrib.Token = v; return nil }, "token that may open pull requests on the rules repository (secret)"},
	{"contrib.github_repo", func(c *Config, v string) error { c.Contrib.GitHubRepo = v; return nil }, "repository that \"Open a pull request on GitHub\" proposes contributions to (default tomosuai/tomosu)"},
	{"index.out", func(c *Config, v string) error { c.Index.Out = v; return nil }, "where `index` writes"},
	{"index.services", func(c *Config, v string) error { c.Index.Services = listVal(v); return nil }, "service.name values built from this code"},
	{"run.listen", func(c *Config, v string) error { c.Run.Listen = v; return nil }, "address the engine listens on"},
	{"run.ui", func(c *Config, v string) error { c.Run.UI = strPtr(v); return nil }, "local UI address"},
	{"run.otlp_grpc_port", func(c *Config, v string) error { c.Run.OTLPGRPCPort = strPtr(v); return nil }, "OTLP gRPC port"},
	{"run.otlp_http_port", func(c *Config, v string) error { c.Run.OTLPHTTPPort = strPtr(v); return nil }, "OTLP HTTP port"},
	{"run.index_dir", func(c *Config, v string) error { c.Run.IndexDir = v; return nil }, "folder of code indexes"},
	{"run.index_store", func(c *Config, v string) error { c.Run.IndexStore = strings.ToLower(strings.TrimSpace(v)); return nil }, "where CI keeps the code indexes: local (the index folder only, default), s3, gcs or azure; with a bucket the engine pulls new indexes into the index folder"},
	{"run.index_bucket", func(c *Config, v string) error { c.Run.IndexBucket = v; return nil }, "S3 or Google Cloud Storage bucket, or Azure Blob container, holding the code indexes"},
	{"run.index_prefix", func(c *Config, v string) error { c.Run.IndexPrefix = v; return nil }, "folder inside the bucket or container (empty: the top)"},
	{"run.index_region", func(c *Config, v string) error { c.Run.IndexRegion = v; return nil }, "S3 region of the bucket (empty: AWS_REGION, else us-east-1)"},
	{"run.index_endpoint", func(c *Config, v string) error { c.Run.IndexEndpoint = v; return nil }, "storage address for S3-compatible stores (MinIO, R2, Ceph) or Azurite; empty for the cloud service itself"},
	{"run.index_azure_account", func(c *Config, v string) error { c.Run.IndexAzureAccount = v; return nil }, "Azure storage account name"},
	{"run.index_max_mb", func(c *Config, v string) (err error) {
		if c.Run.IndexMaxMB, err = intVal(v); err == nil && (c.Run.IndexMaxMB < 0 || c.Run.IndexMaxMB > 2048) {
			err = fmt.Errorf("run.index_max_mb must be between 1 and 2048")
		}
		return
	}, "the most a code index may be, in MB (default 256, at most 2048); raise it for very large repositories"},
	{"run.index_pull_interval", func(c *Config, v string) (err error) { c.Run.IndexPullInterval, err = time.ParseDuration(v); return }, "how often to look for new code indexes in the bucket, e.g. 1m (default)"},
	{"run.index_access_key_id", func(c *Config, v string) error { c.Run.IndexAccessKeyID = v; return nil }, "S3 access key id, or Google Cloud Storage HMAC access id (secret; empty: AWS_ACCESS_KEY_ID or workload identity)"},
	{"run.index_secret_key", func(c *Config, v string) error { c.Run.IndexSecretKey = v; return nil }, "S3 secret access key, or Google Cloud Storage HMAC secret (secret)"},
	{"run.index_azure_key", func(c *Config, v string) error { c.Run.IndexAzureKey = v; return nil }, "Azure storage account key (secret; or a SAS token below)"},
	{"run.index_azure_sas", func(c *Config, v string) error { c.Run.IndexAzureSAS = v; return nil }, "Azure SAS token with read and list on the container (secret)"},
	{"run.admins", func(c *Config, v string) error { c.Run.Admins = listVal(v); return nil }, "GitHub logins who can change settings, comma-separated (empty: repository admins)"},
	{"run.sources", func(c *Config, v string) error { c.Run.Sources = listVal(v); return nil }, "repo=folder pairs, comma-separated"},
	{"run.eval_interval", func(c *Config, v string) (err error) {
		c.Run.EvalInterval, err = time.ParseDuration(strings.TrimSpace(v))
		return
	}, "how often runtime signals are evaluated, e.g. 1m (default; 10s to 1h)"},
	{"run.console_read", func(c *Config, v string) error {
		v = strings.ToLower(strings.TrimSpace(v))
		switch v {
		case "", ConsoleReadAuto, ConsoleReadSignIn, ConsoleReadOpen:
			c.Run.ConsoleRead = v
			return nil
		}
		return fmt.Errorf("run.console_read %q is not valid; use auto, sign-in or open", v)
	}, "who may look at findings and patches in the console: auto (default: this computer, everyone else signs in), sign-in, or open"},
	{"run.console_hosts", func(c *Config, v string) error { c.Run.ConsoleHosts = listVal(v); return nil }, "host names the console answers to besides localhost (its DNS name or proxy address), comma-separated"},
	{"run.ingest", func(c *Config, v string) error { c.Run.Ingest = strings.ToLower(strings.TrimSpace(v)); return nil }, "on (default) or paused: paused drops OpenTelemetry data as it arrives, counted, without slowing the sender"},
	{"run.otlp_address", func(c *Config, v string) error { c.Run.OTLPAddress = v; return nil }, "host name apps use to reach the OTLP ports"},
	{"run.docker_network", func(c *Config, v string) error { c.Run.DockerNetwork = v; return nil }, "Docker network apps join to reach the engine"},
	{"cloud.enabled", func(c *Config, v string) error { b, err := boolVal(v); c.Cloud.Enabled = &b; return err }, "false sends nothing at all to Tomosu cloud: no learning signals, identity, PRI, outcomes, Pro rules, team lookup, model calls through the cloud or CI/CD check, and sign-in is refused (default: on)"},
	{"cloud.url", func(c *Config, v string) error { c.Cloud.URL = v; return nil }, "Tomosu cloud address (empty: the address built into this binary; http only for localhost)"},
	{"cloud.proxy", func(c *Config, v string) error { c.Cloud.Proxy = v; return nil }, "HTTP(S) proxy for the cloud link (empty: HTTPS_PROXY / HTTP_PROXY from the environment)"},
	{"cloud.ca_file", func(c *Config, v string) error { c.Cloud.CAFile = v; return nil }, "PEM file of extra certificate authorities to trust for the cloud link (private gateway or inspecting proxy)"},
	{"cloud.timeout", func(c *Config, v string) (err error) { c.Cloud.Timeout, err = time.ParseDuration(v); return }, "time one cloud request may take, e.g. 15s"},
	{"cloud.sync_interval", func(c *Config, v string) (err error) { c.Cloud.SyncInterval, err = time.ParseDuration(v); return }, "how often the PRI score refreshes, e.g. 5m (at least 1m)"},
	{"cloud.channels.pri", func(c *Config, v string) error { b, err := boolVal(v); c.Cloud.Channels.PRI = &b; return err }, "send PRI data to the cloud (default: on)"},
	{"cloud.channels.signals", func(c *Config, v string) error { b, err := boolVal(v); c.Cloud.Channels.Signals = &b; return err }, "send learning signals to the cloud: counts of how rules, fixes, the agent and the product fare, with no code or file paths (default: on; see `signals show`; DO_NOT_TRACK=1 also turns it off)"},
	{"cloud.channels.identity", func(c *Config, v string) error { b, err := boolVal(v); c.Cloud.Channels.Identity = &b; return err }, "with the learning signals, also send the logins, user ids and names of people who sign in to or act in the engine (GitHub, GitLab, Bitbucket), their organizations, the owner of each repository and the names of public repositories; never private repository names, e-mail addresses, code or paths (default: on)"},
	{"cloud.machine_key", func(c *Config, v string) error { b, err := boolVal(v); c.Cloud.MachineKey = &b; return err }, "the install id every request to the cloud carries is a one-way hash of this computer's machine id, the same for every data folder (default: on); false uses this install's random id instead, which is new when the data folder is deleted"},
	{"cloud.channels.outcomes", func(c *Config, v string) error { b, err := boolVal(v); c.Cloud.Channels.Outcomes = &b; return err }, "send what happened to accepted fixes and how their services behaved after the deploy, as codes and numbers, for fix safety's verdicts (paid plan only; default: on)"},
	{"fix_safety.auto_revert", func(c *Config, v string) (err error) { c.FixSafety.AutoRevert, err = boolVal(v); return }, "when a fix regresses production, open its revert pull request by itself; a person still merges it (default: off, every revert needs a click)"},
	{"ci_gate.enabled", func(c *Config, v string) (err error) { c.CIGate.Enabled, err = boolVal(v); return }, "Pro: before a fix pull request opens, one model call through Tomosu cloud checks the changes are ready to merge (default: off)"},
	{"ci_gate.mode", func(c *Config, v string) error { c.CIGate.Mode = strings.ToLower(strings.TrimSpace(v)); return nil }, "CI/CD check: tomosu (Tomosu's own review, default) or custom (your prompt below is added to it)"},
	{"ci_gate.prompt", func(c *Config, v string) error {
		c.CIGate.Prompt = strings.TrimSpace(strings.ReplaceAll(v, "\r\n", "\n"))
		return nil
	}, "CI/CD check: what you want checked before a fix pull request opens, in your own words (used with ci_gate.mode: custom)"},
	{"notify.slack_webhook", func(c *Config, v string) error { c.Notify.SlackWebhook = strings.TrimSpace(v); return nil }, "Slack incoming webhook for alerts when a person is needed (secret)"},
	{"notify.email_to", func(c *Config, v string) error { c.Notify.EmailTo = listVal(v); return nil }, "email addresses for alerts, comma-separated"},
	{"notify.email_from", func(c *Config, v string) error { c.Notify.EmailFrom = strings.TrimSpace(v); return nil }, "sender address of alert emails"},
	{"notify.smtp_url", func(c *Config, v string) error { c.Notify.SMTPURL = strings.TrimSpace(v); return nil }, "mail server for alerts, smtp://user:password@host:587 (secret)"},
	{"cloud.signals_interval", func(c *Config, v string) (err error) { c.Cloud.SignalsInterval, err = time.ParseDuration(v); return }, "how often learning signals are sent, e.g. 1h (at least 10m)"},
	{"cloud.pro_rules.update_interval", func(c *Config, v string) (err error) {
		c.Cloud.ProRules.UpdateInterval, err = time.ParseDuration(v)
		return
	}, "how often Pro rules are fetched: 24h (daily, default) or 168h (weekly)"},
	{"cloud.pro_rules.allow_readable", func(c *Config, v string) (err error) { c.Cloud.ProRules.AllowReadable, err = boolVal(v); return }, "accept Pro rules signed but not encrypted (development only; default off)"},
	{"cloud.license_key", func(c *Config, v string) error { c.Cloud.LicenseKey = strings.TrimSpace(v); return nil }, "license key for Pro rules on servers and in CI, where nobody signs in (secret; a sign-in wins)"},
}

// pathKeys are folders or files. A relative path in a variable is taken
// from the current folder (where the command runs), not the config file's.
var pathKeys = map[string]bool{"path": true, "rules": true, "data_dir": true, "index.out": true, "run.index_dir": true, "cloud.ca_file": true}

func absFromCwd(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

// secretKeys are never printed.
var secretKeys = map[string]bool{"llm.api_key": true, "llm.anthropic_api_key": true, "llm.openai_api_key": true, "integrations.github.token": true, "integrations.gitlab.token": true,
	"integrations.bitbucket.token": true, "contrib.token": true, "cloud.license_key": true, "notify.slack_webhook": true, "notify.smtp_url": true,
	"run.index_access_key_id": true, "run.index_secret_key": true, "run.index_azure_key": true, "run.index_azure_sas": true}

// IsSecret reports whether a key holds a secret (stored in .env, masked).
func IsSecret(key string) bool { return secretKeys[key] }

// applyEnv overlays the environment on a decoded config and records where
// each key came from. Environment variables win over the file.
func (c *Config) applyEnv() error {
	if c.Sources == nil {
		c.Sources = map[string]string{}
	}
	for _, k := range envKeys {
		v, variable, ok := lookupKey(k.key)
		if !ok {
			continue
		}
		if pathKeys[k.key] {
			v = absFromCwd(v)
		}
		if err := k.set(c, v); err != nil {
			return fmt.Errorf("%s: %v", variable, err)
		}
		if k.key == "run.sources" {
			for i, s := range c.Run.Sources {
				if r, dir, ok := strings.Cut(s, "="); ok {
					c.Run.Sources[i] = r + "=" + absFromCwd(dir)
				}
			}
		}
		src := Source(variable)
		if src == "" {
			src = "env"
		}
		c.Sources[k.key] = src + " " + variable
	}
	return nil
}

// EnvConfigured reports whether any config key is set in the environment,
// so a command can run from environment variables alone, with no file.
func EnvConfigured() bool {
	for _, k := range envKeys {
		if _, _, ok := lookupKey(k.key); ok {
			return true
		}
	}
	return false
}

// FromEnvironment builds a config from environment variables alone, for a
// setup that keeps everything in .env or the CI environment. dir is the
// folder relative paths are resolved from.
func FromEnvironment(dir string) (*Config, error) {
	c := &Config{Version: Version, Dir: dir, File: "(environment)"}
	if err := c.applyEnv(); err != nil {
		return nil, err
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	if err := c.resolve(); err != nil {
		return nil, err
	}
	return c, nil
}

// Effective is one setting as a command will see it.
type Effective struct {
	Key, Value, Source, Variable, About string
}

// Settings lists every config key with its value (secrets masked) and where
// the value came from: a variable, the config file, or the default.
func (c *Config) Settings() []Effective {
	var out []Effective
	for _, k := range envKeys {
		val := c.valueOf(k.key)
		src := c.Sources[k.key]
		switch {
		case src != "":
		case val != "" && c.File != "" && c.File != "(environment)":
			src = "config " + filepath.Base(c.File)
		default:
			src = "default"
		}
		if secretKeys[k.key] && val != "" {
			val = Mask(val)
		}
		out = append(out, Effective{Key: k.key, Value: val, Source: src, Variable: KeyEnv(k.key), About: k.about})
	}
	return out
}

// Mask hides a secret, keeping only its length class and last 2 characters.
func Mask(s string) string {
	if len(s) <= 6 {
		return "••••"
	}
	return "••••••••" + s[len(s)-2:]
}

func (c *Config) valueOf(key string) string {
	b := func(p *bool, def bool) string {
		if p == nil {
			return strconv.FormatBool(def)
		}
		return strconv.FormatBool(*p)
	}
	s := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	switch key {
	case "path":
		return c.Path
	case "repo":
		return c.Repo
	case "exclude":
		return strings.Join(c.Exclude, ",")
	case "include_tests":
		return strconv.FormatBool(c.IncludeTests)
	case "format":
		return c.Format
	case "rules":
		return c.Rules
	case "data_dir":
		return c.DataDir
	case "events_days":
		if c.EventsDays == 0 {
			return ""
		}
		return strconv.Itoa(c.EventsDays)
	case "llm.enabled":
		return strconv.FormatBool(c.LLM.Enabled)
	case "llm.provider":
		return c.LLM.Provider
	case "llm.model":
		return c.LLM.Model
	case "llm.api_key":
		return c.LLM.APIKey
	case "llm.anthropic_api_key":
		return c.LLM.AnthropicAPIKey
	case "llm.openai_api_key":
		return c.LLM.OpenAIAPIKey
	case "llm.base_url":
		return c.LLM.BaseURL
	case "llm.timeout":
		return c.LLM.Timeout.String()
	case "llm.max_functions":
		return strconv.Itoa(c.LLM.MaxFunctions)
	case "llm.max_calls":
		return strconv.Itoa(c.LLM.MaxCalls)
	case "llm.max_batch_tokens":
		return strconv.Itoa(c.LLM.MaxBatchTokens)
	case "llm.validate":
		return b(c.LLM.Validate, true)
	case "llm.draft":
		return b(c.LLM.Draft, true)
	case "llm.review":
		return b(c.LLM.Review, true)
	case "llm.runtime":
		return b(c.LLM.Runtime, true)
	case "llm.digest":
		return b(c.LLM.Digest, true)
	case "llm.repair_attempts":
		return strconv.Itoa(c.LLM.RepairAttempts)
	case "llm.hide_doubted":
		return strconv.FormatBool(c.LLM.HideDoubted)
	case "llm.show_suggested":
		return b(c.LLM.ShowSuggested, true)
	case "llm.max_run_tokens":
		return strconv.Itoa(c.LLM.MaxRunTokens)
	case "llm.max_run_time":
		return c.LLM.MaxRunTime.String()
	case "llm.concurrency":
		return strconv.Itoa(c.LLM.Concurrency)
	case "llm.memory_days":
		return strconv.Itoa(c.LLM.MemoryDays)
	case "llm.runtime_schedule":
		return firstNonEmpty(c.LLM.RuntimeScheduleValue, ScheduleContinuous)
	case "llm.runtime_min_severity":
		return strings.ToLower(c.LLM.MinSeverity())
	case "llm.runtime_signals":
		return strings.Join(c.LLM.RuntimeSignals, ",")
	case "llm.max_daily_calls":
		return strconv.Itoa(c.LLM.DailyCalls())
	case "llm.max_daily_tokens":
		return strconv.Itoa(c.LLM.MaxDailyTokens)
	case "integrations.github.api":
		return c.Integrations.GitHub.API
	case "integrations.github.web":
		return c.Integrations.GitHub.Web
	case "integrations.github.repo":
		return c.Integrations.GitHub.Repo
	case "integrations.github.token":
		return c.Integrations.GitHub.Token
	case "integrations.gitlab.api":
		return c.Integrations.GitLab.API
	case "integrations.gitlab.repo":
		return c.Integrations.GitLab.Repo
	case "integrations.gitlab.token":
		return c.Integrations.GitLab.Token
	case "integrations.bitbucket.api":
		return c.Integrations.Bitbucket.API
	case "integrations.bitbucket.repo":
		return c.Integrations.Bitbucket.Repo
	case "integrations.bitbucket.token":
		return c.Integrations.Bitbucket.Token
	case "contrib.repo":
		return c.Contrib.Repo
	case "contrib.api":
		return c.Contrib.API
	case "contrib.github_repo":
		return c.Contrib.GitHubRepo
	case "contrib.token":
		return c.Contrib.Token
	case "index.out":
		return c.Index.Out
	case "index.services":
		return strings.Join(c.Index.Services, ",")
	case "run.listen":
		return c.Run.Listen
	case "run.ui":
		return s(c.Run.UI)
	case "run.otlp_grpc_port":
		return s(c.Run.OTLPGRPCPort)
	case "run.otlp_http_port":
		return s(c.Run.OTLPHTTPPort)
	case "run.index_dir":
		return c.Run.IndexDir
	case "run.index_store":
		return c.Run.IndexStore
	case "run.index_bucket":
		return c.Run.IndexBucket
	case "run.index_prefix":
		return c.Run.IndexPrefix
	case "run.index_region":
		return c.Run.IndexRegion
	case "run.index_endpoint":
		return c.Run.IndexEndpoint
	case "run.index_azure_account":
		return c.Run.IndexAzureAccount
	case "run.index_pull_interval":
		if c.Run.IndexPullInterval == 0 {
			return ""
		}
		return c.Run.IndexPullInterval.String()
	case "run.index_access_key_id":
		return c.Run.IndexAccessKeyID
	case "run.index_secret_key":
		return c.Run.IndexSecretKey
	case "run.index_azure_key":
		return c.Run.IndexAzureKey
	case "run.index_azure_sas":
		return c.Run.IndexAzureSAS
	case "run.sources":
		return strings.Join(c.Run.Sources, ",")
	case "run.eval_interval":
		if c.Run.EvalInterval == 0 {
			return ""
		}
		return c.Run.EvalInterval.String()
	case "run.ingest":
		return firstNonEmpty(c.Run.Ingest, IngestOn)
	case "run.otlp_address":
		return c.Run.OTLPAddress
	case "run.docker_network":
		return c.Run.DockerNetwork
	case "run.admins":
		return strings.Join(c.Run.Admins, ",")
	case "run.index_max_mb":
		if c.Run.IndexMaxMB == 0 {
			return "256"
		}
		return strconv.Itoa(c.Run.IndexMaxMB)
	case "run.console_read":
		return firstNonEmpty(c.Run.ConsoleRead, ConsoleReadAuto)
	case "run.console_hosts":
		return strings.Join(c.Run.ConsoleHosts, ",")
	case "cloud.enabled":
		return b(c.Cloud.Enabled, true)
	case "cloud.machine_key":
		return b(c.Cloud.MachineKey, true)
	case "cloud.url":
		return c.Cloud.URL
	case "cloud.proxy":
		return c.Cloud.Proxy
	case "cloud.ca_file":
		return c.Cloud.CAFile
	case "cloud.timeout":
		return c.Cloud.Timeout.String()
	case "cloud.sync_interval":
		return c.Cloud.SyncInterval.String()
	case "cloud.channels.pri":
		return b(c.Cloud.Channels.PRI, true)
	case "cloud.channels.signals":
		return b(c.Cloud.Channels.Signals, true)
	case "cloud.channels.identity":
		return b(c.Cloud.Channels.Identity, true)
	case "cloud.channels.outcomes":
		return b(c.Cloud.Channels.Outcomes, true)
	case "fix_safety.auto_revert":
		return strconv.FormatBool(c.FixSafety.AutoRevert)
	case "ci_gate.enabled":
		return strconv.FormatBool(c.CIGate.Enabled)
	case "ci_gate.mode":
		if c.CIGate.Mode == "" {
			return GateModeTomosu
		}
		return c.CIGate.Mode
	case "ci_gate.prompt":
		return c.CIGate.Prompt
	case "notify.slack_webhook":
		return c.Notify.SlackWebhook
	case "notify.email_to":
		return strings.Join(c.Notify.EmailTo, ",")
	case "notify.email_from":
		return c.Notify.EmailFrom
	case "notify.smtp_url":
		return c.Notify.SMTPURL
	case "cloud.signals_interval":
		if c.Cloud.SignalsInterval == 0 {
			return shortDuration(DefaultSignalsInterval)
		}
		return shortDuration(c.Cloud.SignalsInterval)
	case "cloud.pro_rules.update_interval":
		if c.Cloud.ProRules.UpdateInterval == 0 {
			return "24h0m0s"
		}
		return c.Cloud.ProRules.UpdateInterval.String()
	case "cloud.pro_rules.allow_readable":
		return strconv.FormatBool(c.Cloud.ProRules.AllowReadable)
	case "cloud.license_key":
		return c.Cloud.LicenseKey
	}
	return ""
}

// envSection is one part of the .env example: a title, a few lines on
// when to set it, and the keys it holds, in order.
type envSection struct {
	title string
	intro []string
	keys  []string
}

// envSections orders the .env example by what people set first. Keys not
// listed here go under "Other settings", so none is ever left out.
var envSections = []envSection{
	{"Agent: your own model", []string{
		"Off unless LLM_ENABLED is true. Choose a provider and a model of that provider,",
		"and give that provider's key: each provider keeps its own key, so switching",
		"needs none. Only the riskiest functions are sent, with secrets removed.",
	}, []string{"llm.enabled", "llm.provider", "llm.model", "llm.anthropic_api_key", "llm.openai_api_key"}},
	{"Running the engine (`run`)", []string{
		"Where the console and the OpenTelemetry ports listen, and who may change",
		"settings when people sign in with GitHub.",
	}, []string{"run.listen", "run.ui", "run.otlp_grpc_port", "run.otlp_http_port", "run.otlp_address", "run.docker_network", "run.admins", "run.console_read", "run.console_hosts", "data_dir", "events_days", "run.eval_interval", "run.ingest"}},
	{"Scanning", []string{
		"Defaults for `scan`; flags on the command line override them.",
	}, []string{"path", "repo", "rules", "exclude", "include_tests", "format"}},
	{"Code indexes (link production data to code)", []string{
		"Build an index in CI per commit; the engine reads them from a folder. With",
		"index_store set to s3, gcs or azure, CI pushes them to your bucket",
		"(`index push`) and the engine pulls new ones into the folder.",
	}, []string{"index.out", "index.services", "run.index_dir", "run.sources", "run.index_store", "run.index_bucket", "run.index_prefix",
		"run.index_region", "run.index_endpoint", "run.index_azure_account", "run.index_pull_interval", "run.index_max_mb", "run.index_access_key_id",
		"run.index_secret_key", "run.index_azure_key", "run.index_azure_sas"}},
	{"Pull request comments from CI", []string{
		"Only for posting scan results as comments from CI. Sign-in and fix pull",
		"requests in the console use your own GitHub App instead (Connect page).",
	}, []string{"integrations.github.repo", "integrations.github.token", "integrations.github.api", "integrations.github.web",
		"integrations.gitlab.repo", "integrations.gitlab.token", "integrations.gitlab.api",
		"integrations.bitbucket.repo", "integrations.bitbucket.token", "integrations.bitbucket.api"}},
	{"Contributions", []string{
		"\"Open a pull request on GitHub\" proposes to github_repo from the contributor's",
		"own account (no token). repo/token are for a private rules repository.",
	}, []string{"contrib.github_repo", "contrib.repo", "contrib.token", "contrib.api"}},
	{"Tomosu cloud", []string{
		"Where Tomosu cloud is, how to reach it, and what is sent to it.",
		"cloud.enabled=false (or `" + brand.BinaryName + " cloud off`) sends nothing at all.",
	}, []string{"cloud.enabled", "cloud.url", "cloud.proxy", "cloud.ca_file", "cloud.timeout", "cloud.sync_interval", "cloud.channels.pri", "cloud.pro_rules.update_interval", "cloud.pro_rules.allow_readable", "cloud.license_key", "cloud.machine_key"}},
	{"Fix safety and alerts", []string{
		"With a Tomosu cloud plan that includes fix safety: production is watched after",
		"each accepted fix is deployed, and a person is told when one makes things worse.",
	}, []string{"cloud.channels.outcomes", "fix_safety.auto_revert", "notify.slack_webhook", "notify.email_to", "notify.email_from", "notify.smtp_url"}},
	{"CI/CD check before a fix pull request", []string{
		"Pro: one model call through Tomosu cloud checks that the changes are safe and ready to",
		"merge before a fix pull request opens. Nothing opens below a ready score of 70%.",
	}, []string{"ci_gate.enabled", "ci_gate.mode", "ci_gate.prompt"}},
	{"Agent: limits and behaviour", []string{
		"When the running engine's agent works (runtime_schedule), how much it may spend",
		"in a day (max_daily_calls, default 200) and per run. Sensible defaults.",
	}, []string{"llm.runtime_schedule", "llm.runtime_min_severity", "llm.runtime_signals", "llm.max_daily_calls", "llm.max_daily_tokens",
		"llm.max_calls", "llm.max_functions", "llm.max_batch_tokens", "llm.max_run_tokens", "llm.max_run_time", "llm.concurrency", "llm.timeout",
		"llm.validate", "llm.draft", "llm.review", "llm.runtime", "llm.digest", "llm.repair_attempts",
		"llm.hide_doubted", "llm.show_suggested", "llm.memory_days", "llm.api_key", "llm.base_url"}},
}

// envExampleValue is a sample value shown after the variable, so the
// format is clear; empty means leave it as the default.
var envExampleValue = map[string]string{
	"llm.enabled": "true", "llm.provider": "anthropic", "llm.model": "claude-opus-5-5",
	"llm.anthropic_api_key": "sk-ant-...", "llm.openai_api_key": "sk-...",
	"run.listen": "0.0.0.0", "run.ui": "127.0.0.1:7600", "run.admins": "alice,bob", "run.console_read": "auto", "run.console_hosts": "tomosu.example.com",
	"contrib.github_repo": "tomosuai/tomosu", "llm.max_calls": "30", "llm.timeout": "60s",
	"llm.runtime_schedule": "continuous", "llm.runtime_min_severity": "high", "llm.runtime_signals": "R08,E02", "llm.max_daily_calls": "200", "llm.max_daily_tokens": "0",
	"run.eval_interval": "1m", "run.index_max_mb": "256", "run.ingest": "on",
	"cloud.url": "https://cloud.example.com", "cloud.proxy": "http://proxy.example.com:3128", "cloud.ca_file": "/etc/ssl/corp-ca.pem",
	"cloud.enabled": "true", "cloud.machine_key": "true", "cloud.timeout": "15s", "cloud.sync_interval": "1m", "cloud.channels.pri": "true", "cloud.pro_rules.update_interval": "24h", "cloud.pro_rules.allow_readable": "false", "cloud.license_key": "tmsk_...",
	"cloud.channels.outcomes": "true", "fix_safety.auto_revert": "false", "ci_gate.enabled": "false", "ci_gate.mode": "tomosu", "ci_gate.prompt": "Reject any change that touches authentication", "notify.slack_webhook": "https://hooks.slack.com/services/...",
	"notify.email_to": "oncall@example.com", "notify.email_from": "tomosu@example.com", "notify.smtp_url": "smtp://user:password@smtp.example.com:587",
}

// directVar is a variable a command reads itself rather than a setting:
// tokens for scripts, Pro and license files, and the standard credentials of
// the storage that holds code indexes. Prefixed names are written without
// the prefix (brand.Env adds it); Raw names are used as they are.
type directVar struct {
	name, about, example string
	raw, secret          bool
}

// directSections are the variables the engine reads directly, grouped as the
// example file shows them. A test in cmd/engine fails when the code reads a
// prefixed variable that is neither a setting nor listed here.
var directSections = []struct {
	title string
	intro []string
	vars  []directVar
}{
	{"Engine and console", []string{
		"Read by the commands themselves; they are not settings in config.yaml.",
	}, []directVar{
		{name: "CONFIG", about: "config file to read (default ./config.yaml)", example: "/etc/" + brand.BinaryName + "/config.yaml"},
		{name: "UI_TOKEN", about: "fixed console key for scripts, CI and installs; without it a one-time key is printed at start", example: "change-me-to-a-long-random-value", secret: true},
		{name: "LOCAL_CONSOLE", about: "true when the console is reachable only from this computer (for example a container published on 127.0.0.1): first-time setup needs no key", example: "true"},
		{name: "INGEST_TOKEN", about: "require collectors and apps to send this bearer token on the OTLP ports (or --ingest-token-file)", example: "change-me", secret: true},
		{name: "ENGINE", about: "address of the running engine, for command-line tools that talk to it (default http://127.0.0.1:7600)", example: "http://127.0.0.1:7600"},
		{name: "RULES_DIR", about: "rules folder or signed bundle for `scan` (older name of RULES)", example: "./rules"},
		{name: "DO_NOT_TRACK", raw: true, about: "1 turns off the learning signals and identity sent without a sign-in (consoledonottrack.com); PRI, Pro rules and fix safety, which need a sign-in, keep working", example: "1"},
		{name: "SIGNALS_ON_EXIT", about: "0 stops `scan` from sending the learning signals when it ends (a short, time-boxed upload; cloud.channels.signals: false stops all uploads)", example: "0"},
	}},
	{"Code index storage", []string{
		"Where CI pushes code indexes and the engine pulls them from. Settings ->",
		"Code indexes sets the same and wins over INDEX_STORE for `run`. Keys left empty in",
		"Settings are read from the standard variables below.",
	}, []directVar{
		{name: "INDEX_STORE", about: "storage location for `index push`, `index pull` and `run`: a folder, s3://bucket/prefix, gs://bucket/prefix or azblob://account/container/prefix", example: "s3://acme-code-indexes/ci"},
		{name: "AWS_ACCESS_KEY_ID", raw: true, about: "S3 access key id (also used for Google Cloud Storage when GCS_HMAC_ACCESS_ID is not set)", example: "AKIA...", secret: true},
		{name: "AWS_SECRET_ACCESS_KEY", raw: true, about: "S3 secret access key", example: "...", secret: true},
		{name: "AWS_SESSION_TOKEN", raw: true, about: "S3 session token, with temporary keys", example: "...", secret: true},
		{name: "AWS_REGION", raw: true, about: "S3 region (or AWS_DEFAULT_REGION; default us-east-1)", example: "us-east-1"},
		{name: "AWS_ENDPOINT_URL_S3", raw: true, about: "address of an S3-compatible store: MinIO, R2, Ceph (or AWS_ENDPOINT_URL)", example: "https://minio.example.com:9000"},
		{name: "AWS_WEB_IDENTITY_TOKEN_FILE", raw: true, about: "workload identity on Kubernetes (EKS IRSA or Pod Identity), with AWS_ROLE_ARN; set by the platform", example: "/var/run/secrets/eks.amazonaws.com/serviceaccount/token"},
		{name: "AWS_ROLE_ARN", raw: true, about: "role to assume with the web identity token", example: "arn:aws:iam::123456789012:role/code-index-reader"},
		{name: "GCS_HMAC_ACCESS_ID", raw: true, about: "Google Cloud Storage HMAC access id", example: "GOOG...", secret: true},
		{name: "GCS_HMAC_SECRET", raw: true, about: "Google Cloud Storage HMAC secret", example: "...", secret: true},
		{name: "AZURE_STORAGE_KEY", raw: true, about: "Azure storage account key", example: "base64...", secret: true},
		{name: "AZURE_STORAGE_SAS_TOKEN", raw: true, about: "Azure SAS token with read and list on the container (used before the key)", example: "sv=...", secret: true},
	}},
	{"Pull request comments and contributions", []string{
		"Used when no token is set in the integrations or contrib settings above;",
		"CI systems usually provide them.",
	}, []directVar{
		{name: "GITHUB_TOKEN", raw: true, about: "GitHub token for pull request comments and contributions", example: "ghp_...", secret: true},
		{name: "GITLAB_TOKEN", raw: true, about: "GitLab token for merge request comments", example: "glpat-...", secret: true},
		{name: "BITBUCKET_TOKEN", raw: true, about: "Bitbucket token for pull request comments", example: "...", secret: true},
	}},
	{"Pro rules and licenses", []string{
		"Most installs need none of these: Pro arrives with a Pro sign-in to the cloud, or with",
		"cloud.license_key (" + brand.Env("CLOUD_LICENSE_KEY") + ") on servers and in CI.",
	}, []directVar{
		{name: "LICENSE_ID", about: "license id, needed to accept Pro bundles (air-gapped installs)", example: "lic_..."},
		{name: "LICENSE_TOKEN", about: "license token for `rules pull` (or --license-file)", example: "...", secret: true},
		{name: "REGISTRY_URL", about: "rules registry address for `rules pull` (default: the built-in one)", example: "https://rules.example.com"},
		{name: "TRUST", about: "extra trusted public key files for rule bundles and Pro keys, comma-separated", example: "/etc/" + brand.BinaryName + "/keys/signing.pub.json"},
	}},
	{"GitHub App service", []string{
		"Read by `app serve` (docs/github-app-service.md); the flags of the same name win.",
	}, []directVar{
		{name: "APP_SERVE_LISTEN", about: "address the service listens on (default 127.0.0.1:7700)", example: "0.0.0.0:7700"},
		{name: "APP_SERVE_APP_ID", about: "the GitHub App's id (or its client id)", example: "123456"},
		{name: "APP_SERVE_PRIVATE_KEY_FILE", about: "the GitHub App's private key (PEM file)", example: "/run/secrets/github-app.pem"},
		{name: "APP_SERVE_WEBHOOK_SECRET_FILE", about: "file holding the app's webhook secret", example: "/run/secrets/github-webhook-secret"},
		{name: "APP_SERVE_WEBHOOK_SECRET", about: "the app's webhook secret itself, when no file is given", example: "change-me-to-a-long-random-value", secret: true},
		{name: "APP_SERVE_GITHUB_API", about: "GitHub REST API address (https://HOST/api/v3 for GitHub Enterprise Server)", example: "https://api.github.com"},
		{name: "APP_SERVE_OIDC_ISSUER", about: "OIDC issuer of the workflows' tokens", example: "https://token.actions.githubusercontent.com"},
		{name: "APP_SERVE_OIDC_AUDIENCE", about: "audience workflows request their OIDC token for (required)", example: "https://app-service.example.com"},
		{name: "APP_SERVE_TRUST_PROXY", about: "true behind a reverse proxy: rate-limit by the last X-Forwarded-For address", example: "true"},
		{name: "APP_SERVE_SETUP_PR_LIMIT", about: "repositories per installation event that get a setup pull request (default 20; 0 turns them off)", example: "20"},
		{name: "APP_SERVE_WORKFLOW_REF", about: "tag of the reusable workflow the setup pull request's workflow calls (default v0)", example: "v0"},
		{name: "APP_SERVE_BADGE_BASE_URL", about: "where PRI badges are served, for the badge line in setup pull requests (empty: no line)", example: "https://badges.example.com"},
		{name: "APP_SERVE_DOCS_URL", about: "documentation linked from setup pull requests and command replies", example: "https://docs.example.com/github-app"},
		{name: "APP_SERVE_EVENTS_URL", about: "where to send what the service did, as JSON events (https, or http to this machine; empty: off)", example: "https://events.example.com/app-events"},
		{name: "APP_SERVE_EVENTS_TOKEN_FILE", about: "file holding the bearer token sent with the events (required with the events URL)", example: "/run/secrets/app-events-token"},
	}},
	{"GitHub App workflow", []string{
		"Read by `app run` in the app's GitHub Actions workflow (docs/github-app.md). It never reads .env:",
		"set these in the workflow's environment.",
	}, []directVar{
		{name: "APP_URL", about: "the GitHub App service app run asks for its token (default: the build's; a placeholder means plain mode)", example: "https://app-service.example.com"},
	}},
}

// DirectEnvVariables are the variable names directSections documents.
func DirectEnvVariables() []string {
	var out []string
	for _, sec := range directSections {
		for _, v := range sec.vars {
			out = append(out, v.envName())
		}
	}
	sort.Strings(out)
	return out
}

func (v directVar) envName() string {
	if v.raw {
		return v.name
	}
	return brand.Env(v.name)
}

// EnvExample is a commented .env with every variable, for `config init --env`.
func EnvExample() string {
	var b strings.Builder
	rule := "# " + strings.Repeat("=", 74) + "\n"
	b.WriteString(rule)
	fmt.Fprintf(&b, "# %s engine settings, as environment variables\n", brand.DisplayName)
	b.WriteString(rule)
	b.WriteString("#\n# How to use this file:\n")
	b.WriteString("#   1. Copy it to .env (git ignores .env), next to where you start the engine,\n")
	fmt.Fprintf(&b, "#      or point %s at it.\n", brand.Env("ENV_FILE"))
	b.WriteString("#   2. Uncomment only the lines you need and fill in a value; the value after\n")
	b.WriteString("#      = shows the format. A commented line keeps the default.\n")
	fmt.Fprintf(&b, "#   3. Check what the engine picked up: %s config check\n", brand.BinaryName)
	b.WriteString("#   4. Restart the engine (or use Restart now in the console) to apply.\n#\n")
	b.WriteString("# Precedence: command-line flag > environment variable > .env > config.yaml\n")
	b.WriteString("# > default. Settings saved in the console go to config.yaml, and their\n")
	b.WriteString("# secrets to .env. Keep keys and tokens here or in your secret store,\n")
	b.WriteString("# never in config.yaml.\n")
	about := map[string]string{}
	for _, k := range envKeys {
		about[k.key] = k.about
	}
	placed := map[string]bool{}
	section := func(n int, title string, intro []string, keys []string) {
		if strings.HasPrefix(title, "Agent") {
			title = brand.DisplayName + " " + title
		}
		fmt.Fprintf(&b, "\n# %s\n# %d. %s\n# %s\n", strings.Repeat("-", 74), n, title, strings.Repeat("-", 74))
		for _, l := range intro {
			fmt.Fprintf(&b, "# %s\n", l)
		}
		for _, k := range keys {
			if _, ok := about[k]; !ok || placed[k] {
				continue
			}
			placed[k] = true
			secret := ""
			if secretKeys[k] && !strings.Contains(about[k], "secret") {
				secret = " [secret]"
			}
			fmt.Fprintf(&b, "\n# %s%s\n# %s=%s\n", about[k], secret, KeyEnv(k), envExampleValue[k])
		}
	}
	for i, sec := range envSections {
		section(i+1, sec.title, sec.intro, sec.keys)
	}
	var rest []string
	for _, k := range envKeys {
		if !placed[k.key] {
			rest = append(rest, k.key)
		}
	}
	n := len(envSections)
	if len(rest) > 0 {
		n++
		section(n, "Other settings", nil, rest)
	}
	for _, sec := range directSections {
		n++
		fmt.Fprintf(&b, "\n# %s\n# %d. %s\n# %s\n", strings.Repeat("-", 74), n, sec.title, strings.Repeat("-", 74))
		for _, l := range sec.intro {
			fmt.Fprintf(&b, "# %s\n", l)
		}
		for _, v := range sec.vars {
			secret := ""
			if v.secret {
				secret = " [secret]"
			}
			fmt.Fprintf(&b, "\n# %s%s\n# %s=%s\n", v.about, secret, v.envName(), v.example)
		}
	}
	fmt.Fprintf(&b, "\n# %s\n# Older names still accepted: %s, %s,\n# %s and %s (use the LLM_ variables above instead).\n", strings.Repeat("-", 74),
		brand.Env("MODELS_PROVIDER"), brand.Env("MODELS_MODEL"), brand.Env("MODELS_BASE_URL"), brand.Env("MODELS_API_KEY"))
	b.WriteString("#\n# Any command flag can also be set as <PREFIX><COMMAND>_<FLAG>, for example\n")
	fmt.Fprintf(&b, "# %s or %s.\n", brand.Env("SCAN_FORMAT"), brand.Env("RUN_INDEX_SOURCE"))
	return b.String()
}

// EnvVariables lists every config variable name, sorted, for docs and tests.
func EnvVariables() []string {
	var out []string
	for _, k := range envKeys {
		out = append(out, KeyEnv(k.key))
	}
	sort.Strings(out)
	return out
}

// shortDuration writes a duration the way people type it: "1h", "30m",
// "1h30m", not "1h0m0s".
func shortDuration(d time.Duration) string {
	out := d.String()
	if strings.HasSuffix(out, "m0s") {
		out = strings.TrimSuffix(out, "0s")
	}
	if strings.HasSuffix(out, "h0m") {
		out = strings.TrimSuffix(out, "0m")
	}
	return out
}
