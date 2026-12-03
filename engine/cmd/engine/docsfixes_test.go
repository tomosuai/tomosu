// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// Problems found while writing the end-to-end docs from real output.

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// `scans list` and `scans start` print the counts by severity, never "<nil>".
func TestScansListPrintsFindingCounts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"running":[],"scans":[{"id":"s-1","repo":"demo/shop","branch":"main","at":"2026-11-26T20:19:00Z",
			"by":"octo","files":1,"visibility":"public","findings":null,"Critical":1,"High":5,"Low":11}]}`))
	}))
	defer srv.Close()
	out, err := cli(t, "scans", "list", "--engine", srv.URL)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "<nil>") || !strings.Contains(out, "17 findings (1 critical, 5 high, 11 low)") {
		t.Fatalf("scans list: %s", out)
	}
}

// Not signed in to Tomosu cloud does not mean nothing leaves the engine:
// cloud status says learning signals are on (anonymously) unless they are off.
func TestCloudStatusSaysLearningSignalsAreSent(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TOMOSU_DATA_DIR", dir)
	t.Chdir(dir)
	out, err := cli(t, "cloud", "status")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "nothing is sent to") || !strings.Contains(out, "learning signals on") || !strings.Contains(out, "with no sign-in") {
		t.Fatalf("cloud status: %s", out)
	}
	t.Setenv("TOMOSU_CLOUD_CHANNELS_SIGNALS", "false")
	out, _ = cli(t, "cloud", "status")
	if !strings.Contains(out, "learning signals off") {
		t.Fatalf("cloud status with signals off: %s", out)
	}
}

// A rule made from a few answers with a one-click fix passes its own tests,
// and `rules try` shows what it finds although it starts in shadow.
func TestRuleFromAnswersPassesItsTestsAndTryShowsIt(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TOMOSU_DATA_DIR", filepath.Join(dir, "data"))
	bad := filepath.Join(dir, "bad.py")
	os.WriteFile(bad, []byte("import redis\n\ndef cache():\n    return redis.Redis(host=\"cache\", port=6379)\n"), 0o644)
	out, err := cli(t, "rules", "create", "--name", "Redis client without a socket timeout", "--category", "01",
		"--calls", "redis.Redis", "--when", "missing-arg", "--arg", "socket_timeout", "--value", "2",
		"--risk", "A Redis call can hang.", "--fix", "Pass socket_timeout.", "--bad", bad, "--out", filepath.Join(dir, "my"))
	if err != nil {
		t.Fatalf("rules create: %v\n%s", err, out)
	}
	rule := filepath.Join(dir, "my", "01.redis-client-without-a-socket-timeout")
	for _, f := range []string{"tests/fixes/example.py", "tests/fixes/example.py.fixed", "tests/negative/example.py"} {
		if _, err := os.Stat(filepath.Join(rule, f)); err != nil {
			t.Fatalf("rules create did not write %s", f)
		}
	}
	if out, err := cli(t, "rules", "test", rule); err != nil {
		t.Fatalf("rules test on a rule from rules create: %v\n%s", err, out)
	}
	app := filepath.Join(dir, "app")
	os.MkdirAll(app, 0o755)
	os.WriteFile(filepath.Join(app, "c.py"), []byte("import redis\n\ndef cache():\n    return redis.Redis(host=\"cache\", port=6379)\n"), 0o644)
	out, err = cli(t, "rules", "try", rule, app)
	if err != nil {
		t.Fatalf("rules try: %v\n%s", err, out)
	}
	if !strings.Contains(out, "1 finding") || !strings.Contains(out, "in shadow are reported") {
		t.Fatalf("rules try did not show the shadow rule's finding: %s", out)
	}
}

// The practice model answers a single-function draft (fix draft, fix accept)
// from its recording, like the batched drafts.
func TestPracticeModelAnswersOneFunctionDrafts(t *testing.T) {
	rec := recording{Draft: map[string]string{"orders": "def orders():\n    return []"}}
	got := practiceReply(rec, "You fix one reliability problem in one function. Reply with the complete corrected function.",
		"File app.py\n 93: def orders():\n 94:     cur = db().cursor()\n")
	if !strings.Contains(got, "```python\ndef orders():\n    return []\n```") {
		t.Fatalf("practice reply: %q", got)
	}
	if got := practiceReply(rec, "You fix one reliability problem in one function.", "def other():\n    pass\n"); strings.Contains(got, "```") {
		t.Fatalf("a function with no recording got a draft: %q", got)
	}
}
