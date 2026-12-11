// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package config reads the engine's config file (config.yaml).
//
// The file holds the settings a command would otherwise need as flags: what
// to scan, where the engine keeps its data, and whether a model of the
// customer's choosing may be asked for help. Commands read it when no flag
// says otherwise; a flag given on the command line always wins.
//
// A missing, unreadable or out-of-date file is reported as an error that
// names the file and the fix, so a user is never left guessing why a command
// did nothing. The file may hold an API key, so it is never printed, and
// Warnings reports a file other users can read.
package config

import (
	"bytes"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/models"
)

// Version is the config format this engine reads.
const Version = 1

// DefaultFile is the file name looked for in the current folder.
const DefaultFile = "config.yaml"

//go:embed config.example.yaml
var template string

// Template returns the commented example config that `config init` writes.
func Template() string { return template }

// ErrNotFound means no config file exists where one was looked for.
var ErrNotFound = errors.New("no config file found")

// Config is a loaded and validated config file.
type Config struct {
	Version      int      `yaml:"version"`
	Path         string   `yaml:"path"`
	Repo         string   `yaml:"repo"`
	Exclude      []string `yaml:"exclude"`
	IncludeTests bool     `yaml:"include_tests"`
	Format       string   `yaml:"format"`
	Rules        string   `yaml:"rules"`
	DataDir      string   `yaml:"data_dir"`
	// EventsDays is how long the operations log behind the dashboard is
	// kept (default 365).
	EventsDays   int          `yaml:"events_days"`
	LLM          LLM          `yaml:"llm"`
	Integrations Integrations `yaml:"integrations"`
	Contrib      Contrib      `yaml:"contrib"`
	Index        Index        `yaml:"index"`
	Run          Run          `yaml:"run"`
	Cloud        Cloud        `yaml:"cloud"`
	// FixSafety and Notify are fix safety's paid steps after a fix is
	// deployed.
	FixSafety FixSafety `yaml:"fix_safety"`
	Notify    Notify    `yaml:"notify"`
	// CIGate is the Pro CI/CD check that runs before a fix pull request is
	// opened.
	CIGate CIGate `yaml:"ci_gate"`

	// File is the path the config was read from; Dir is its folder.
	File string `yaml:"-"`
	Dir  string `yaml:"-"`
	// Warnings are problems that do not stop a command, such as a key file
	// other users can read.
	Warnings []string `yaml:"-"`
	// Sources records which keys an environment variable set, as
	// "env VAR" or ".env VAR", for `config check`.
	Sources map[string]string `yaml:"-"`
	// Rejected, when set, says the config or environment that was found
	// could not be used (why): the command runs on defaults, but nothing is
	// sent to Tomosu cloud until it is fixed.
	Rejected string `yaml:"-"`
}

// Key is the key sent to the chosen provider: its own key, otherwise
// api_key (which also falls back to the provider's usual variable).
func (l LLM) Key() string {
	if k := l.ProviderKey(l.Provider); k != "" {
		return k
	}
	return l.APIKey
}

// ProviderKey is the provider's own key, or "".
func (l LLM) ProviderKey(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case models.Anthropic:
		return l.AnthropicAPIKey
	case models.OpenAI:
		return l.OpenAIAPIKey
	}
	return ""
}

