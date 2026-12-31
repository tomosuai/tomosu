// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const fixed = "def f(x):\n    return x\n"

func reply(provider string) string {
	code := "```python\n" + fixed + "```"
	switch provider {
	case Anthropic:
		b, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": code}}})
		return string(b)
	case Gemini:
		b, _ := json.Marshal(map[string]any{"candidates": []map[string]any{{"content": map[string]any{"parts": []map[string]string{{"text": code}}}}}})
		return string(b)
	}
	b, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": code}}}})
	return string(b)
}

func TestOffSendsNothing(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { atomic.AddInt32(&hits, 1) }))
	defer srv.Close()
	_, err := Draft(context.Background(), Config{BaseURL: srv.URL, Model: "m"}, DraftInput{Function: "def f(): pass"}, srv.Client())
	if !errors.Is(err, ErrOff) {
		t.Fatalf("want ErrOff, got %v", err)
	}
	if hits != 0 {
		t.Fatalf("a request was sent while drafts are off")
	}
}

func TestProvidersRequestShape(t *testing.T) {
	cases := []struct {
		provider, key, path, header string
	}{
		{OpenAI, "k1", "/chat/completions", "Authorization"},
		{OpenAICompatible, "", "/chat/completions", ""},
		{Anthropic, "k2", "/messages", "X-Api-Key"},
		{Gemini, "k3", "/models/m:generateContent", "X-Goog-Api-Key"},
	}
	for _, tc := range cases {
		var gotPath, gotHeader, gotBody string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			if tc.header != "" {
				gotHeader = r.Header.Get(tc.header)
			}
			b, _ := io.ReadAll(r.Body)
			gotBody = string(b)
			io.WriteString(w, reply(tc.provider))
		}))
		cfg := Config{Provider: tc.provider, Model: "m", BaseURL: srv.URL, APIKey: tc.key}
		code, err := Draft(context.Background(), cfg, DraftInput{Language: "python", CheckName: "n", Function: "def f(x):\n    pass"}, srv.Client())
		srv.Close()
		if err != nil {
			t.Fatalf("%s: %v", tc.provider, err)
		}
		if code != strings.TrimRight(fixed, "\n") {
			t.Fatalf("%s: code = %q", tc.provider, code)
		}
		if gotPath != tc.path {
			t.Fatalf("%s: path = %q", tc.provider, gotPath)
		}
		if tc.header != "" && !strings.Contains(gotHeader, tc.key) {
			t.Fatalf("%s: key header %s = %q", tc.provider, tc.header, gotHeader)
		}
		if strings.Contains(gotBody, tc.key) && tc.key != "" {
			t.Fatalf("%s: the key leaked into the request body", tc.provider)
		}
		if !strings.Contains(gotBody, "def f(x)") {
			t.Fatalf("%s: the function was not sent", tc.provider)
		}
	}
}

func TestSlowProviderIsTimeBoxed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
	}))
	defer srv.Close()
	start := time.Now()
	_, err := Draft(context.Background(), Config{Provider: OpenAICompatible, Model: "m", BaseURL: srv.URL, Timeout: 100 * time.Millisecond}, DraftInput{Function: "x"}, srv.Client())
	if err == nil || time.Since(start) > time.Second {
		t.Fatalf("want a quick timeout error, got %v after %s", err, time.Since(start))
	}
}

func TestFailingProvider(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer srv.Close()
	if _, err := Draft(context.Background(), Config{Provider: OpenAICompatible, Model: "m", BaseURL: srv.URL}, DraftInput{Function: "x"}, srv.Client()); err == nil {
		t.Fatal("want an error from a failing provider")
	}
}

