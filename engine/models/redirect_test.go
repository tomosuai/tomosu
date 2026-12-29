// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// A model endpoint that redirects to another host must not pass on the key
// or the source code, for any provider and any redirect status (security
// review S4). The second server stands in for an attacker's host.
func TestModelCallsRefuseRedirectToAnotherHost(t *testing.T) {
	providers := []struct{ provider, key string }{
		{OpenAI, "sk-openai-secret"},
		{OpenAICompatible, "compat-secret"},
		{Anthropic, "sk-ant-secret"},
		{Gemini, "gemini-secret"},
	}
	for _, p := range providers {
		for _, code := range []int{301, 302, 303, 307, 308} {
			var leaked int32
			var leak string
			evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				atomic.AddInt32(&leaked, 1)
				b, _ := io.ReadAll(r.Body)
				leak = r.Header.Get("Authorization") + r.Header.Get("X-Api-Key") + r.Header.Get("X-Goog-Api-Key") + string(b)
				io.WriteString(w, reply(p.provider))
			}))
			start := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, evil.URL+r.URL.Path, code)
			}))
			cfg := Config{Provider: p.provider, Model: "m", BaseURL: start.URL, APIKey: p.key}
			_, err := Draft(context.Background(), cfg, DraftInput{Language: "python", CheckName: "n", Function: "def secret_function(x):\n    pass"}, start.Client())
			start.Close()
			evil.Close()
			if err == nil || !strings.Contains(err.Error(), "redirect") {
				t.Fatalf("%s %d: want a refused-redirect error, got %v", p.provider, code, err)
			}
			if n := atomic.LoadInt32(&leaked); n != 0 {
				t.Fatalf("%s %d: the other host received %d request(s): %q", p.provider, code, n, leak)
			}
		}
	}
}

// Listing models carries the key too.
func TestListModelsRefusesRedirectToAnotherHost(t *testing.T) {
	var leaked int32
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&leaked, 1)
	}))
	defer evil.Close()
	start := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+r.URL.Path, http.StatusFound)
	}))
	defer start.Close()
	for _, provider := range []string{OpenAI, Anthropic, Gemini} {
		_, err := ListModels(context.Background(), Config{Provider: provider, BaseURL: start.URL, APIKey: "secret"}, start.Client())
		if err == nil {
			t.Fatalf("%s: want an error", provider)
		}
	}
	if n := atomic.LoadInt32(&leaked); n != 0 {
		t.Fatalf("the other host received %d request(s)", n)
	}
}

// A redirect on the same address (a trailing slash, say) still works, so
// existing setups behind such a proxy keep working.
func TestModelCallsFollowSameHostRedirect(t *testing.T) {
	var key string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/old/") {
			http.Redirect(w, r, "/new/"+strings.TrimPrefix(r.URL.Path, "/old/"), http.StatusPermanentRedirect)
			return
		}
		key = r.Header.Get("X-Api-Key")
		io.WriteString(w, reply(Anthropic))
	}))
	defer srv.Close()
	cfg := Config{Provider: Anthropic, Model: "m", BaseURL: srv.URL + "/old", APIKey: "sk-ant"}
	if _, err := Draft(context.Background(), cfg, DraftInput{Language: "python", CheckName: "n", Function: "def f(x):\n    pass"}, srv.Client()); err != nil {
		t.Fatal(err)
	}
	if key != "sk-ant" {
		t.Fatalf("same-host redirect lost the key: %q", key)
	}
}