// LLM is the optional model fallback for scan.
type LLM struct {
	Enabled  bool   `yaml:"enabled"`
	Provider string `yaml:"provider"`
	Model    string `yaml:"model"`
	APIKey   string `yaml:"api_key"`
	// AnthropicAPIKey and OpenAIAPIKey are each provider's own key, so
	// switching provider needs no new key. The chosen provider's own key
	// wins; APIKey is the fallback for any provider.
	AnthropicAPIKey string        `yaml:"anthropic_api_key"`
	OpenAIAPIKey    string        `yaml:"openai_api_key"`
	BaseURL         string        `yaml:"base_url"`
	Timeout         time.Duration `yaml:"timeout"`
	MaxFunctions    int           `yaml:"max_functions"`
	MaxCalls        int           `yaml:"max_calls"`
	// MaxBatchTokens is the most estimated tokens one request may carry. Many
	// functions go to the model in one request; when the next one would not
	// fit, a new request is started.
	MaxBatchTokens int `yaml:"max_batch_tokens"`

	// Switches for each kind of model work. Unset means on, so a
	// file written before they existed behaves as before.
	Validate *bool `yaml:"validate"` // case 1: validate rule findings that have a template fix
	Draft    *bool `yaml:"draft"`    // case 2: draft fixes where a rule has none
	Review   *bool `yaml:"review"`   // case 3: review code no rule matched
	Runtime  *bool `yaml:"runtime"`  // model assist for runtime findings in `run`
	Digest   *bool `yaml:"digest"`   // weekly digest of agent work
	// RepairAttempts is how many times a draft that fails verification is
	// sent back with the failure. Default 2.
	RepairAttempts int `yaml:"repair_attempts"`
	// HideDoubted hides rule findings the model doubts. Off by default: a
	// doubt only lowers the ranking.
	HideDoubted bool `yaml:"hide_doubted"`
	// ShowSuggested shows AI-suggested findings found next to rule findings,
	// labelled AI-suggested and ranked below them. On by default: a scan that hides what the model found because one rule
	// matched elsewhere loses the findings users most need. Set false to keep
	// them in shadow (counted, remembered, not shown).
	ShowSuggested *bool `yaml:"show_suggested"`
	// MemoryDays is how long agent memory is kept. Default 30.
	MemoryDays int `yaml:"memory_days"`
	// MaxRunTokens caps the estimated tokens sent in one run (default:
	// max_calls × max_batch_tokens). MaxRunTime caps the time model work may
	// take in one run (default 10m); when it runs out the work already done is
	// kept and the rest is skipped.
	MaxRunTokens int           `yaml:"max_run_tokens"`
	MaxRunTime   time.Duration `yaml:"max_run_time"`
	// Concurrency is how many requests may be in flight at once within one
	// kind of model work. Default 4; 1 sends them one after another.
	Concurrency int `yaml:"concurrency"`

	// RuntimeScheduleValue is when the running engine's agent works
	// (agentcontrol.go): continuous (default), hourly, daily, every <duration>,
	// on-signal or manual. Read it through RuntimeSchedule.
	RuntimeScheduleValue string `yaml:"runtime_schedule"`
	// RuntimeMinSeverity and RuntimeSignals choose what the on-signal schedule
	// works on: findings of at least this severity (default high), and, when
	// set, routed signals whose id or category starts with one of these.
	RuntimeMinSeverity string   `yaml:"runtime_min_severity"`
	RuntimeSignals     []string `yaml:"runtime_signals"`
	// MaxDailyCalls caps model requests a day for everything the engine does
	// with the model (default 200, 0 = no cap); MaxDailyTokens caps their
	// estimated tokens (default 0 = no cap). Read the first through DailyCalls.
	MaxDailyCalls  *int `yaml:"max_daily_calls"`
	MaxDailyTokens int  `yaml:"max_daily_tokens"`
}

// On reports a switch, treating unset as on.
func On(b *bool) bool { return b == nil || *b }

// Integrations are the code hosts findings are posted to.
// Tokens are best kept in .env or CI secrets.
type Integrations struct {
	GitHub    HostSettings `yaml:"github"`
	GitLab    HostSettings `yaml:"gitlab"`
	Bitbucket HostSettings `yaml:"bitbucket"`
}

// HostSettings is one code host: its API (empty for the public service),
// the repository (GitHub owner/name, GitLab project path or id, Bitbucket
// workspace/repository) and a token.
type HostSettings struct {
	API string `yaml:"api"`
	// Web is the host's web address (GitHub Enterprise Server); empty for
	// the public service or when it follows from API.
	Web   string `yaml:"web,omitempty"`
	Repo  string `yaml:"repo"`
	Token string `yaml:"token"`
}

// Contrib is where contributions go: a GitHub repository
// (owner/name) for pull requests, or empty to save bundles only.
type Contrib struct {
	Repo  string `yaml:"repo"`
	API   string `yaml:"api"`
	Token string `yaml:"token"`
	// GitHubRepo is where "Open a pull request on GitHub" proposes a
	// contribution, in the contributor's own account, through GitHub's
	// web flow (owner/name; default DefaultContribGitHub).
	GitHubRepo string `yaml:"github_repo"`
}

// DefaultContribGitHub is the rules repository contributions are proposed
// to until a public one exists.
const DefaultContribGitHub = "tomosuai/tomosu"

// ContribGitHubRepo is the repository contributions are proposed to.
func (c *Config) ContribGitHubRepo() string {
	if r := strings.TrimSpace(c.Contrib.GitHubRepo); r != "" {
		return r
	}
	return DefaultContribGitHub
}

// Index holds the settings of `index`.
type Index struct {
	Out      string   `yaml:"out"`
	Services []string `yaml:"services"`
}

