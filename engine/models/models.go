// Package models drafts fixes with the customer's own model provider
// (CLAUDE.md §6.4b). It is off unless a provider is configured, it sends only
// what DraftInput holds (the enclosing function, the file's imports and the
// check's name, risk and written guidance, with likely secrets redacted), and
// it never sees a check's detection logic: DraftInput has no field for it.
//
// Providers: OpenAI, Anthropic, Google Gemini, and any OpenAI-compatible
// endpoint (self-hosted models and gateways inside the customer's network).
// The call goes from the engine straight to the configured endpoint; nothing
// passes through tomosu.
package models

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// Provider names.
const (
	OpenAI           = "openai"
	OpenAICompatible = "openai-compatible"
	Anthropic        = "anthropic"
	Gemini           = "gemini"
)

// Default endpoints of the public provider APIs; BaseURL overrides them
// (a regional endpoint, a gateway, a private network endpoint).
var defaultBase = map[string]string{
	OpenAI:    "https://api.openai.com/v1",
	Anthropic: "https://api.anthropic.com/v1",
	Gemini:    "https://generativelanguage.googleapis.com/v1beta",
}

// keyEnv is the provider's conventional key variable, read when the
// product's own variable is unset.
var keyEnv = map[string]string{
	OpenAI:    "OPENAI_API_KEY",
	Anthropic: "ANTHROPIC_API_KEY",
	Gemini:    "GEMINI_API_KEY",
}

// KeyEnv returns the name of the provider's conventional API key variable
// (for example OPENAI_API_KEY), or "" when the provider has none.
func KeyEnv(provider string) string { return keyEnv[strings.ToLower(strings.TrimSpace(provider))] }

// ErrOff is returned when no provider is configured: nothing is sent.
var ErrOff = errors.New("AI-drafted fixes are off: no model provider is configured")

// Config selects the customer's provider. The key is never stored in
// findings, logs or signals.
type Config struct {
	Provider string
	Model    string
	BaseURL  string
	APIKey   string
	Timeout  time.Duration
	// MaxOutputTokens is how much room to ask a provider that wants an
	// explicit limit (Anthropic) to leave for the reply. Zero means a default.
	// A batch sets it from the size of what it sends.
	MaxOutputTokens int
}

// FromEnv reads the configuration from <PREFIX>MODELS_PROVIDER,
// <PREFIX>MODELS_MODEL, <PREFIX>MODELS_BASE_URL and <PREFIX>MODELS_API_KEY
// (or the provider's usual key variable). An empty provider means off.
func FromEnv() Config {
	c := Config{
		Provider: strings.ToLower(strings.TrimSpace(os.Getenv(brand.Env("MODELS_PROVIDER")))),
		Model:    strings.TrimSpace(os.Getenv(brand.Env("MODELS_MODEL"))),
		BaseURL:  strings.TrimSpace(os.Getenv(brand.Env("MODELS_BASE_URL"))),
		APIKey:   os.Getenv(brand.Env("MODELS_API_KEY")),
	}
	if c.APIKey == "" && keyEnv[c.Provider] != "" {
		c.APIKey = os.Getenv(keyEnv[c.Provider])
	}
	return c
}

// Enabled reports whether a provider is configured.
func (c Config) Enabled() bool { return c.Provider != "" }

// Validate reports a configuration that cannot work.
func (c Config) Validate() error {
	if !c.Enabled() {
		return ErrOff
	}
	switch c.Provider {
	case OpenAI, Anthropic, Gemini:
		if c.APIKey == "" {
			return fmt.Errorf("model provider %s needs an API key (%s or %s)", c.Provider, brand.Env("MODELS_API_KEY"), keyEnv[c.Provider])
		}
	case OpenAICompatible:
		if c.BaseURL == "" {
			return fmt.Errorf("model provider %s needs a base URL (%s)", c.Provider, brand.Env("MODELS_BASE_URL"))
		}
	default:
		return fmt.Errorf("unknown model provider %q (want %s, %s, %s or %s)", c.Provider, OpenAI, Anthropic, Gemini, OpenAICompatible)
	}
	if c.Model == "" {
		return fmt.Errorf("model provider %s needs a model name (%s)", c.Provider, brand.Env("MODELS_MODEL"))
	}
	if msg := ModelMismatch(c.Provider, c.Model); msg != "" {
		return errors.New(msg)
	}
	return nil
}

// Suggested are model names offered for each provider, the first being the
// one filled in when the provider is chosen. They are suggestions: any name
// the provider accepts works. Checked against the providers' model pages
// on 2026-11-14; update them as providers release models.
var Suggested = map[string][]string{
	Anthropic: {"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"},
	OpenAI:    {"gpt-5.6-sol", "gpt-5.2", "gpt-5.1"},
	Gemini:    {"gemini-3.8-flash", "gemini-3.5-flash-lite", "gemini-flash-latest"},
}