func TestValidate(t *testing.T) {
	bad := []Config{
		{Provider: OpenAI, Model: "m"},               // no key
		{Provider: OpenAICompatible, Model: "m"},     // no base URL
		{Provider: Anthropic, APIKey: "k"},           // no model
		{Provider: "other", Model: "m", APIKey: "k"}, // unknown
	}
	for i, c := range bad {
		if c.Validate() == nil {
			t.Errorf("bad[%d] accepted", i)
		}
	}
	if (Config{}).Validate() != ErrOff {
		t.Error("empty config must be off")
	}
	if d := (Config{Provider: OpenAI, Model: "m", APIKey: "secret-key"}).Describe(); strings.Contains(d, "secret-key") {
		t.Errorf("Describe leaks the key: %s", d)
	}
}

func TestRedact(t *testing.T) {
	in := `API_KEY = "sk-abcdefghijklmnopqrstuvwx"
password = "hunter2hunter2"
db = "postgres://admin:s3cr3t@db.internal/shop"
aws = "AKIAABCDEFGHIJKLMNOP"
token: 'ghp_abcdefghijklmnopqrstuvwxyz0123'
x = compute(1)`
	out := Redact(in)
	for _, s := range []string{"sk-abcdefghijklmnopqrstuvwx", "hunter2hunter2", "s3cr3t", "AKIAABCDEFGHIJKLMNOP", "ghp_abcdefghijklmnopqrstuvwxyz0123"} {
		if strings.Contains(out, s) {
			t.Errorf("secret %q survived redaction:\n%s", s, out)
		}
	}
	if !strings.Contains(out, "x = compute(1)") {
		t.Error("ordinary code was changed")
	}
}

func TestPromptCarriesOnlyTheInput(t *testing.T) {
	sys, user := Prompt(DraftInput{Language: "go", CheckName: "Name", Risk: "Risk", Guidance: "Guide", Imports: "import \"net/http\"", Function: "func f() {}"})
	for _, want := range []string{"Name", "Risk", "Guide", "net/http", "func f() {}"} {
		if !strings.Contains(user, want) {
			t.Errorf("prompt misses %q", want)
		}
	}
	if !strings.Contains(sys, "signature") && !strings.Contains(sys, "parameters") {
		t.Error("system prompt must ask to keep the signature")
	}
}

func TestExtractCode(t *testing.T) {
	if _, err := ExtractCode("no code here"); err == nil {
		t.Fatal("want an error without a code block")
	}
	c, err := ExtractCode("Here:\n```go\nfunc f() {}\n```\nDone")
	if err != nil || c != "func f() {}" {
		t.Fatalf("got %q, %v", c, err)
	}
}

func TestRedactorRestoresTheOriginalsAndCatchesLeftovers(t *testing.T) {
	r := &Redactor{}
	in := "params = {\n    \"api_key\": \"my-real-serp-key-123\",\n    \"engine\": \"maps\",\n}\ntoken = 'ghp_abcdefghijklmnopqrstuvwxyz0123'\n"
	hidden := r.Redact(in)
	if strings.Contains(hidden, "my-real-serp-key-123") || strings.Contains(hidden, "ghp_abc") {
		t.Fatalf("a secret reached the prompt text:\n%s", hidden)
	}
	if !strings.Contains(hidden, "<redacted:1>") || !strings.Contains(hidden, "<redacted:2>") {
		t.Fatalf("want numbered placeholders:\n%s", hidden)
	}
	// A model that copies the code back gives the originals back.
	if got := r.Restore(hidden); got != in {
		t.Fatalf("restore changed the code:\n%s\nwant\n%s", got, in)
	}
	// A placeholder that is not ours is left alone and reported.
	if got := r.Restore("x = '<redacted:9>'"); !HasPlaceholder(got) {
		t.Fatalf("an unknown placeholder must be reported, got %q", got)
	}
	if HasPlaceholder(in) {
		t.Fatal("ordinary code has no placeholder")
	}
}