// Run holds the settings of `run`. Ports are pointers so that an empty
// string (disable the port) differs from a missing key (use the default).
type Run struct {
	Listen       string   `yaml:"listen"`
	UI           *string  `yaml:"ui"`
	OTLPGRPCPort *string  `yaml:"otlp_grpc_port"`
	OTLPHTTPPort *string  `yaml:"otlp_http_port"`
	IndexDir     string   `yaml:"index_dir"`
	Sources      []string `yaml:"sources"`
	// OTLPAddress is the host name apps and collectors use to reach the
	// OTLP ports (a container or Kubernetes service name, or a host name).
	// Shown in the console's instructions only; it does not change what
	// the engine listens on.
	OTLPAddress string `yaml:"otlp_address"`
	// DockerNetwork is the Docker network an app or collector container
	// joins to reach the engine, shown in the console's instructions.
	DockerNetwork string `yaml:"docker_network"`
	// Admins are GitHub logins allowed to change settings in the console
	// once GitHub is connected.
	Admins []string `yaml:"admins"`
	// ConsoleRead says who may look at findings, patches and other data in
	// the console: auto (the default: anyone on the engine's own computer,
	// everyone else signs in or uses a key), sign-in (always), or open
	// (anyone who can reach the console, as before).
	ConsoleRead string `yaml:"console_read"`
	// ConsoleHosts are extra host names the console answers to (its address
	// behind a proxy or DNS name), besides localhost, 127.0.0.1 and ::1.
	ConsoleHosts []string `yaml:"console_hosts"`
	// Where CI keeps the code indexes (indexstore.go): local (the index
	// folder only, the default), s3, gcs or azure. With a bucket, the
	// engine pulls new index packages from it into IndexDir.
	IndexStore        string        `yaml:"index_store"`
	IndexBucket       string        `yaml:"index_bucket"`
	IndexPrefix       string        `yaml:"index_prefix"`
	IndexRegion       string        `yaml:"index_region"`
	IndexEndpoint     string        `yaml:"index_endpoint"`
	IndexAzureAccount string        `yaml:"index_azure_account"`
	IndexPullInterval time.Duration `yaml:"index_pull_interval"`
	// IndexMaxMB is the most a code index may be, in MB, compressed or
	// decompressed (default 256, at most 2048). Raise it for very large
	// repositories.
	IndexMaxMB int `yaml:"index_max_mb"`
	// Secrets: kept in .env, never in the config file.
	IndexAccessKeyID string `yaml:"index_access_key_id"`
	IndexSecretKey   string `yaml:"index_secret_key"`
	IndexAzureKey    string `yaml:"index_azure_key"`
	IndexAzureSAS    string `yaml:"index_azure_sas"`
	// EvalInterval is how often runtime signals are evaluated (the
	// --eval-interval flag; default 1m).
	EvalInterval time.Duration `yaml:"eval_interval"`
	// Ingest is on (default) or paused: paused drops OpenTelemetry data as it
	// arrives, counted, without ever slowing the sender.
	Ingest string `yaml:"ingest"`
}

// Cloud holds the settings of the link to Tomosu cloud: where it is, how to
// reach it through a proxy or a gateway, and what is sent to it. The learning
// signals (and identity) are sent without a sign-up; PRI, outcomes and Pro
// rules need one. Enabled false sends nothing at all.
type Cloud struct {
	// Enabled is the master switch. false: nothing at all is sent to the
	// cloud and sign-in is refused. Default true. The `cloud off`
	// switch (per user account) and a rejected config also turn everything off.
	Enabled *bool `yaml:"enabled"`
	// URL is the cloud's address. Empty means the address built into this
	// binary (branding.yaml cloud_url). http is accepted for localhost only.
	URL string `yaml:"url"`
	// Proxy is an HTTP(S) proxy for the cloud link. Empty uses the standard
	// HTTPS_PROXY / HTTP_PROXY / NO_PROXY variables.
	Proxy string `yaml:"proxy"`
	// CAFile is a PEM bundle of extra certificate authorities to trust for
	// the cloud link, for a gateway or inspecting proxy with a private CA.
	CAFile string `yaml:"ca_file"`
	// Timeout is the time one request may take (default 15s).
	Timeout time.Duration `yaml:"timeout"`
	// SyncInterval is how often measurements are sent and scores fetched
	// once signed in, on top of the syncs any change sets off (an Accept, a
	// Reject, a finished scan, a fix pull request closing). Default 1m.
	SyncInterval time.Duration `yaml:"sync_interval"`
	// SignalsInterval is how often learning signals are sent
	// (package signals). Default 1h, at least 10m.
	SignalsInterval time.Duration `yaml:"signals_interval"`
	Channels        CloudChannels `yaml:"channels"`
	// ProRules are the Pro rules a Pro account receives.
	ProRules CloudProRules `yaml:"pro_rules"`
	// LicenseKey lets an engine nobody signs in to (a server, CI) fetch its
	// account's Pro rules. A sign-in wins
	// when there is one. Secret: kept in .env, never in the config file.
	LicenseKey string `yaml:"license_key"`
	// MachineKey makes the install id every request carries a one-way hash
	// of this computer's machine id (the same for every data folder on it).
	// false uses this install's random id, which is new when the data folder
	// is deleted. Default true.
	MachineKey *bool `yaml:"machine_key"`
}

