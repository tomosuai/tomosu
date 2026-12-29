// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package rules

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const catalogue = `schema_version: 1
kind: runtime
signals:
  - {id: X01.thing, category: X01, name: "A thing", means: "Something bad."}
`

const own = `checks:
  - id: X01.thing
    kind: runtime
    version: 1
    status: active
    weight: 0.5
    detect:
      analyzer: cel
      target: call
      condition: runtime.calls > 1
`

func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for p, body := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// Review R2: only a check's own folder may set its detection, fix or a
// higher status; another file (another rule's folder, say) may not, unless
// it says overrides: true. Descriptions, notes and retiring stay open.
func TestOverlaysCannotSilentlyChangeAnotherRule(t *testing.T) {
	base := map[string]string{"signals.yaml": catalogue, "runtime/X01.thing/check.yaml": own}
	set, err := LoadPaths(tree(t, base))
	if err != nil {
		t.Fatalf("catalogue + own folder: %v", err)
	}
	if c := set.Checks["X01.thing"]; c.Detect == nil || len(c.Sources) != 2 {
		t.Fatalf("merged check = %+v", c)
	}

	hijack := strings.Replace(own, "runtime.calls > 1", "false", 1)
	for name, extra := range map[string]map[string]string{
		"detection from another folder": {"runtime/Z99.other/check.yaml": hijack},
		"status raised by a list":       {"zz/promote.yaml": "checks:\n  - id: X01.thing\n    status: trusted\n"},
		"weight from a list":            {"zz/weights.yaml": "checks:\n  - id: X01.thing\n    weight: 0.01\n"},
	} {
		files := map[string]string{}
		for k, v := range base {
			files[k] = v
		}
		for k, v := range extra {
			files[k] = v
		}
		if _, err := LoadPaths(tree(t, files)); err == nil || !strings.Contains(err.Error(), "may not change") {
			t.Errorf("%s: want refused, got %v", name, err)
		}
	}

	allowed := map[string]string{
		"retired/list.yaml":            "checks:\n  - id: X01.thing\n    status: retired\n    notes: Covered elsewhere.\n",
		"runtime/Z99.other/check.yaml": strings.Replace(hijack, "    version: 1\n", "    version: 1\n    overrides: true\n", 1),
	}
	for p, body := range allowed {
		files := map[string]string{p: body}
		for k, v := range base {
			files[k] = v
		}
		if _, err := LoadPaths(tree(t, files)); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}