// families are the model name prefixes that belong to one provider only.
var families = map[string][]string{
	Anthropic: {"claude"},
	OpenAI:    {"gpt-", "chatgpt", "o1", "o3", "o4"},
	Gemini:    {"gemini", "gemma"},
}

// ModelMismatch explains a model name that clearly belongs to another
// provider (a Claude model with OpenAI, say), or returns "". Names it does
// not recognise pass, and an OpenAI-compatible endpoint can serve anything.
func ModelMismatch(provider, model string) string {
	provider, m := strings.ToLower(strings.TrimSpace(provider)), strings.ToLower(strings.TrimSpace(model))
	if m == "" || provider == OpenAICompatible || families[provider] == nil {
		return ""
	}
	for other, prefixes := range families {
		if other == provider {
			continue
		}
		for _, p := range prefixes {
			if strings.HasPrefix(m, p) {
				return fmt.Sprintf("model %q belongs to %s, but the provider is %s: choose a %s model (for example %s)", model, other, provider, provider, Suggested[provider][0])
			}
		}
	}
	return ""
}

// Describe says where code would be sent, for `doctor`-style output. It
// never includes the key.
func (c Config) Describe() string {
	if !c.Enabled() {
		return "off (no model provider configured; nothing is sent)"
	}
	return fmt.Sprintf("on: %s, model %s, at %s", c.Provider, c.Model, c.base())
}

// Name is the provider and model, for summaries ("openai gpt-x").
func (c Config) Name() string { return strings.TrimSpace(c.Provider + " " + c.Model) }

func (c Config) base() string {
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return defaultBase[c.Provider]
}

// DraftInput is everything a draft request may carry. It deliberately has
// no field for a check's condition, parameters, weight or runtime evidence.
type DraftInput struct {
	Language string
	// Category names the reliability category the finding belongs to (for
	// example "21 Error-Handling Semantics"), with what it prevents. Both are
	// public category text from the rules matrix, never detection logic.
	Category     string
	CategoryNote string
	CheckName    string
	Risk         string
	Guidance     string
	BehaviorNote string
	Imports      string // the file's import lines
	Function     string // the enclosing function, verbatim
}

// Prompt builds the instruction and the user message, redacting likely
// secrets from the code first.
func Prompt(in DraftInput) (system, user string) { return promptWith(in, &Redactor{}) }

// draftRules are the constraints on a drafted fix, shared by the one-function
// and the batch prompt.
const draftRules = "Keep the name, parameters, return type and decorators of the function exactly as they are. Change as little as possible, add no new dependencies, " +
	"and do not change behavior beyond what the fix needs. Return every line you do not need to change exactly as it was given, including blank lines, comments and spacing. " +
	"Use only names that are already imported or defined; do not use tricks such as __import__ or eval to reach a name that is not available. " +
	"If a clean fix is not possible with the names available, or would change behavior, return the function unchanged. " +
	"Values written like <redacted:1> stand for hidden secrets: copy them exactly as they are."

// promptWith builds the draft prompt, hiding credential-looking literals
// with r so the caller can restore them in the answer.
func promptWith(in DraftInput, r *Redactor) (system, user string) {
	system = "You fix one reliability problem in one function. Reply with the complete corrected function in a single fenced code block and nothing else. " + draftRules
	var b strings.Builder
	fmt.Fprintf(&b, "Language: %s\n", in.Language)
	if in.Category != "" {
		if in.CategoryNote != "" {
			fmt.Fprintf(&b, "Category: %s: %s\n", in.Category, in.CategoryNote)
		} else {
			fmt.Fprintf(&b, "Category: %s\n", in.Category)
		}
	}
	fmt.Fprintf(&b, "Problem: %s\n", in.CheckName)
	if in.Risk != "" {
		fmt.Fprintf(&b, "Why it matters: %s\n", in.Risk)
	}
	if in.Guidance != "" {
		fmt.Fprintf(&b, "How to fix it: %s\n", in.Guidance)
	}
	if in.BehaviorNote != "" {
		fmt.Fprintf(&b, "Expected behavior change: %s\n", in.BehaviorNote)
	}
	if strings.TrimSpace(in.Imports) != "" {
		fmt.Fprintf(&b, "\nThe file's imports:\n```\n%s\n```\n", r.Redact(in.Imports))
	}
	fmt.Fprintf(&b, "\nThe function to fix:\n```\n%s\n```\n", r.Redact(in.Function))
	return withOverride("draft", system), b.String()
}

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\b(sk|pk|rk)-[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{30,}\b`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`),
	regexp.MustCompile(`[a-z][a-z0-9+.-]*://[^\s:/@"']+:[^\s@/"']+@`),
}

