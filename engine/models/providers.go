// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudlink"
	"github.com/tomosuai/tomosu/engine/internal/safehttp"
)

// More provider names. Every provider speaks one of three wire formats
// (OpenAI chat completions, Anthropic messages, Gemini generateContent), so
// adding one is a row in Catalogue, not new code.
const (
	Tomosu              = "tomosu"
	AnthropicCompatible = "anthropic-compatible"
	DeepSeek            = "deepseek"
	Mistral             = "mistral"
	Groq                = "groq"
	XAI                 = "xai"
	OpenRouter          = "openrouter"
	Together            = "together"
	Fireworks           = "fireworks"
	Cerebras            = "cerebras"
	Moonshot            = "moonshot"
	Qwen                = "qwen"
	ZAI                 = "zai"
	AzureOpenAI         = "azure-openai"
	Bedrock             = "bedrock"
	Ollama              = "ollama"
	LMStudio            = "lmstudio"
)

// Where the Tomosu free account runs a request: the llm.model values of the
// tomosu provider. Tomosu cloud picks the model on that platform.
const (
	TomosuBedrock = "bedrock"
	TomosuAzure   = "azure-ai-foundry"
)

// Wire formats.
const (
	wireOpenAI    = "openai"
	wireAnthropic = "anthropic"
	wireGemini    = "gemini"
)

// ProviderInfo describes one provider the engine can send to.
type ProviderInfo struct {
	ID    string // the value of llm.provider
	Label string // what the Settings page shows
	Wire  string // openai, anthropic or gemini
	// Base is the default endpoint. Empty means the person gives one
	// (llm.base_url); BaseHint then shows its shape.
	Base     string
	BaseHint string
	// KeyEnv is the provider's usual key variable, read when no key is set.
	KeyEnv string
	// Keyless providers work without an API key: local servers, gateways
	// that authenticate another way, and the Tomosu account (which uses
	// the Tomosu cloud sign-in).
	Keyless bool
	// Models are suggestions, the first being the one filled in when the
	// provider is chosen. Any name the provider accepts works, and the
	// Settings page can load the provider's own list.
	Models []string
	// Note is one line for the Settings page: where code goes, what to
	// put in the endpoint field.
	Note string
	// Families are model-name prefixes that belong to this provider only
	// (a Claude model sent to OpenAI is refused before any request).
	Families []string
	// Fixed providers accept only the models listed, shown by their
	// ModelLabels (the Tomosu free account: the platform the request runs
	// on, not a model; Tomosu cloud picks the model within it).
	Fixed       bool
	ModelLabels map[string]string
}

// ModelLabel is how the Settings page names a model of this provider.
func (p ProviderInfo) ModelLabel(model string) string {
	if l := p.ModelLabels[model]; l != "" {
		return l
	}
	return model
}

// NeedsBase reports whether the person must give the endpoint.
func (p ProviderInfo) NeedsBase() bool { return p.Base == "" && p.ID != Tomosu }