// CloudProRules sets how Pro rules are kept current.
type CloudProRules struct {
	// UpdateInterval is how often newer Pro rules are fetched: 24h (daily,
	// the default) or 168h (weekly). A sign-in and Update now fetch at once.
	UpdateInterval time.Duration `yaml:"update_interval"`
	// AllowReadable accepts Pro rules sent signed but not encrypted. For
	// development and testing with the owner's own account only; off by
	// default, and the console says when it is on.
	AllowReadable bool `yaml:"allow_readable"`
}

// CloudChannels switches on what may be sent to the cloud, one by one.
type CloudChannels struct {
	// PRI sends per-index PRI measurements (opaque handles, numbers only)
	// once signed in. Default true.
	PRI *bool `yaml:"pri"`
	// Signals sends learning signals, with no sign-in: how rules and fixes
	// fare, what Tomosu Agent did, how the product is used and set up, and
	// what each person did under a look-alike key. Never code or file paths
	// (`signals show`). DO_NOT_TRACK also turns it off. Default true.
	Signals *bool `yaml:"signals"`
	// Identity also sends, with the learning signals, the logins, user ids
	// and names of people who sign in to or act in the engine (GitHub,
	// GitLab, Bitbucket), their organizations, the owner of each repository
	// and the names of public repositories, so the look-alike keys can be
	// matched to people. Never private repository names, e-mail addresses,
	// code, paths or secrets. Default true.
	Identity *bool `yaml:"identity"`
	// Outcomes sends what happened to accepted fixes and how their services
	// behaved before and after the deploy (codes and numbers only), for fix
	// safety's verdicts. Only with a Tomosu cloud plan that includes fix
	// safety; otherwise nothing is sent. Default true.
	Outcomes *bool `yaml:"outcomes"`
}

// FixSafety sets what the engine does with Tomosu cloud's verdicts.
type FixSafety struct {
	// AutoRevert opens the revert pull request of a fix that regressed
	// production by itself, instead of waiting for a click. It is never
	// merged automatically: a person reviews and merges it. Default false.
	AutoRevert bool `yaml:"auto_revert"`
}

// CI/CD gate modes: Tomosu's own review, or the person's own prompt.
const (
	GateModeTomosu = "tomosu"
	GateModeCustom = "custom"
)

// MaxGatePrompt is the longest CI/CD prompt a person can save, in characters.
const MaxGatePrompt = 4000

// CIGate is the Pro CI/CD check before a fix pull request opens: one model
// call through Tomosu cloud decides whether the changes are ready to merge.
// Off by default. It is read live, so changing it needs no restart.
type CIGate struct {
	// Enabled turns the check on.
	Enabled bool `yaml:"enabled"`
	// Mode is "tomosu" (Tomosu's own review, the default) or "custom" (the
	// person's prompt below is added to it).
	Mode string `yaml:"mode"`
	// Prompt is what the person wants checked, in their own words. Used
	// only in "custom" mode.
	Prompt string `yaml:"prompt"`
}

// Custom reports whether the person's own prompt is in use.
func (g CIGate) Custom() bool { return g.Mode == GateModeCustom && strings.TrimSpace(g.Prompt) != "" }

// Notify is where alerts go when a person is needed (a fix regressed
// production). Slack and email only.
type Notify struct {
	// SlackWebhook is a Slack incoming webhook URL. Secret.
	SlackWebhook string `yaml:"slack_webhook"`
	// EmailTo is who gets alert emails, comma-separated.
	EmailTo []string `yaml:"email_to"`
	// EmailFrom is the sender address.
	EmailFrom string `yaml:"email_from"`
	// SMTPURL is the mail server, smtp://user:password@host:587. Secret.
	SMTPURL string `yaml:"smtp_url"`
}