// assignment of a literal to a secret-looking name: password = "..."
var secretAssign = regexp.MustCompile(`(?i)((?:password|passwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credentials?)\w*["']?\s*[:=]\s*)(["'\x60])([^"'\x60\n]{4,})(["'\x60])`)

// placeholder matches the numbered stand-in a Redactor writes.
var placeholder = regexp.MustCompile(`<redacted:(\d+)>`)

// Redactor hides literals that look like credentials behind numbered
// placeholders (<redacted:1>, <redacted:2>, ...) before code is sent to a
// model, and can put the originals back into what the model sends back. A
// model that copies a placeholder into its answer therefore cannot replace a
// real value with a placeholder in the customer's file: Restore returns the
// original, and HasPlaceholder catches anything it could not restore. A
// Redactor remembers the values only in memory, for one request.
type Redactor struct{ originals []string }

func (r *Redactor) token(orig string) string {
	r.originals = append(r.originals, orig)
	return fmt.Sprintf("<redacted:%d>", len(r.originals))
}

// Redact replaces credential-looking literals in code with placeholders.
func (r *Redactor) Redact(code string) string {
	for _, re := range secretPatterns {
		code = re.ReplaceAllStringFunc(code, r.token)
	}
	return secretAssign.ReplaceAllStringFunc(code, func(m string) string {
		g := secretAssign.FindStringSubmatch(m)
		if placeholder.MatchString(g[3]) {
			return m // already hidden by a stricter pattern
		}
		return g[1] + g[2] + r.token(g[3]) + g[4]
	})
}

// Restore puts the original value back wherever one of this Redactor's
// placeholders appears in code.
func (r *Redactor) Restore(code string) string {
	return placeholder.ReplaceAllStringFunc(code, func(m string) string {
		var n int
		fmt.Sscanf(m, "<redacted:%d>", &n)
		if n < 1 || n > len(r.originals) {
			return m // not ours: leave it, so HasPlaceholder reports it
		}
		return r.originals[n-1]
	})
}

// HasPlaceholder reports whether code still contains a redaction placeholder,
// which means a hidden value would end up in the file instead of the real one.
func HasPlaceholder(code string) bool { return strings.Contains(code, "<redacted") }

// Redact replaces literals that look like credentials with numbered
// placeholders. Use a Redactor when the originals must be restored later.
func Redact(code string) string { return (&Redactor{}).Redact(code) }

var fence = regexp.MustCompile("(?s)```[A-Za-z0-9_+-]*[ \t]*\n(.*?)\n?```")

// ExtractCode returns the first fenced code block of a reply.
func ExtractCode(reply string) (string, error) {
	m := fence.FindStringSubmatch(reply)
	if m == nil {
		return "", errors.New("the model's reply has no code block")
	}
	return m[1], nil
}

// Draft asks the configured provider for a corrected function and returns
// the code from its reply. It is time-boxed by cfg.Timeout (default 60s).
func Draft(ctx context.Context, cfg Config, in DraftInput, client *http.Client) (string, error) {
	var wire string
	if ok, err := viaRunner(ctx, "draft", cfg, in, &wire); ok {
		if err != nil {
			return "", err
		}
		return wire, nil
	}
	r := &Redactor{}
	system, user := promptWith(in, r)
	reply, err := complete(ctx, cfg, client, system, user)
	if err != nil {
		return "", err
	}
	code, err := ExtractCode(reply)
	if err != nil {
		return "", err
	}
	// The model saw placeholders where the code held secrets. Put the real
	// values back, and refuse an answer that still has a placeholder: writing
	// it would replace a real value in the customer's file.
	code = r.Restore(code)
	if HasPlaceholder(code) {
		return "", errors.New("the model's answer contains a placeholder for a hidden value, so it was discarded")
	}
	return code, nil
}

// complete sends one system and user message to the configured provider and
// returns the text of its answer. It validates the configuration and applies
// the timeout, so every caller is bounded the same way. It is the only place
// a request leaves the engine.
func complete(ctx context.Context, cfg Config, client *http.Client, system, user string) (string, error) {
	if err := cfg.Validate(); err != nil {
		return "", err
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if client == nil {
		client = &http.Client{}
	}
	switch cfg.Provider {
	case OpenAI, OpenAICompatible:
		return callOpenAI(ctx, client, cfg, system, user)
	case Anthropic:
		return callAnthropic(ctx, client, cfg, system, user)
	case Gemini:
		return callGemini(ctx, client, cfg, system, user)
	}
	return "", fmt.Errorf("unknown model provider %q", cfg.Provider)
}

func post(ctx context.Context, client *http.Client, url string, headers map[string]string, body any, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errors.New("the model provider did not answer in time")
		}
		return fmt.Errorf("model provider: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("model provider answered %s", resp.Status)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("model provider sent an unreadable reply: %w", err)
	}
	return nil
}