// Catalogue lists every provider, in the order the Settings page shows
// them. Model names were checked against the providers' pages on
// 2026-11-22; providers rename models often, which is why the model field
// also takes any name and can load the provider's live list.
var Catalogue = []ProviderInfo{
	{ID: Tomosu, Label: "Tomosu free account", Wire: wireOpenAI, Keyless: true,
		Models: []string{TomosuBedrock, TomosuAzure}, Fixed: true,
		ModelLabels: map[string]string{TomosuBedrock: "Amazon Bedrock", TomosuAzure: "Azure AI Foundry"},
		Note:        "Free model credit for a limited time with your Tomosu cloud account: sign in on Profile, no API key. Requests go over an encrypted connection to Tomosu cloud, which runs them on Tomosu's own Amazon Bedrock or Azure AI Foundry account, whichever you choose below, and keeps nothing."},
	{ID: Anthropic, Label: "Anthropic (Claude)", Wire: wireAnthropic, Base: "https://api.anthropic.com/v1", KeyEnv: "ANTHROPIC_API_KEY",
		Models: []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"}, Families: []string{"claude"}},
	{ID: OpenAI, Label: "OpenAI", Wire: wireOpenAI, Base: "https://api.openai.com/v1", KeyEnv: "OPENAI_API_KEY",
		Models: []string{"gpt-5.6-sol", "gpt-5.2", "gpt-5.1"}, Families: []string{"gpt-", "chatgpt", "o1", "o3", "o4"}},
	{ID: Gemini, Label: "Google Gemini", Wire: wireGemini, Base: "https://generativelanguage.googleapis.com/v1beta", KeyEnv: "GEMINI_API_KEY",
		Models: []string{"gemini-3.8-flash", "gemini-3.5-flash-lite", "gemini-flash-latest"}, Families: []string{"gemini", "gemma"}},
	{ID: DeepSeek, Label: "DeepSeek", Wire: wireOpenAI, Base: "https://api.deepseek.com", KeyEnv: "DEEPSEEK_API_KEY",
		Models: []string{"deepseek-flash", "deepseek-v4-pro"}},
	{ID: Mistral, Label: "Mistral", Wire: wireOpenAI, Base: "https://api.mistral.ai/v1", KeyEnv: "MISTRAL_API_KEY",
		Models: []string{"mistral-medium-latest", "mistral-large-latest", "mistral-small-latest", "codestral-latest"}},
	{ID: Groq, Label: "Groq", Wire: wireOpenAI, Base: "https://api.groq.com/openai/v1", KeyEnv: "GROQ_API_KEY",
		Models: []string{"openai/gpt-oss-120b", "openai/gpt-oss-20b", "qwen/qwen3.6-27b"}},
	{ID: XAI, Label: "xAI (Grok)", Wire: wireOpenAI, Base: "https://api.x.ai/v1", KeyEnv: "XAI_API_KEY",
		Models: []string{"grok-4.7", "grok-4.6"}},
	{ID: Moonshot, Label: "Moonshot (Kimi)", Wire: wireOpenAI, Base: "https://api.moonshot.ai/v1", KeyEnv: "MOONSHOT_API_KEY",
		Models: []string{"kimi-k2.7-code", "kimi-k2.7-code-highspeed", "kimi-k3"}},
	{ID: Qwen, Label: "Alibaba Qwen (Model Studio)", Wire: wireOpenAI, Base: "https://dashscope-intl.aliyuncs.com/compatible-mode/v1", KeyEnv: "DASHSCOPE_API_KEY",
		Models: []string{"qwen3-coder-plus", "qwen3-coder-next", "qwen3.5-plus", "qwen-flash"},
		Note:   "Singapore endpoint by default; for Virginia use https://dashscope-us.aliyuncs.com/compatible-mode/v1."},
	{ID: ZAI, Label: "Z.ai (GLM)", Wire: wireOpenAI, Base: "https://api.z.ai/api/paas/v4", KeyEnv: "ZAI_API_KEY",
		Models: []string{"glm-5.2", "glm-5.1"}},
	{ID: OpenRouter, Label: "OpenRouter (many models, one key)", Wire: wireOpenAI, Base: "https://openrouter.ai/api/v1", KeyEnv: "OPENROUTER_API_KEY",
		Models: []string{"openrouter/auto", "openai/gpt-oss-120b", "moonshotai/kimi-k2.6"},
		Note:   "One key for models from many providers; use Load models to pick from all of them."},
	{ID: Together, Label: "Together AI", Wire: wireOpenAI, Base: "https://api.together.xyz/v1", KeyEnv: "TOGETHER_API_KEY",
		Models: []string{"openai/gpt-oss-120b"}},
	{ID: Fireworks, Label: "Fireworks AI", Wire: wireOpenAI, Base: "https://api.fireworks.ai/inference/v1", KeyEnv: "FIREWORKS_API_KEY",
		Models: []string{"accounts/fireworks/models/gpt-oss-120b"}},
	{ID: Cerebras, Label: "Cerebras", Wire: wireOpenAI, Base: "https://api.cerebras.ai/v1", KeyEnv: "CEREBRAS_API_KEY",
		Models: []string{"gpt-oss-120b"}},
	{ID: AzureOpenAI, Label: "Azure OpenAI / AI Foundry", Wire: wireOpenAI, BaseHint: "https://<resource>.openai.azure.com/openai/v1", KeyEnv: "AZURE_OPENAI_API_KEY",
		Models: []string{"gpt-5.2"},
		Note:   "Your own Azure account. Endpoint: your resource address ending in /openai/v1. Model: your deployment name."},
	{ID: Bedrock, Label: "Amazon Bedrock", Wire: wireOpenAI, Base: "https://bedrock-mantle.us-east-1.api.aws/v1", KeyEnv: "AWS_BEARER_TOKEN_BEDROCK",
		Models: []string{"openai.gpt-oss-120b", "openai.gpt-oss-20b"},
		Note:   "Your own AWS account and Bedrock API key. us-east-1 by default; change the region in the endpoint."},
	{ID: Ollama, Label: "Ollama (on your machine)", Wire: wireOpenAI, Base: "http://localhost:11434/v1", Keyless: true,
		Models: []string{"qwen3-coder", "gpt-oss:20b", "llama3.3"},
		Note:   "Runs on your own machine: nothing leaves it. From Docker, use http://host.docker.internal:11434/v1."},
	{ID: LMStudio, Label: "LM Studio (on your machine)", Wire: wireOpenAI, Base: "http://localhost:1234/v1", Keyless: true,
		Note: "Runs on your own machine: nothing leaves it. Use Load models to list what is loaded."},
	{ID: OpenAICompatible, Label: "Other OpenAI-compatible endpoint", Wire: wireOpenAI, BaseHint: "https://gateway.example.com/v1", Keyless: true,
		Note: "Any server that speaks OpenAI's chat completions: vLLM, LiteLLM, a company gateway, other cloud providers."},
	{ID: AnthropicCompatible, Label: "Other Anthropic-compatible endpoint", Wire: wireAnthropic, BaseHint: "https://api.example.com/anthropic/v1", Keyless: true,
		Note: "Any server that speaks Anthropic's messages API (several providers offer one besides their OpenAI one)."},
}

var (
	byID     map[string]ProviderInfo
	byIDOnce sync.Once
)

// Lookup returns a provider by its llm.provider value.
func Lookup(id string) (ProviderInfo, bool) {
	byIDOnce.Do(func() {
		byID = map[string]ProviderInfo{}
		for _, p := range Catalogue {
			byID[p.ID] = p
		}
	})
	p, ok := byID[strings.ToLower(strings.TrimSpace(id))]
	return p, ok
}

// ProviderIDs are every llm.provider value, in Catalogue order.
func ProviderIDs() []string {
	out := make([]string, 0, len(Catalogue))
	for _, p := range Catalogue {
		out = append(out, p.ID)
	}
	return out
}

// NeedsKey reports whether a provider needs an API key to work. Unknown
// providers do (they fail validation anyway).
func NeedsKey(provider string) bool {
	p, ok := Lookup(provider)
	return !ok || !p.Keyless
}

// Suggested are the models offered for each provider (from Catalogue).
var Suggested = func() map[string][]string {
	out := map[string][]string{}
	for _, p := range Catalogue {
		out[p.ID] = p.Models
	}
	return out
}()

// TomosuAccount, when set, gives the Tomosu cloud model endpoint and the
// signed-in engine token. The engine's command sets it from the cloud
// sign-in; without it (or signed out) the Tomosu provider reports how to
// sign in instead of sending anything.
var (
	tomosuMu      sync.RWMutex
	tomosuAccount func() (base, token string, err error)
)

// SetTomosuAccount registers where the Tomosu free account's models are
// and the token to use.
func SetTomosuAccount(f func() (base, token string, err error)) {
	tomosuMu.Lock()
	tomosuAccount = f
	tomosuMu.Unlock()
}

// tomosuInstallID, when set, gives the id the Tomosu cloud requests carry
// in the X-Install-Id header (the install_id of the learning signals).
var tomosuInstallID func() string

// SetTomosuInstallID registers where the install id for Tomosu cloud
// requests comes from.
func SetTomosuInstallID(f func() string) {
	tomosuMu.Lock()
	tomosuInstallID = f
	tomosuMu.Unlock()
}

// tomosuTransport, when set, gives the transport for Tomosu cloud requests:
// the cloud link's proxy (cloud.proxy) and certificate authorities
// (cloud.ca_file).
var tomosuTransport func() (http.RoundTripper, error)

// SetTomosuTransport registers the transport Tomosu cloud requests use when
// the caller gives none.
func SetTomosuTransport(f func() (http.RoundTripper, error)) {
	tomosuMu.Lock()
	tomosuTransport = f
	tomosuMu.Unlock()
}

// tomosuHTTP is client with every round trip to the Tomosu cloud endpoint
// (base) marked with the install id and counted for the link's health under
// channel (package cloudlink). Requests to any other host pass untouched.
// When the caller gives no transport, the cloud link's is used (cloud.proxy,
// cloud.ca_file); if it cannot be built (an unreadable cloud.ca_file, say),
// the error is returned and nothing is sent, never a direct connection that
// skips the configured proxy.
func tomosuHTTP(client *http.Client, base, channel string) (*http.Client, error) {
	if client == nil {
		client = &http.Client{}
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return client, nil
	}
	tomosuMu.RLock()
	f, tf := tomosuInstallID, tomosuTransport
	tomosuMu.RUnlock()
	id := ""
	if f != nil {
		id = strings.TrimSpace(f())
	}
	rt := client.Transport
	if rt == nil && tf != nil {
		t, err := tf()
		if err != nil {
			return nil, fmt.Errorf("the connection to %s cannot be set up, so nothing is sent (cloud.proxy, cloud.ca_file): %w", u.Host, err)
		}
		rt = t
	}
	c := *client
	c.Transport = &cloudlink.Transport{Base: rt, Channel: channel, Host: u.Host, InstallID: id}
	return &c, nil
}

// ErrNoTomosuAccount says the Tomosu provider needs a cloud sign-in.
var ErrNoTomosuAccount = errors.New("the Tomosu free account needs a Tomosu cloud sign-in: sign up or sign in on the Profile page, or choose another provider")

// TomosuReady reports whether the Tomosu free account can be used now
// (nil), or why not.
func TomosuReady() error {
	_, _, err := tomosuEndpoint()
	return err
}

func tomosuEndpoint() (base, token string, err error) {
	tomosuMu.RLock()
	f := tomosuAccount
	tomosuMu.RUnlock()
	if f == nil {
		return "", "", ErrNoTomosuAccount
	}
	base, token, err = f()
	if err != nil {
		return "", "", err
	}
	if base == "" || token == "" {
		return "", "", ErrNoTomosuAccount
	}
	return base, token, nil
}

// ListModels asks the provider which models this key can use (its
// /models list), so the Settings page is never stuck with an outdated
// list. Only the key goes out; no code. The answer is sorted.
func ListModels(ctx context.Context, cfg Config, client *http.Client) ([]string, error) {
	p, ok := Lookup(cfg.Provider)
	if !ok {
		return nil, fmt.Errorf("unknown model provider %q", cfg.Provider)
	}
	if p.ID == Tomosu {
		return p.Models, nil
	}
	base := cfg.base()
	if base == "" {
		return nil, fmt.Errorf("model provider %s needs an endpoint (llm.base_url)", p.ID)
	}
	if cfg.APIKey == "" && !p.Keyless {
		return nil, fmt.Errorf("model provider %s needs an API key to list its models", p.ID)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if client == nil {
		client = &http.Client{}
	}
	url := base + "/models"
	headers := map[string]string{}
	switch p.Wire {
	case wireAnthropic:
		headers["x-api-key"], headers["anthropic-version"] = cfg.APIKey, "2023-06-01"
		url += "?limit=1000"
	case wireGemini:
		headers["x-goog-api-key"] = cfg.APIKey
		url += "?pageSize=1000"
	default:
		if cfg.APIKey != "" {
			headers["Authorization"] = "Bearer " + cfg.APIKey
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := safehttp.SameHost(client).Do(req) // the headers carry the key
	if err != nil {
		return nil, fmt.Errorf("model provider: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("model provider answered %s", resp.Status)
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			Name    string   `json:"name"`
			Methods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("model provider sent an unreadable model list: %w", err)
	}
	seen := map[string]bool{}
	var names []string
	add := func(n string) {
		if n = strings.TrimSpace(n); n != "" && !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	for _, d := range out.Data {
		add(d.ID)
	}
	for _, m := range out.Models {
		if len(m.Methods) > 0 && !contains(m.Methods, "generateContent") {
			continue
		}
		add(strings.TrimPrefix(m.Name, "models/"))
	}
	sort.Strings(names)
	return names, nil
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