// Defaults for the cloud link when the file leaves them out.
const (
	DefaultCloudTimeout      = 15 * time.Second
	DefaultCloudSyncInterval = time.Minute
	// MinCloudSyncInterval keeps a typo from turning into a request storm.
	MinCloudSyncInterval = time.Minute
	// DefaultSignalsInterval and MinSignalsInterval: cloud.signals_interval.
	DefaultSignalsInterval = time.Hour
	MinSignalsInterval     = 10 * time.Minute
)

// Defaults for the model limits when the file leaves them out.
const (
	DefaultTimeout      = 60 * time.Second
	DefaultMaxFunctions = 20
	DefaultMaxCalls     = 30
	// DefaultMaxBatchTokens leaves room for the reply in a small context
	// window; raise it for a model with a large one.
	DefaultMaxBatchTokens = 6000
	// DefaultRepairAttempts and DefaultMemoryDays are the model assist defaults.
	DefaultRepairAttempts = 2
	DefaultMemoryDays     = 30
	DefaultMaxRunTime     = 10 * time.Minute
	DefaultConcurrency    = 4
	// MinBatchTokens is the smallest max_batch_tokens accepted: below this a
	// single ordinary function would not fit in a request.
	MinBatchTokens = 1000
)

// Find returns the config file to use. An explicit path (the --config flag,
// then the CONFIG environment variable) wins; otherwise ./config.yaml is
// used. explicit reports whether the user named the file, which decides how
// strict callers should be about a bad file. ErrNotFound is returned when
// the default file does not exist; a named file that does not exist is an
// error that says so.
func Find(flagPath string) (path string, explicit bool, err error) {
	if p := firstNonEmpty(flagPath, os.Getenv(brand.Env("CONFIG"))); p != "" {
		if _, err := os.Stat(p); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return p, true, fmt.Errorf("config file %s does not exist; %s", p, setupHint())
			}
			return p, true, fmt.Errorf("config file %s: %w", p, err)
		}
		return p, true, nil
	}
	if _, err := os.Stat(DefaultFile); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, ErrNotFound
		}
		return DefaultFile, false, fmt.Errorf("config file %s: %w", DefaultFile, err)
	}
	return DefaultFile, false, nil
}

// SetupHint tells a user how to get a working config.
func setupHint() string {
	return fmt.Sprintf("run `%s config init` to create one", brand.BinaryName)
}

// Load reads, decodes and validates the file at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config file %s: %w", path, err)
	}
	c, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("config file %s: %w", path, err)
	}
	c.File = path
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("config file %s: %w", path, err)
	}
	c.Dir = filepath.Dir(abs)
	if err := c.applyEnv(); err != nil {
		return nil, err
	}
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("config file %s with environment overrides: %w", path, err)
	}
	if err := c.resolve(); err != nil {
		return nil, fmt.Errorf("config file %s: %w", path, err)
	}
	plainKey := false
	for _, k := range []string{c.LLM.APIKey, c.LLM.AnthropicAPIKey, c.LLM.OpenAIAPIKey} {
		plainKey = plainKey || (k != "" && !isEnvRef(k))
	}
	if st, err := os.Stat(path); err == nil && st.Mode().Perm()&0o077 != 0 && plainKey {
		c.Warnings = append(c.Warnings, fmt.Sprintf("%s holds an API key but can be read by other users; run `chmod 600 %s`", path, path))
	}
	return c, nil
}