func callOpenAI(ctx context.Context, client *http.Client, cfg Config, system, user string) (string, error) {
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	headers := map[string]string{}
	if cfg.APIKey != "" {
		headers["Authorization"] = "Bearer " + cfg.APIKey
	}
	body := map[string]any{"model": cfg.Model, "messages": []map[string]string{
		{"role": "system", "content": system}, {"role": "user", "content": user}}}
	if err := post(ctx, client, cfg.base()+"/chat/completions", headers, body, &out); err != nil {
		return "", err
	}
	if len(out.Choices) == 0 {
		return "", errors.New("the model returned no answer")
	}
	return out.Choices[0].Message.Content, nil
}

func callAnthropic(ctx context.Context, client *http.Client, cfg Config, system, user string) (string, error) {
	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	headers := map[string]string{"x-api-key": cfg.APIKey, "anthropic-version": "2023-06-01"}
	maxTokens := cfg.MaxOutputTokens
	if maxTokens <= 0 {
		maxTokens = minOutputTokens
	}
	body := map[string]any{"model": cfg.Model, "max_tokens": maxTokens, "system": system,
		"messages": []map[string]string{{"role": "user", "content": user}}}
	if err := post(ctx, client, cfg.base()+"/messages", headers, body, &out); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, c := range out.Content {
		if c.Type == "text" {
			b.WriteString(c.Text)
		}
	}
	if b.Len() == 0 {
		return "", errors.New("the model returned no answer")
	}
	return b.String(), nil
}

func callGemini(ctx context.Context, client *http.Client, cfg Config, system, user string) (string, error) {
	var out struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	headers := map[string]string{"x-goog-api-key": cfg.APIKey}
	body := map[string]any{
		"systemInstruction": map[string]any{"parts": []map[string]string{{"text": system}}},
		"contents":          []map[string]any{{"role": "user", "parts": []map[string]string{{"text": user}}}},
	}
	if err := post(ctx, client, cfg.base()+"/models/"+cfg.Model+":generateContent", headers, body, &out); err != nil {
		return "", err
	}
	if len(out.Candidates) == 0 {
		return "", errors.New("the model returned no answer")
	}
	var b strings.Builder
	for _, p := range out.Candidates[0].Content.Parts {
		b.WriteString(p.Text)
	}
	return b.String(), nil
}

// SummarizeContribution writes the short summary a batch contribution opens
// with, for the maintainers who review it. It is given only the batch's
// index (rule names, kinds, test results), never code.
func SummarizeContribution(ctx context.Context, cfg Config, index string) (string, error) {
	system := "You write the opening summary of a pull request that contributes reliability rules to an open-source rules repository. " +
		"In 3 to 5 plain sentences, say what the batch adds or corrects, which rules pass their examples and which need work, and what a maintainer should look at first. No headings, no lists, no marketing."
	reply, err := complete(ctx, cfg, nil, system, index)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(reply), nil
}

// ContribItem is one item of an Auto Contribute plan, as the agent sees
// it: a number, a title and a kind. No code is sent.
type ContribItem struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
	Kind  string `json:"kind"`
}

// GroupDuplicates asks the model which items propose the same rule or
// pattern under different names. It returns groups of item numbers; items
// that duplicate nothing are left out.
func GroupDuplicates(ctx context.Context, cfg Config, items []ContribItem) ([][]int, error) {
	system := "You help a maintainer of an open-source repository of reliability rules. " +
		"Given a numbered list of proposed rules, group the ones that describe the same failure pattern, so they can be merged into one rule. " +
		"Group only clear duplicates: the same mistake in code, the same risk. Different mistakes in the same category are not duplicates. " +
		`Answer with JSON only: {"groups": [[1, 4], [2, 5, 7]]}. Leave out items that duplicate nothing. An empty list is fine.`
	in, _ := json.Marshal(items)
	reply, err := complete(ctx, cfg, nil, system, string(in))
	if err != nil {
		return nil, err
	}
	start, end := strings.Index(reply, "{"), strings.LastIndex(reply, "}")
	if start < 0 || end <= start {
		return nil, errors.New("the model's answer was not JSON")
	}
	var out struct {
		Groups [][]int `json:"groups"`
	}
	if err := json.Unmarshal([]byte(reply[start:end+1]), &out); err != nil {
		return nil, err
	}
	return out.Groups, nil
}