func TestDraftNeverLetsAPlaceholderReachTheFile(t *testing.T) {
	in := DraftInput{Language: "python", CheckName: "n", Function: "def f():\n    api_key = \"my-real-serp-key-123\"\n    return api_key\n"}
	for name, c := range map[string]struct {
		reply, want string
		fail        bool
	}{
		"echoes the placeholder":  {"```python\ndef f():\n    api_key = \"<redacted:1>\"\n    return api_key\n```", "my-real-serp-key-123", false},
		"drops the placeholder":   {"```python\ndef f():\n    api_key = \"<redacted>\"\n    return api_key\n```", "", true},
		"invents a placeholder":   {"```python\ndef f():\n    api_key = \"<redacted:7>\"\n    return api_key\n```", "", true},
		"leaves the secret alone": {"```python\ndef f():\n    return 1\n```", "return 1", false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			if strings.Contains(string(b), "my-real-serp-key-123") {
				t.Errorf("%s: the secret was sent to the model", name)
			}
			reply, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": c.reply}}}})
			w.Write(reply)
		}))
		code, err := Draft(context.Background(), Config{Provider: OpenAICompatible, Model: "m", BaseURL: srv.URL}, in, nil)
		srv.Close()
		if c.fail != (err != nil) {
			t.Errorf("%s: err=%v, want failure=%v", name, err, c.fail)
			continue
		}
		if !c.fail && !strings.Contains(code, c.want) {
			t.Errorf("%s: got %q, want it to contain %q", name, code, c.want)
		}
		if !c.fail && HasPlaceholder(code) {
			t.Errorf("%s: a placeholder survived: %q", name, code)
		}
	}
}

func TestModelMismatch(t *testing.T) {
	for _, c := range []struct {
		provider, model string
		bad             bool
	}{
		{"anthropic", "claude-opus-5-5", false},
		{"openai", "claude-opus-5-5", true},
		{"gemini", "gpt-5.6-sol", true},
		{"anthropic", "gemini-3.8-flash", true},
		{"openai", "gpt-5.6-sol", false},
		{"openai", "my-fine-tune", false},
		{"openai-compatible", "claude-opus-5-5", false},
	} {
		if got := ModelMismatch(c.provider, c.model) != ""; got != c.bad {
			t.Errorf("%s/%s: mismatch %v, want %v", c.provider, c.model, got, c.bad)
		}
	}
	for p, ms := range Suggested {
		for _, m := range ms {
			if msg := ModelMismatch(p, m); msg != "" {
				t.Errorf("a suggestion must fit its own provider: %s", msg)
			}
		}
	}
}

// GitHub's token formats as of 2026: installation tokens in the stateless
// ghs_<app id>_<JWT> form (dots, dashes and underscores), and fine-grained
// personal access tokens. Built by concatenation so no whole token sits in
// the source (secret scanners would flag the test file).
func TestRedactGitHubTokenFormats(t *testing.T) {
	stateless := "ghs" + "_6474718_" + "eyJhbGciOiJSUzI1NiJ9" + "." + "eyJpc3MiOiJ4LXktejEyMyJ9" + "." + "c2lnbmF0dXJlLXBhcnQtLV8xMjM0NTY"
	fineGrained := "github" + "_pat_" + "11ABCDEFG0123456789_" + strings.Repeat("aB3", 20)
	classic := "ghp" + "_" + "abcdefghijklmnopqrstuvwxyz0123"
	in := "auth = \"" + stateless + "\"\nheaders = {\"Authorization\": \"Bearer " + fineGrained + "\"}\nold(" + classic + ")\nghost_user = lookup(name)\n"
	out := Redact(in)
	for _, s := range []string{stateless, "6474718_eyJ", fineGrained, "11ABCDEFG", classic} {
		if strings.Contains(out, s) {
			t.Errorf("%q survived redaction:\n%s", s, out)
		}
	}
	if !strings.Contains(out, "ghost_user = lookup(name)") {
		t.Errorf("an ordinary name that starts like a token prefix was changed:\n%s", out)
	}
}
