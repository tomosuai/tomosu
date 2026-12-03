// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// The console's actions work from the terminal against a running engine
// (here with the start-up key, as a script or CI would).
func TestConsoleActionsFromTheTerminal(t *testing.T) {
	e := startConsole(t, "")
	eng := []string{"--engine", e.ui}
	run := func(args ...string) string {
		t.Helper()
		out, err := cli(t, append(args, eng...)...)
		if err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return out
	}

	// Findings page.
	var fs struct {
		Findings []map[string]any `json:"findings"`
	}
	if err := json.Unmarshal([]byte(run("findings", "--json")), &fs); err != nil {
		t.Fatal(err)
	}
	if out := run("findings", "--repo", "acme/svc"); !strings.Contains(out, "finding(s)") {
		t.Fatalf("findings: %s", out)
	}

	// Settings page: read, change, read back.
	if out := run("settings", "get", "llm.max_calls"); !strings.Contains(out, "llm.max_calls = 5") {
		t.Fatalf("settings get: %s", out)
	}
	run("settings", "set", "llm.max_calls=7")
	if out := run("settings", "get", "llm.max_calls"); !strings.Contains(out, "llm.max_calls = 7") {
		t.Fatalf("settings set did not stick: %s", out)
	}
	if out := run("settings", "list", "--group", "General"); !strings.Contains(out, "path =") {
		t.Fatalf("settings list --group: %s", out)
	}

	// Access keys on the engine.
	if out := run("keys", "create", "--name", "ci-terminal"); !strings.Contains(out, "not shown again") {
		t.Fatalf("keys create: %s", out)
	}
	if out := run("keys", "list"); !strings.Contains(out, "ci-terminal") {
		t.Fatalf("keys list: %s", out)
	}

	// Auto Fix: plan, show, apply.
	out := run("autofix", "plan", "--repo", "acme/svc")
	m := regexp.MustCompile(`Auto Fix plan (\S+) for acme/svc`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("autofix plan: %s", out)
	}
	if out := run("autofix", "show", m[1]); !strings.Contains(out, m[1]) {
		t.Fatalf("autofix show: %s", out)
	}
	run("autofix", "apply", m[1])

	// Accept all / Reject all, and the pages that only show things.
	run("fix", "reject-all", "--repo", "acme/svc")
	run("scans", "list")
	if out := run("prorules"); !strings.Contains(out, "No Pro rules") {
		t.Fatalf("prorules: %s", out)
	}
	run("profile")
	run("dashboard")
	if out := run("tasks"); !strings.Contains(out, "Nothing running") {
		t.Fatalf("tasks: %s", out)
	}
	run("contrib", "list")

	// Community Rules: list and customize one rule.
	cat := run("rules", "catalog", "list", "--status", "active")
	id := regexp.MustCompile(`(?m)^active\s+\S+\s+(\S+)`).FindStringSubmatch(cat)
	if id == nil {
		t.Fatalf("rules catalog list: %s", cat)
	}
	if out := run("rules", "catalog", "customize", id[1]); !strings.Contains(out, "custom") {
		t.Fatalf("rules catalog customize: %s", out)
	}

	// Memory page's Reset.
	run("memory", "reset", "--yes")

	// A branch scan reads as the person: without a terminal sign-in it says how.
	if out, err := cli(t, append([]string{"scans", "start", "--gitlab", "group/app"}, eng...)...); err == nil || !strings.Contains(out+err.Error(), "login gitlab --engine") {
		t.Fatalf("scans start without sign-in should explain login: %v %s", err, out)
	}
}

// settings says which engine answered, on stderr so stdout stays the same
// to read, and a setting the engine does not know hints that the engine may
// be older than this CLI.
func TestSettingsNameTheEngine(t *testing.T) {
	e := startConsole(t, "")
	var out, errw bytes.Buffer
	if err := run([]string{"settings", "get", "llm.max_calls", "--engine", e.ui}, &out, &errw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), e.ui) || !strings.Contains(errw.String(), "settings on the engine at "+e.ui) {
		t.Fatalf("stdout %q, stderr %q", out.String(), errw.String())
	}
	for _, args := range [][]string{{"settings", "get", "no.such.setting"}, {"settings", "set", "no.such.setting=1"}} {
		_, err := cli(t, append(args, "--engine", e.ui)...)
		if err == nil || !strings.Contains(err.Error(), "the engine at "+e.ui+" may be older than this") {
			t.Errorf("%s: %v", strings.Join(args, " "), err)
		}
	}
}

// A 401 tells a terminal what a terminal can do (--token, the variable or a
// sign-in), not the console's "unlock this browser".
func TestUnauthorizedSaysHowFromTheTerminal(t *testing.T) {
	e := startConsole(t, "")
	t.Setenv("HOME", t.TempDir()) // no terminal sign-in
	t.Setenv(envName("UI_TOKEN"), "")
	_, err := cli(t, "settings", "set", "llm.max_calls=9", "--engine", e.ui)
	if err == nil || !strings.Contains(err.Error(), "pass --token <start-up key>") || strings.Contains(err.Error(), "unlock this browser") {
		t.Fatalf("without a key: %v", err)
	}
	_, err = cli(t, "settings", "set", "llm.max_calls=9", "--engine", e.ui, "--token", "wrong-token-wrong-token")
	if err == nil || !strings.Contains(err.Error(), "the key was not accepted") {
		t.Fatalf("with a wrong key: %v", err)
	}
}
