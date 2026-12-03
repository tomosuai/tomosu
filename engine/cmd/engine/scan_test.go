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

// A check whose condition and params carry marker strings, to prove no
// output ever contains detection logic.
const markerCheck = `checks:
  - id: 01.marker
    category: "01"
    kind: pre-merge
    name: Marker check
    status: active
    weight: 0.9
    scope: {languages: [python]}
    detect:
      analyzer: cel
      target: call
      condition: |-
        site.callee.matches(params.LOGICMARKER_PARAM) && !("timeout" in site.kwargs) && "LOGICMARKER_COND" != ""
      params:
        LOGICMARKER_PARAM: '^requests\.get$|LOGICMARKER_REGEX'
    risk: Calls can hang.
    prevents: Hung workers.
    remediation:
      summary: Add a timeout.
`

const catalogue = `kind: pre-merge
categories:
  - {id: "01", name: "Stability"}
checks: []
`

func scanFixture(t *testing.T) (rulesDir, src string) {
	t.Helper()
	rulesDir = t.TempDir()
	os.WriteFile(filepath.Join(rulesDir, "catalogue.yaml"), []byte(catalogue), 0o644)
	os.MkdirAll(filepath.Join(rulesDir, "checks", "01.marker"), 0o755)
	os.WriteFile(filepath.Join(rulesDir, "checks", "01.marker", "check.yaml"), []byte(markerCheck), 0o644)
	src = t.TempDir()
	os.MkdirAll(filepath.Join(src, "svc"), 0o755)
	os.WriteFile(filepath.Join(src, "svc", "client.py"), []byte("import requests\n\n\ndef fetch(u):\n    return requests.get(u)\n\n\ndef ok(u):\n    return requests.get(u, timeout=3)\n"), 0o644)
	return rulesDir, src
}

func TestScanFormatsAndNoLogicInOutput(t *testing.T) {
	rulesDir, src := scanFixture(t)
	outs := map[string]string{}
	for _, f := range []string{"text", "json", "sarif"} {
		out, err := cli(t, "scan", src, "--rules", rulesDir, "--format", f)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		outs[f] = out
		for _, leak := range []string{"LOGICMARKER", "site.callee", "matches(", "condition"} {
			if strings.Contains(out, leak) {
				t.Errorf("%s output contains detection logic %q", f, leak)
			}
		}
	}
	if !strings.Contains(outs["text"], "[Pre-merge review] Marker check (01.marker)") || !strings.Contains(outs["text"], "svc/client.py:5  in fetch") {
		t.Errorf("text output:\n%s", outs["text"])
	}
	var rep struct {
		Findings []struct {
			CheckID, Origin string
		}
		Summary struct{ Findings int }
	}
	if err := json.Unmarshal([]byte(outs["json"]), &rep); err != nil || rep.Summary.Findings != 1 || rep.Findings[0].Origin != "pre-merge" {
		t.Fatalf("json: %v %s", err, outs["json"])
	}
	var sarif struct {
		Version string
		Runs    []struct {
			Tool struct {
				Driver struct {
					Rules []struct{ ID string }
				}
			}
			Results []struct {
				RuleID    string
				Level     string
				Locations []struct {
					PhysicalLocation struct {
						ArtifactLocation struct{ URI string }
						Region           struct{ StartLine int }
					}
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(outs["sarif"]), &sarif); err != nil {
		t.Fatal(err)
	}
	r := sarif.Runs[0]
	if sarif.Version != "2.1.0" || len(r.Results) != 1 || r.Results[0].Level != "error" || r.Tool.Driver.Rules[0].ID != "01.marker" ||
		r.Results[0].Locations[0].PhysicalLocation.ArtifactLocation.URI != "svc/client.py" || r.Results[0].Locations[0].PhysicalLocation.Region.StartLine != 5 {
		t.Fatalf("sarif: %s", outs["sarif"])
	}
}

func TestScanExitCodeAndOutFile(t *testing.T) {
	rulesDir, src := scanFixture(t)
	outFile := filepath.Join(t.TempDir(), "r.sarif")
	_, err := cli(t, "scan", "--rules", rulesDir, "--format", "sarif", "--out", outFile, "--exit-code", src)
	if exitCode(err) != exitFindings {
		t.Fatalf("want exit %d, got %v", exitFindings, err)
	}
	if b, _ := os.ReadFile(outFile); !strings.Contains(string(b), `"2.1.0"`) {
		t.Fatal("sarif file not written")
	}
	clean := t.TempDir()
	os.WriteFile(filepath.Join(clean, "a.py"), []byte("x = 1\n"), 0o644)
	if _, err := cli(t, "scan", "--rules", rulesDir, "--exit-code", clean); err != nil {
		t.Fatalf("clean scan: %v", err)
	}
	if _, err := cli(t, "scan", "--rules", filepath.Join(rulesDir, "missing"), clean); exitCode(err) != exitScanError {
		t.Fatalf("missing rules: %v", err)
	}
}

func TestScanFromSignedBundleAndIndex(t *testing.T) {
	rulesDir, src := scanFixture(t)
	keys := t.TempDir()
	if _, err := cli(t, "keys", "generate", "--out", keys); err != nil {
		t.Fatal(err)
	}
	b := filepath.Join(t.TempDir(), "rules-dev-t1.json")
	if _, err := cli(t, "rules", "bundle", "--rules", rulesDir, "--channel", "dev", "--version", "t1", "--key", filepath.Join(keys, "signing.json"), "--out", b); err != nil {
		t.Fatal(err)
	}
	out, err := cli(t, "scan", "--rules", b, "--trust", filepath.Join(keys, "signing.pub.json"), src)
	if err != nil || !strings.Contains(out, "rules dev/t1") || !strings.Contains(out, "1 finding") {
		t.Fatalf("bundle scan: %v\n%s", err, out)
	}
	// A prebuilt index gives the same findings.
	idx := filepath.Join(t.TempDir(), "index.json")
	if _, err := cli(t, "index", src, "--out", idx); err != nil {
		t.Fatal(err)
	}
	out, err = cli(t, "scan", "--rules", rulesDir, "--index", idx, "--format", "json")
	if err != nil || !strings.Contains(out, `"check_id": "01.marker"`) {
		t.Fatalf("index scan: %v\n%s", err, out)
	}
}

func TestScanFromPackedSignedIndex(t *testing.T) {
	rulesDir, src := scanFixture(t)
	keys := t.TempDir()
	if _, err := cli(t, "keys", "generate", "--out", keys); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "indexes")
	out, err := cli(t, "index", src, "--sign-key", filepath.Join(keys, "signing.json"), "--out", dir)
	if err != nil || !strings.Contains(out, "signed ed25519-") {
		t.Fatalf("index --sign-key: %v\n%s", err, out)
	}
	ms, _ := filepath.Glob(filepath.Join(dir, "*.manifest.json"))
	gz, _ := filepath.Glob(filepath.Join(dir, "*.json.gz"))
	if len(ms) != 1 || len(gz) != 1 {
		t.Fatalf("package files: %v %v", ms, gz)
	}
	for _, p := range []string{ms[0], gz[0]} {
		out, err = cli(t, "scan", "--rules", rulesDir, "--index", p, "--format", "json")
		if err != nil || !strings.Contains(out, `"check_id": "01.marker"`) {
			t.Fatalf("scan --index %s: %v\n%s", p, err, out)
		}
	}
}