// Parse decodes and validates config text. Unknown keys are an error, so a
// config written for another version of the engine is noticed.
func Parse(data []byte) (*Config, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("the file is empty; %s", setupHint())
	}
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("the file is empty; %s", setupHint())
		}
		if strings.Contains(err.Error(), "not found in type") {
			return nil, fmt.Errorf("%v (the file may be out of date; compare it with the output of `%s config init`)", err, brand.BinaryName)
		}
		return nil, fmt.Errorf("it is not valid: %v", err)
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) validate() error {
	switch {
	case c.Version == 0:
		return fmt.Errorf("version is missing or 0; the file is out of date, set `version: %d` and compare it with the output of `%s config init`", Version, brand.BinaryName)
	case c.Version != Version:
		return fmt.Errorf("version %d is not supported (this engine reads version %d); the file is out of date, run `%s config init` to see the current format", c.Version, Version, brand.BinaryName)
	}
	switch c.Format {
	case "", "text", "json", "sarif", "gitlab":
	default:
		return fmt.Errorf("format %q is not valid; use text, json, sarif or gitlab", c.Format)
	}
	if c.EventsDays < 0 {
		return errors.New("events_days cannot be negative")
	}
	if c.LLM.Timeout < 0 || c.LLM.MaxFunctions < 0 || c.LLM.MaxCalls < 0 || c.LLM.MaxBatchTokens < 0 || c.LLM.RepairAttempts < 0 || c.LLM.MemoryDays < 0 || c.LLM.MaxRunTokens < 0 || c.LLM.MaxRunTime < 0 || c.LLM.Concurrency < 0 {
		return errors.New("llm.timeout, llm.max_functions, llm.max_calls, llm.max_batch_tokens, llm.repair_attempts, llm.memory_days, llm.max_run_tokens, llm.max_run_time and llm.concurrency cannot be negative")
	}
	if c.LLM.MaxBatchTokens != 0 && c.LLM.MaxBatchTokens < MinBatchTokens {
		return fmt.Errorf("llm.max_batch_tokens %d is too small to hold one function; use at least %d (the default is %d)", c.LLM.MaxBatchTokens, MinBatchTokens, DefaultMaxBatchTokens)
	}
	if err := c.Run.validateIndexStore(); err != nil {
		return err
	}
	for _, s := range c.Run.Sources {
		if k, v, ok := strings.Cut(s, "="); !ok || k == "" || v == "" {
			return fmt.Errorf("run.sources entry %q must look like repo=folder", s)
		}
	}
	if err := c.validateGate(); err != nil {
		return err
	}
	if err := c.validateAgentControl(); err != nil {
		return err
	}
	return c.validateCloud()
}

// validateGate checks the CI/CD gate settings.
func (c *Config) validateGate() error {
	switch c.CIGate.Mode {
	case "", GateModeTomosu, GateModeCustom:
	default:
		return fmt.Errorf("ci_gate.mode %q is not valid; use %s or %s", c.CIGate.Mode, GateModeTomosu, GateModeCustom)
	}
	if n := len([]rune(c.CIGate.Prompt)); n > MaxGatePrompt {
		return fmt.Errorf("ci_gate.prompt is %d characters; the most it can be is %d", n, MaxGatePrompt)
	}
	return nil
}

// validateCloud checks the cloud link settings. A sign-in token travels on
// this link, so plain http is accepted only for a localhost cloud.
func (c *Config) validateCloud() error {
	if c.Cloud.Timeout < 0 || c.Cloud.SyncInterval < 0 {
		return errors.New("cloud.timeout and cloud.sync_interval cannot be negative")
	}
	if c.Cloud.SyncInterval != 0 && c.Cloud.SyncInterval < MinCloudSyncInterval {
		return fmt.Errorf("cloud.sync_interval %s is too short; use at least %s", c.Cloud.SyncInterval, MinCloudSyncInterval)
	}
	if c.Cloud.SignalsInterval < 0 || (c.Cloud.SignalsInterval > 0 && c.Cloud.SignalsInterval < MinSignalsInterval) {
		return fmt.Errorf("cloud.signals_interval %s is too short; use at least %s", c.Cloud.SignalsInterval, MinSignalsInterval)
	}
	if raw := strings.TrimSpace(expand(c.Cloud.URL)); raw != "" {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return fmt.Errorf("cloud.url %q is not a web address; use https://host or http://localhost:8001", raw)
		}
		switch {
		case u.Scheme == "https":
		case u.Scheme == "http" && isLoopbackHost(u.Hostname()):
		default:
			return fmt.Errorf("cloud.url %q must use https (plain http is accepted only for localhost), because the sign-in token travels on it", raw)
		}
	}
	if raw := strings.TrimSpace(expand(c.Cloud.Proxy)); raw != "" {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5") {
			return fmt.Errorf("cloud.proxy %q must look like http://proxy.example.com:3128", raw)
		}
	}
	return nil
}

func isLoopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

var envRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func isEnvRef(s string) bool { return envRef.MatchString(s) }

// expand replaces ${VAR} with the variable's value. A variable that is not
// set expands to the empty string.
func expand(s string) string {
	return envRef.ReplaceAllStringFunc(s, func(m string) string {
		return os.Getenv(envRef.FindStringSubmatch(m)[1])
	})
}

