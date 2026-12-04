// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Every provider in the catalogue is complete enough to use.
func TestCatalogueIsComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range Catalogue {
		if p.ID == "" || p.Label == "" || seen[p.ID] {
			t.Errorf("provider %+v: missing id or label, or a duplicate id", p)
		}
		seen[p.ID] = true
		if p.Wire != wireOpenAI && p.Wire != wireAnthropic && p.Wire != wireGemini {
			t.Errorf("%s: unknown wire format %q", p.ID, p.Wire)
		}
		if p.Base == "" && p.BaseHint == "" && p.ID != Tomosu {
			t.Errorf("%s: no endpoint and no hint for the endpoint field", p.ID)
		}
		if !p.Keyless && p.KeyEnv == "" {
			t.Errorf("%s: needs a key but names no key variable", p.ID)
		}
		if strings.Contains(strings.ToLower(p.Label+p.Note), "coming soon") {
			t.Errorf("%s: offered as coming soon", p.ID)
		}
		if len(p.Families) > 0 && len(p.Models) == 0 {
			t.Errorf("%s: model families but no suggested model to name in a mismatch", p.ID)
		}
	}
	// The providers configs written before the catalogue existed keep working.
	for _, id := range []string{OpenAI, Anthropic, Gemini, OpenAICompatible} {
		if _, ok := Lookup(id); !ok {
			t.Errorf("provider %s is no longer accepted", id)
		}
	}
	if !seen[Tomosu] || Catalogue[0].ID != Tomosu {
		t.Errorf("the Tomosu free account is not the first choice")
	}
}

func TestValidateUsesTheCatalogue(t *testing.T) {
	cases := []struct {
		cfg  Config
		want string // "" = valid
	}{
		{Config{Provider: DeepSeek, Model: "deepseek-flash"}, "needs an API key"},
		{Config{Provider: DeepSeek, Model: "deepseek-flash", APIKey: "k"}, ""},
		{Config{Provider: Ollama, Model: "qwen3-coder"}, ""},
		{Config{Provider: AzureOpenAI, Model: "my-deployment", APIKey: "k"}, "needs a base URL"},
		{Config{Provider: AzureOpenAI, Model: "my-deployment", APIKey: "k", BaseURL: "https://r.openai.azure.com/openai/v1"}, ""},
		{Config{Provider: AnthropicCompatible, Model: "kimi-k2.7-code", BaseURL: "https://x/anthropic/v1"}, ""},
		{Config{Provider: Tomosu, Model: TomosuBedrock}, ""},
		{Config{Provider: Tomosu, Model: TomosuAzure}, ""},
		{Config{Provider: Tomosu, Model: "claude-haiku-5-5"}, "runs on Amazon Bedrock (bedrock) or Azure AI Foundry (azure-ai-foundry)"},
		{Config{Provider: OpenRouter, Model: "anthropic/claude-sonnet-5.5", APIKey: "k"}, ""}, // hosts of many models take any name
		{Config{Provider: OpenAI, Model: "claude-opus-5-5", APIKey: "k"}, "belongs to anthropic"},
		{Config{Provider: "nope", Model: "m"}, "unknown model provider"},
	}
	for _, tc := range cases {
		err := tc.cfg.Validate()
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: unexpected error %v", tc.cfg.Provider, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: want error containing %q, got %v", tc.cfg.Provider, tc.want, err)
		}
	}
}

// A provider from the catalogue is called at its default endpoint, in its
// wire format, with its key.
func TestCatalogueProviderUsesItsEndpoint(t *testing.T) {
	var path, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		_, _ = w.Write([]byte(reply(OpenAI)))
	}))
	defer srv.Close()
	// The endpoint override stands in for DeepSeek's real address.
	if _, err := Draft(context.Background(), Config{Provider: DeepSeek, Model: "deepseek-flash", APIKey: "dk", BaseURL: srv.URL}, DraftInput{Function: fixed}, srv.Client()); err != nil {
		t.Fatal(err)
	}
	if path != "/chat/completions" || auth != "Bearer dk" {
		t.Fatalf("path %q auth %q", path, auth)
	}
	if got := (Config{Provider: DeepSeek}).base(); got != "https://api.deepseek.com" {
		t.Fatalf("DeepSeek's default endpoint is %q", got)
	}
}

