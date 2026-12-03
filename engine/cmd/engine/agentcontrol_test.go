// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// The schedule, the daily budget and the ingest switch apply to a running
// engine at once, from the Settings API and from the commands.
func TestAgentScheduleBudgetAndIngestApplyAtOnce(t *testing.T) {
	e := startConsole(t, "")
	schedule := func() agentControl {
		t.Helper()
		var a agentControl
		if err := json.Unmarshal([]byte(e.get(t, "/api/agent/schedule")), &a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	if a := schedule(); a.Mode != "continuous" || a.Budget.MaxCalls != 200 || a.Ingest != "on" {
		t.Fatalf("defaults: %+v", a)
	}

	code, out := e.post(t, "/api/settings", url.Values{"set.llm.runtime_schedule": {"hourly"}, "set.llm.max_daily_calls": {"50"}})
	if code != 200 || out["restart"] == true {
		t.Fatalf("schedule and budget should save without a restart: %d %v", code, out)
	}
	if a := schedule(); a.Mode != "every" || a.Every != "1h0m0s" || a.Budget.MaxCalls != 50 || a.NextRun == nil {
		t.Fatalf("after saving: %+v", a)
	}
	if code, _ := e.post(t, "/api/settings", url.Values{"set.llm.runtime_schedule": {"every 2m"}}); code != 400 {
		t.Errorf("a schedule under 10m was accepted: %d", code)
	}

	// The commands do the same, against the running engine.
	flags := []string{"--engine", e.ui, "--token", consoleToken}
	if _, err := cli(t, append([]string{"agent", "schedule", "on-signal", "--min-severity", "critical", "--signals", "R08,E02"}, flags...)...); err != nil {
		t.Fatal(err)
	}
	if _, err := cli(t, append([]string{"agent", "budget", "0"}, flags...)...); err != nil {
		t.Fatal(err)
	}
	st, err := cli(t, append([]string{"agent", "status"}, flags...)...)
	if err != nil || !strings.Contains(st, "on matching signals") || !strings.Contains(st, "Critical and above, R08, E02") || !strings.Contains(st, "model request(s) today") {
		t.Fatalf("agent status: %v\n%s", err, st)
	}
	if _, err := cli(t, append([]string{"agent", "ask", "no-such-finding"}, flags...)...); err == nil {
		t.Error("asking about a finding that does not exist should fail")
	}

	// Pausing ingest reaches the receiver within seconds, with no restart.
	if _, err := cli(t, append([]string{"ingest", "pause"}, flags...)...); err != nil {
		t.Fatal(err)
	}
	paused := func() bool {
		r, err := http.Get(e.ui + "/api/runtime/status")
		if err != nil {
			return false
		}
		defer r.Body.Close()
		var s struct {
			Paused bool `json:"ingest_paused"`
		}
		json.NewDecoder(r.Body).Decode(&s)
		return s.Paused
	}
	waitFor(t, paused)
	if h := e.get(t, "/api/health"); !strings.Contains(h, "Taking in OpenTelemetry data") || !strings.Contains(h, "paused (run.ingest)") {
		t.Errorf("health does not say ingest is paused:\n%s", h)
	}
	if st, _ := cli(t, append([]string{"ingest", "status"}, flags...)...); !strings.Contains(st, "paused") {
		t.Errorf("ingest status: %s", st)
	}
	if _, err := cli(t, append([]string{"ingest", "resume"}, flags...)...); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !paused() })
}

// The daily budget stops model requests inside a run: here the repair a
// failed draft would get is not sent, and the scan says why.
func TestDailyBudgetStopsRequests(t *testing.T) {
	rulesDir, src := scanFixture(t)
	p := fakeProviderSeq(t, func(string) string {
		// Changes the signature, so verification fails and a repair is due.
		return "VERDICT 1: confirmed\n```python\ndef fetch(u, retries=3):\n    return requests.get(u, timeout=10)\n```"
	})
	out, err := cli(t, "scan", "--config", configFor(t, src, rulesDir, "", llmOn(p.URL)+"  review: false\n  max_daily_calls: 1\n"))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p.hits() != 1 {
		t.Fatalf("llm.max_daily_calls 1 allowed %d requests", p.hits())
	}
	if !strings.Contains(out, "llm.max_daily_calls (1) is used up for today") {
		t.Errorf("the scan does not say the daily budget stopped it:\n%s", out)
	}
}
