// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestRuleBuilderInConsoleAndTerminal(t *testing.T) {
	e := startConsole(t, "")
	form := url.Values{"name": {"Downloads without a timeout"}, "category": {"01"}, "severity": {"High"}, "pattern": {"missing-arg"},
		"calls": {"urllib.request.urlopen"}, "arg": {"timeout"}, "risk": {"Waits forever."}, "fix": {"Pass timeout=10."},
		"bad":  {"import urllib.request\n\ndef load(u):\n    return urllib.request.urlopen(u)\n"},
		"good": {"import urllib.request\n\ndef load(u):\n    return urllib.request.urlopen(u, timeout=10)\n"}, "action": {"preview"}, "token": {consoleToken}}
	page := postPage(t, e.ui+"/rules/new", form)
	if !strings.Contains(page, "Flags your bad example on line 4") || !strings.Contains(page, "id: 01.downloads-without-a-timeout") {
		t.Fatalf("preview:\n%s", page)
	}
	// A good example the rule flags is caught before saving.
	bad := url.Values{}
	for k, v := range form {
		bad[k] = v
	}
	bad.Set("good", bad.Get("bad"))
	if page := postPage(t, e.ui+"/rules/new", bad); !strings.Contains(page, "also flags your good example") {
		t.Fatalf("good example check:\n%.400s", page)
	}
	form.Set("action", "save")
	if page := postPage(t, e.ui+"/rules/new", form); !strings.Contains(page, "Rule created") {
		t.Fatalf("save:\n%.600s", page)
	}
	if !strings.Contains(e.get(t, "/rules/catalog?origin=custom"), "01.downloads-without-a-timeout") {
		t.Fatal("the new rule is listed with your rules")
	}

	// The same from the terminal, into a folder.
	dir := t.TempDir()
	badFile, goodFile := dir+"/bad.py", dir+"/good.py"
	writeFile(t, badFile, form.Get("bad"))
	writeFile(t, goodFile, form.Get("good"))
	out, err := cli(t, "rules", "create", "--name", "Downloads without a timeout", "--category", "01", "--calls", "urllib.request.urlopen",
		"--when", "missing-arg", "--arg", "timeout", "--risk", "Waits forever.", "--fix", "Pass timeout=10.", "--bad", badFile, "--good", goodFile, "--out", dir+"/rules")
	if err != nil || !strings.Contains(out, "01.downloads-without-a-timeout") {
		t.Fatalf("rules create: %v\n%s", err, out)
	}
	if out, err := cli(t, "rules", "test", dir+"/rules"); err != nil {
		t.Fatalf("the created rule passes its examples: %v\n%s", err, out)
	}
}

func postPage(t *testing.T, u string, form url.Values) string {
	t.Helper()
	r, err := http.PostForm(u, form)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}
