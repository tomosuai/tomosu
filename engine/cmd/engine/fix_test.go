// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The marker check with a fix template (add a timeout).
const markerFix = `    remediation:
      summary: Add a timeout.
      fix:
        steps:
          - action: add-kwarg
            kwarg: timeout
            values:
              - when: '^requests\.'
                value: '5'
`

func fixFixture(t *testing.T) (rulesDir, src, data string) {
	t.Helper()
	rulesDir, src = scanFixture(t)
	p := filepath.Join(rulesDir, "checks", "01.marker", "check.yaml")
	b, _ := os.ReadFile(p)
	os.WriteFile(p, []byte(strings.Replace(string(b), "    remediation:\n      summary: Add a timeout.\n", markerFix, 1)), 0o644)
	return rulesDir, src, t.TempDir()
}

func onlyID(t *testing.T, rulesDir, src, data string) string {
	t.Helper()
	out, err := cli(t, "scan", src, "--rules", rulesDir, "--data-dir", data, "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var rep struct {
		Findings []struct {
			ID  string
			Fix struct{ Kind, Patch string }
		}
	}
	json.Unmarshal([]byte(out), &rep)
	if len(rep.Findings) != 1 || rep.Findings[0].Fix.Kind != "template" || !strings.Contains(rep.Findings[0].Fix.Patch, "timeout=5") {
		t.Fatalf("want one finding with a drop-in fix:\n%s", out)
	}
	return rep.Findings[0].ID
}

func TestExplainAndAcceptWriteTheFix(t *testing.T) {
	rulesDir, src, data := fixFixture(t)
	id := onlyID(t, rulesDir, src, data)
	out, err := cli(t, "explain", id, src, "--rules", rulesDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"1. What matched", "2. Runtime evidence", "5. Why this fix", "✓ only adds code", "Change:", "+    return requests.get(u, timeout=5)"} {
		if !strings.Contains(out, want) {
			t.Errorf("explain lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "LOGICMARKER") {
		t.Fatal("explain shows detection logic")
	}
	file := filepath.Join(src, "svc", "client.py")
	before, _ := os.ReadFile(file)
	if _, err := cli(t, "fix", "accept", id, src, "--rules", rulesDir, "--data-dir", data, "--dry-run"); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(file); string(after) != string(before) {
		t.Fatal("--dry-run wrote the file")
	}
	out, err = cli(t, "fix", "accept", id, src, "--rules", rulesDir, "--data-dir", data)
	if err != nil || !strings.Contains(out, "accepted") {
		t.Fatalf("accept: %v\n%s", err, out)
	}
	after, _ := os.ReadFile(file)
	if !strings.Contains(string(after), "requests.get(u, timeout=5)  # ") || !strings.Contains(string(after), ": 01.marker") {
		t.Fatalf("fix not written with its marker:\n%s", after)
	}
	if rs := localReactions(engineFlags{dataDir: &data}); rs[id].Reaction != "accepted" || rs[id].CheckID != "01.marker" {
		t.Fatalf("accept not recorded: %+v", rs)
	}
	out, _ = cli(t, "scan", src, "--rules", rulesDir, "--data-dir", data)
	if !strings.Contains(out, "0 findings") {
		t.Fatalf("the fixed code should be clean:\n%s", out)
	}
	if _, err := cli(t, "fix", "accept", "f-000000000000", src, "--rules", rulesDir, "--data-dir", data); exitCode(err) != exitScanError {
		t.Fatalf("unknown id: %v", err)
	}
}

func TestRejectHidesTheFindingFromLaterScans(t *testing.T) {
	rulesDir, src, data := fixFixture(t)
	id := onlyID(t, rulesDir, src, data)
	if _, err := cli(t, "fix", "reject", id, src, "--rules", rulesDir, "--data-dir", data, "--reason", "nonsense"); err == nil {
		t.Fatal("unknown reasons must be refused")
	}
	if _, err := cli(t, "fix", "reject", id, src, "--rules", rulesDir, "--data-dir", data, "--reason", "handled-elsewhere"); err != nil {
		t.Fatal(err)
	}
	out, _ := cli(t, "scan", src, "--rules", rulesDir, "--data-dir", data)
	if !strings.Contains(out, "0 findings") {
		t.Fatalf("a rejected finding must stay hidden:\n%s", out)
	}
}
