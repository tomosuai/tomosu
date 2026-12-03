// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tomosuai/tomosu/engine/cloudlink"
)

// The Tomosu free account's model calls and the CI/CD check say which
// install they come from, and every attempt is counted for the link's health
// under its own channel. Calls to any other provider carry no install id.
func TestTomosuRequestsCarryTheInstallIDAndAreCounted(t *testing.T) {
	old := cloudlink.Use(cloudlink.NewRecorder())
	t.Cleanup(func() { cloudlink.Use(old); SetTomosuAccount(nil); SetTomosuInstallID(nil) })

	status := http.StatusOK
	seen := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen[r.URL.Path] = r.Header.Get(cloudlink.HeaderInstallID)
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		if r.URL.Path == "/api/v1/llm/ci-gate" {
			_, _ = w.Write([]byte(verdictJSON(true, GateThreshold, "")))
			return
		}
		_, _ = w.Write([]byte(reply(OpenAI)))
	}))
	defer srv.Close()
	SetTomosuAccount(func() (string, string, error) { return srv.URL + "/api/v1/llm", "engine-token", nil })
	SetTomosuInstallID(func() string { return "system-key-1" })

	cfg := Config{Provider: Tomosu, Model: TomosuBedrock}
	if _, err := Draft(context.Background(), cfg, DraftInput{Function: fixed}, srv.Client()); err != nil {
		t.Fatal(err)
	}
	if _, err := CIGate(context.Background(), cfg, GateInput{Changes: gateChanges()}, srv.Client()); err != nil {
		t.Fatal(err)
	}
	status = http.StatusTooManyRequests
	_, _ = Draft(context.Background(), cfg, DraftInput{Function: fixed}, srv.Client())
	for _, p := range []string{"/api/v1/llm/chat/completions", "/api/v1/llm/ci-gate"} {
		if seen[p] != "system-key-1" {
			t.Errorf("%s: X-Install-Id %q", p, seen[p])
		}
	}
	rep := cloudlink.Snapshot()
	if c := rep.Channels[cloudlink.LLM]; c == nil || c.Attempts != 2 || c.OK != 1 || c.Reasons[cloudlink.ReasonRateLimited] != 1 {
		t.Errorf("llm: %+v", c)
	}
	if c := rep.Channels[cloudlink.CIGate]; c == nil || c.Attempts != 1 || c.OK != 1 {
		t.Errorf("ci_gate: %+v", c)
	}

	// Another provider: no install id, nothing counted.
	status = http.StatusOK
	delete(seen, "/v1/chat/completions")
	other := Config{Provider: OpenAICompatible, Model: "m", BaseURL: srv.URL + "/v1"}
	if _, err := Draft(context.Background(), other, DraftInput{Function: fixed}, srv.Client()); err != nil {
		t.Fatal(err)
	}
	if v, ok := seen["/v1/chat/completions"]; !ok || v != "" {
		t.Errorf("another provider got X-Install-Id %q (called %v)", v, ok)
	}
	if c := cloudlink.Snapshot().Channels[cloudlink.LLM]; c.Attempts != 2 {
		t.Errorf("another provider's call was counted: %+v", c)
	}

	// No install id known: the header is left out, not invented.
	SetTomosuInstallID(func() string { return "" })
	seen = map[string]string{}
	if _, err := Draft(context.Background(), cfg, DraftInput{Function: fixed}, srv.Client()); err != nil {
		t.Fatal(err)
	}
	if v, ok := seen["/api/v1/llm/chat/completions"]; !ok || v != "" {
		t.Errorf("without an install id: %q (called %v)", v, ok)
	}
}

// countingTransport counts the round trips it carries.
type countingTransport struct{ n int }

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n++
	return http.DefaultTransport.RoundTrip(r)
}

// The Tomosu free account and the CI/CD check go through the cloud link's
// transport (cloud.proxy, cloud.ca_file) when the caller gives none.
func TestTomosuRequestsUseTheCloudTransport(t *testing.T) {
	t.Cleanup(func() { SetTomosuAccount(nil); SetTomosuInstallID(nil); SetTomosuTransport(nil) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/llm/ci-gate" {
			_, _ = w.Write([]byte(verdictJSON(true, GateThreshold, "")))
			return
		}
		_, _ = w.Write([]byte(reply(OpenAI)))
	}))
	defer srv.Close()
	tr := &countingTransport{}
	SetTomosuAccount(func() (string, string, error) { return srv.URL + "/api/v1/llm", "engine-token", nil })
	SetTomosuTransport(func() (http.RoundTripper, error) { return tr, nil })
	cfg := Config{Provider: Tomosu, Model: TomosuBedrock}
	if _, err := Draft(context.Background(), cfg, DraftInput{Function: fixed}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := CIGate(context.Background(), cfg, GateInput{Changes: gateChanges()}, nil); err != nil {
		t.Fatal(err)
	}
	if tr.n != 2 {
		t.Errorf("%d of 2 calls went through the cloud transport", tr.n)
	}
}

// When the cloud link's transport cannot be built (an unreadable
// cloud.ca_file, say), nothing is sent: never a direct connection that skips
// the configured proxy.
func TestTomosuRequestsNeverSkipABrokenCloudTransport(t *testing.T) {
	t.Cleanup(func() { SetTomosuAccount(nil); SetTomosuInstallID(nil); SetTomosuTransport(nil) })
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = w.Write([]byte(reply(OpenAI)))
	}))
	defer srv.Close()
	SetTomosuAccount(func() (string, string, error) { return srv.URL + "/api/v1/llm", "engine-token", nil })
	broken := errors.New("cloud.ca_file: open /nope.pem: no such file or directory")
	SetTomosuTransport(func() (http.RoundTripper, error) { return nil, broken })
	cfg := Config{Provider: Tomosu, Model: TomosuBedrock}
	if _, err := Draft(context.Background(), cfg, DraftInput{Function: fixed}, nil); !errors.Is(err, broken) {
		t.Errorf("model call with a broken cloud transport: %v", err)
	}
	if _, err := CIGate(context.Background(), cfg, GateInput{Changes: gateChanges()}, nil); !errors.Is(err, broken) {
		t.Errorf("CI/CD check with a broken cloud transport: %v", err)
	}
	if calls != 0 {
		t.Errorf("%d calls went out around the cloud transport", calls)
	}
}