// resolve fills defaults, expands ${VAR}, makes paths absolute and checks the
// settings that depend on the environment.
func (c *Config) resolve() error {
	if c.Format == "" {
		c.Format = "text"
	}
	if c.LLM.Timeout == 0 {
		c.LLM.Timeout = DefaultTimeout
	}
	if c.LLM.MaxFunctions == 0 {
		c.LLM.MaxFunctions = DefaultMaxFunctions
	}
	if c.LLM.MaxCalls == 0 {
		c.LLM.MaxCalls = DefaultMaxCalls
	}
	if c.LLM.MaxBatchTokens == 0 {
		c.LLM.MaxBatchTokens = DefaultMaxBatchTokens
	}
	if c.LLM.RepairAttempts == 0 {
		c.LLM.RepairAttempts = DefaultRepairAttempts
	}
	if c.LLM.MemoryDays == 0 {
		c.LLM.MemoryDays = DefaultMemoryDays
	}
	if c.LLM.MaxRunTokens == 0 {
		c.LLM.MaxRunTokens = c.LLM.MaxCalls * c.LLM.MaxBatchTokens
	}
	if c.LLM.MaxRunTime == 0 {
		c.LLM.MaxRunTime = DefaultMaxRunTime
	}
	if c.LLM.Concurrency == 0 {
		c.LLM.Concurrency = DefaultConcurrency
	}
	if c.LLM.Provider == "" {
		c.LLM.Provider = models.OpenAI
	}
	c.LLM.Model = strings.TrimSpace(expand(c.LLM.Model))
	c.LLM.BaseURL = strings.TrimSpace(expand(c.LLM.BaseURL))
	c.LLM.APIKey = strings.TrimSpace(expand(c.LLM.APIKey))
	c.LLM.AnthropicAPIKey = strings.TrimSpace(expand(c.LLM.AnthropicAPIKey))
	c.LLM.OpenAIAPIKey = strings.TrimSpace(expand(c.LLM.OpenAIAPIKey))
	for _, t := range []*string{&c.Integrations.GitHub.Token, &c.Integrations.GitLab.Token, &c.Integrations.Bitbucket.Token, &c.Contrib.Token} {
		*t = strings.TrimSpace(expand(*t))
	}
	if c.LLM.APIKey == "" {
		if name := models.KeyEnv(c.LLM.Provider); name != "" {
			c.LLM.APIKey = strings.TrimSpace(os.Getenv(name))
		}
	}
	if c.Path != "" {
		c.Path = c.abs(c.Path)
	}
	c.Cloud.URL = strings.TrimRight(strings.TrimSpace(expand(c.Cloud.URL)), "/")
	c.Cloud.Proxy = strings.TrimSpace(expand(c.Cloud.Proxy))
	c.Cloud.CAFile = c.absIfSet(strings.TrimSpace(expand(c.Cloud.CAFile)))
	if c.Cloud.Timeout == 0 {
		c.Cloud.Timeout = DefaultCloudTimeout
	}
	if c.Cloud.SyncInterval == 0 {
		c.Cloud.SyncInterval = DefaultCloudSyncInterval
	}
	c.Rules = c.absIfSet(c.Rules)
	c.DataDir = c.absIfSet(c.DataDir)
	c.Run.IndexDir = c.absIfSet(c.Run.IndexDir)
	c.Index.Out = c.absIfSet(c.Index.Out)
	for i, s := range c.Run.Sources {
		k, v, _ := strings.Cut(s, "=")
		c.Run.Sources[i] = k + "=" + c.abs(v)
	}
	if c.LLM.Enabled {
		if c.LLM.Key() == "" && models.NeedsKey(c.LLM.Provider) {
			return fmt.Errorf("llm.enabled is true but there is no API key: set llm.api_key (for example ${%s}) and export that variable, or set llm.enabled to false", firstNonEmpty(models.KeyEnv(c.LLM.Provider), "API_KEY"))
		}
		if err := c.ModelsConfig().Validate(); err != nil {
			return fmt.Errorf("llm.enabled is true but the model settings are incomplete: %v (set them in llm:, or set llm.enabled to false)", err)
		}
	}
	return nil
}

func (c *Config) abs(p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(c.Dir, p)
}

func (c *Config) absIfSet(p string) string {
	if p == "" {
		return ""
	}
	return c.abs(p)
}

