// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// appServeEnv clears every variable app serve reads and returns flags for a
// complete setup (a key file, a secret file, an audience, a free port).
func appServeEnv(t *testing.T) (dir string, flags map[string]string) {
	t.Helper()
	dir = t.TempDir()
	for _, v := range []string{"LISTEN", "APP_ID", "PRIVATE_KEY_FILE", "WEBHOOK_SECRET_FILE", "WEBHOOK_SECRET", "GITHUB_API", "OIDC_ISSUER", "OIDC_AUDIENCE", "TRUST_PROXY", "DATA_DIR", "SETUP_PR_LIMIT", "WORKFLOW_REF", "BADGE_BASE_URL", "DOCS_URL", "EVENTS_URL", "EVENTS_TOKEN_FILE"} {
		t.Setenv(brand.Env("APP_SERVE_"+v), "")
	}
	t.Setenv(brand.Env("DATA_DIR"), filepath.Join(dir, "data"))
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(dir, "app.pem")
	os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600)
	secretFile := filepath.Join(dir, "secret")
	os.WriteFile(secretFile, []byte("s3cret\n"), 0o600)
	return dir, map[string]string{"--listen": "127.0.0.1:0", "--app-id": "123", "--private-key-file": keyFile,
		"--webhook-secret-file": secretFile, "--oidc-audience": "https://app-service.example.test"}
}

func flagArgs(m map[string]string, drop string) []string {
	var out []string
	for k, v := range m {
		if k != drop {
			out = append(out, k, v)
		}
	}
	return out
}

// app serve refuses to start without a webhook secret or an OIDC audience:
// it would accept forged webhooks, or any workflow token for any service.
func TestAppServeRefusesWithoutSecretOrAudience(t *testing.T) {
	_, flags := appServeEnv(t)
	for drop, want := range map[string]string{
		"--webhook-secret-file": "webhook secret",
		"--oidc-audience":       "oidc-audience",
		"--private-key-file":    "private-key-file",
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := appServe(ctx, flagArgs(flags, drop), io.Discard, io.Discard)
		cancel()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("without %s: %v", drop, err)
		}
	}
	// An empty secret file is no secret.
	dir, _ := appServeEnv(t)
	empty := filepath.Join(dir, "empty")
	os.WriteFile(empty, []byte("\n"), 0o600)
	flags["--webhook-secret-file"] = empty
	if err := appServe(context.Background(), flagArgs(flags, ""), io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "webhook secret") {
		t.Errorf("empty secret file: %v", err)
	}
	// Through the command dispatch too.
	if _, err := cli(t, append([]string{"app", "serve"}, flagArgs(flags, "--oidc-audience")...)...); err == nil {
		t.Error("app serve without an audience started")
	}
	if _, err := cli(t, "app", "nope"); err == nil {
		t.Error("app nope: want a usage error")
	}
}

// With everything set (the secret from the environment), it serves and
// stops cleanly when asked.
func TestAppServeStartsAndStops(t *testing.T) {
	_, flags := appServeEnv(t)
	t.Setenv(brand.Env("APP_SERVE_WEBHOOK_SECRET"), "from-the-environment")
	t.Setenv(brand.Env("APP_SERVE_OIDC_AUDIENCE"), "https://app-service.example.test")
	delete(flags, "--oidc-audience")
	args := flagArgs(flags, "--webhook-secret-file")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- appServe(ctx, args, pw, io.Discard); pw.Close() }()
	line, err := bufio.NewReader(pr).ReadString('\n')
	if err != nil {
		t.Fatalf("no start-up line: %v", err)
	}
	go io.Copy(io.Discard, pr)
	addr := regexp.MustCompile(`http://[0-9.:]+`).FindString(line)
	if addr == "" {
		t.Fatalf("no address in %q", line)
	}
	res, err := http.Get(addr + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("healthz: %d", res.StatusCode)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("app serve did not stop")
	}
}

// The setup pull request and command flags are checked before the service
// starts, from the command line or the environment.
func TestAppServeChecksSetupFlags(t *testing.T) {
	_, flags := appServeEnv(t)
	for name, extra := range map[string][]string{
		"negative limit":    {"--setup-pr-limit", "-1"},
		"ref with a space":  {"--workflow-ref", "v0 # pinned"},
		"badge not http(s)": {"--badge-base-url", "badges.example.test"},
		"docs not http(s)":  {"--docs-url", "javascript:alert(1)"},
	} {
		if err := appServe(context.Background(), append(flagArgs(flags, ""), extra...), io.Discard, io.Discard); err == nil {
			t.Errorf("%s: started anyway", name)
		}
	}
	t.Setenv(brand.Env("APP_SERVE_WORKFLOW_REF"), "v0\nrun: evil")
	if err := appServe(context.Background(), flagArgs(flags, ""), io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "workflow ref") {
		t.Errorf("a bad ref from the environment: %v", err)
	}
}

// The event sink is off without --events-url; with one, app serve refuses
// to start without a usable token file or with an address it would send
// the token to in the clear.
func TestAppServeChecksEventFlags(t *testing.T) {
	dir, flags := appServeEnv(t)
	tokFile := filepath.Join(dir, "events-token")
	os.WriteFile(tokFile, []byte("sink-token\n"), 0o600)
	emptyTok := filepath.Join(dir, "events-token-empty")
	os.WriteFile(emptyTok, []byte("\n"), 0o600)
	for name, tc := range map[string]struct {
		extra []string
		want  string
	}{
		"url without a token file": {[]string{"--events-url", "https://events.example.test/in"}, "events-token-file"},
		"token file missing":       {[]string{"--events-url", "https://events.example.test/in", "--events-token-file", filepath.Join(dir, "nope")}, "events token"},
		"empty token file":         {[]string{"--events-url", "https://events.example.test/in", "--events-token-file", emptyTok}, "token"},
		"http to another machine":  {[]string{"--events-url", "http://events.example.test/in", "--events-token-file", tokFile}, "http is allowed only"},
		"not http(s)":              {[]string{"--events-url", "ftp://events.example.test/in", "--events-token-file", tokFile}, "not an http(s) address"},
		"credentials in the url":   {[]string{"--events-url", "https://u:p@events.example.test/in", "--events-token-file", tokFile}, "user name or password"},
	} {
		err := appServe(context.Background(), append(flagArgs(flags, ""), tc.extra...), io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want an error about %q", name, err, tc.want)
		}
	}
	// From the environment too.
	t.Setenv(brand.Env("APP_SERVE_EVENTS_URL"), "https://events.example.test/in")
	if err := appServe(context.Background(), flagArgs(flags, ""), io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "events-token-file") {
		t.Errorf("events URL from the environment without a token: %v", err)
	}
	// http to this machine is fine: it starts, and stops when asked.
	t.Setenv(brand.Env("APP_SERVE_EVENTS_URL"), "http://127.0.0.1:1/in")
	t.Setenv(brand.Env("APP_SERVE_EVENTS_TOKEN_FILE"), tokFile)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := appServe(ctx, flagArgs(flags, ""), io.Discard, io.Discard); err != nil {
		t.Errorf("events to a loopback address: %v", err)
	}
}