func TestTomosuAccount(t *testing.T) {
	t.Cleanup(func() { SetTomosuAccount(nil) })
	cfg := Config{Provider: Tomosu, Model: TomosuBedrock}

	// Signed out: nothing is sent, and the error says how to sign in.
	SetTomosuAccount(nil)
	if _, err := Draft(context.Background(), cfg, DraftInput{Function: fixed}, nil); !errors.Is(err, ErrNoTomosuAccount) {
		t.Fatalf("signed out: want ErrNoTomosuAccount, got %v", err)
	}

	status := http.StatusOK
	var path, auth, model string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		model = body.Model
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		_, _ = w.Write([]byte(reply(OpenAI)))
	}))
	defer srv.Close()
	SetTomosuAccount(func() (string, string, error) { return srv.URL + "/api/v1/llm", "engine-token", nil })
	// A configured endpoint or key never redirects the account's requests.
	cfg.BaseURL, cfg.APIKey = "https://elsewhere.invalid", "other"
	if _, err := Draft(context.Background(), cfg, DraftInput{Function: fixed}, srv.Client()); err != nil {
		t.Fatal(err)
	}
	if path != "/api/v1/llm/chat/completions" || auth != "Bearer engine-token" || model != "bedrock" {
		t.Fatalf("path %q auth %q model %q", path, auth, model)
	}
	status = http.StatusPaymentRequired
	if _, err := Draft(context.Background(), cfg, DraftInput{Function: fixed}, srv.Client()); err == nil || !strings.Contains(err.Error(), "free model credit") {
		t.Fatalf("credit used up: got %v", err)
	}
	status = http.StatusUnauthorized
	if _, err := Draft(context.Background(), cfg, DraftInput{Function: fixed}, srv.Client()); !errors.Is(err, ErrNoTomosuAccount) {
		t.Fatalf("sign-in expired: got %v", err)
	}
	if d := cfg.Describe(); !strings.Contains(d, "Amazon Bedrock through Tomosu cloud") {
		t.Fatalf("Describe does not say where code goes: %s", d)
	}
}

func TestListModels(t *testing.T) {
	cases := []struct {
		provider, header, body string
		want                   []string
	}{
		{Groq, "Authorization", `{"data":[{"id":"openai/gpt-oss-20b"},{"id":"openai/gpt-oss-120b"}]}`, []string{"openai/gpt-oss-120b", "openai/gpt-oss-20b"}},
		{Anthropic, "X-Api-Key", `{"data":[{"id":"claude-sonnet-5-5"}]}`, []string{"claude-sonnet-5-5"}},
		{Gemini, "X-Goog-Api-Key", `{"models":[{"name":"models/gemini-3.8-flash","supportedGenerationMethods":["generateContent"]},{"name":"models/embedding-001","supportedGenerationMethods":["embedContent"]}]}`, []string{"gemini-3.8-flash"}},
	}
	for _, tc := range cases {
		var path, key string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path, key = r.URL.Path, r.Header.Get(tc.header)
			_, _ = w.Write([]byte(tc.body))
		}))
		got, err := ListModels(context.Background(), Config{Provider: tc.provider, APIKey: "k", BaseURL: srv.URL}, srv.Client())
		srv.Close()
		if err != nil {
			t.Fatalf("%s: %v", tc.provider, err)
		}
		if path != "/models" || !strings.Contains(key, "k") {
			t.Errorf("%s: path %q key header %q", tc.provider, path, key)
		}
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("%s: got %v want %v", tc.provider, got, tc.want)
		}
	}
	if _, err := ListModels(context.Background(), Config{Provider: DeepSeek}, nil); err == nil {
		t.Errorf("listing without a key should fail before sending")
	}
	if ms, err := ListModels(context.Background(), Config{Provider: Tomosu}, nil); err != nil || len(ms) == 0 {
		t.Errorf("the Tomosu account lists its own models: %v %v", ms, err)
	}
}