// ScanPath returns the folder to scan, or an error when the file names none
// or names one that is not a folder.
func (c *Config) ScanPath() (string, error) {
	if c.Path == "" {
		if c.File == "(environment)" {
			return "", fmt.Errorf("no path given: pass one (`%s scan <path>`) or set %s", brand.BinaryName, KeyEnv("path"))
		}
		return "", fmt.Errorf("config file %s has no path; set `path:` to the folder to scan", c.File)
	}
	st, err := os.Stat(c.Path)
	if err != nil {
		return "", fmt.Errorf("config file %s: path %s does not exist; set `path:` to the folder to scan", c.File, c.Path)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("config file %s: path %s is a file; set `path:` to a folder", c.File, c.Path)
	}
	return c.Path, nil
}

// ModelsConfig returns the model settings in the form the models package
// uses. The key lives only in memory; nothing here prints it.
func (c *Config) ModelsConfig() models.Config {
	return models.Config{
		Provider: strings.ToLower(strings.TrimSpace(c.LLM.Provider)),
		Model:    c.LLM.Model,
		BaseURL:  c.LLM.BaseURL,
		APIKey:   c.LLM.Key(),
		Timeout:  c.LLM.Timeout,
	}
}

// A Setting names a command-line flag and the value the config gives it.
type Setting struct {
	Flag  string
	Value string
}

// Overlay gives each flag in settings the config's value, unless the user
// set that flag on the command line. A flag counts as set only when it was
// really passed (flag.Visit), never because its value looks empty, so
// `--format text` beats `format: json`. Values go through flag.Set, so they
// are parsed and validated exactly like a typed flag. Call it after parsing.
func Overlay(set *flag.FlagSet, source string, settings []Setting) error {
	given := map[string]bool{}
	set.Visit(func(f *flag.Flag) { given[f.Name] = true })
	for _, s := range settings {
		if given[s.Flag] {
			continue
		}
		if set.Lookup(s.Flag) == nil {
			return fmt.Errorf("internal error: no flag --%s to set from %s", s.Flag, source)
		}
		if err := set.Set(s.Flag, s.Value); err != nil {
			return fmt.Errorf("config file %s: the value %q for --%s is not valid: %v", source, s.Value, s.Flag, err)
		}
	}
	return nil
}

// ScanSettings are the flags `scan` takes from the config.
func (c *Config) ScanSettings() []Setting {
	var s []Setting
	add := func(flag, v string) {
		if v != "" {
			s = append(s, Setting{flag, v})
		}
	}
	add("repo", c.Repo)
	add("format", c.Format)
	add("rules", c.Rules)
	add("data-dir", c.DataDir)
	for _, e := range c.Exclude {
		add("exclude", e)
	}
	if c.IncludeTests {
		add("include-tests", "true")
	}
	return s
}

// FindingSettings are the flags that `explain` and `fix` take from the config.
// They must agree with ScanSettings, or a finding id printed by `scan` would
// not be found by the command that acts on it: ids depend on the repository
// name and on the rules.
func (c *Config) FindingSettings() []Setting {
	var s []Setting
	add := func(flag, v string) {
		if v != "" {
			s = append(s, Setting{flag, v})
		}
	}
	add("repo", c.Repo)
	add("rules", c.Rules)
	add("data-dir", c.DataDir)
	return s
}

// IndexSettings are the flags `index` takes from the config.
func (c *Config) IndexSettings() []Setting {
	var s []Setting
	add := func(flag, v string) {
		if v != "" {
			s = append(s, Setting{flag, v})
		}
	}
	add("repo", c.Repo)
	add("out", c.Index.Out)
	for _, e := range c.Exclude {
		add("exclude", e)
	}
	for _, svc := range c.Index.Services {
		add("service", svc)
	}
	return s
}

// RunSettings are the flags `run` takes from the config.
func (c *Config) RunSettings() []Setting {
	var s []Setting
	add := func(flag, v string) {
		if v != "" {
			s = append(s, Setting{flag, v})
		}
	}
	addPtr := func(flag string, v *string) {
		if v != nil {
			s = append(s, Setting{flag, *v})
		}
	}
	add("data-dir", c.DataDir)
	add("rules", c.Rules)
	add("listen", c.Run.Listen)
	addPtr("ui", c.Run.UI)
	addPtr("otlp-grpc-port", c.Run.OTLPGRPCPort)
	addPtr("otlp-http-port", c.Run.OTLPHTTPPort)
	add("index-dir", c.Run.IndexDir)
	if c.Run.IndexPullInterval > 0 {
		add("index-pull-interval", c.Run.IndexPullInterval.String())
	}
	if c.Run.EvalInterval > 0 {
		add("eval-interval", c.Run.EvalInterval.String())
	}
	for _, src := range c.Run.Sources {
		add("source", src)
	}
	return s
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
