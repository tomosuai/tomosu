// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package rules

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, f, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(f), "..", "..")
}

// The v1 catalogue must always load and validate cleanly.
func TestCatalogueLoadsAndValidates(t *testing.T) {
	set, err := LoadPaths(filepath.Join(repoRoot(t), "rules", "v1"))
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := NewEvaluator(DefaultLimits)
	ps := Validate(set, ev)
	for _, p := range ps {
		if p.Error {
			t.Error(p)
		}
	}
	st := Summarize(set)
	// 261 runtime signals + 377 pre-merge checks + 151 error-code rows x 2,
	// plus one check per language variant an implementation file adds. Every
	// variant must vary a row that exists, so a typo cannot smuggle in a
	// check the catalogue never approved.
	//
	// These are the full matrix totals from the owner's catalogue: 19 runtime
	// categories (147 signals) + 24 agentic runtime (103); 30 pre-merge
	// categories (257 checks) + 24 agentic pre-merge (103); 25 error-code
	// families (151 codes, each yielding a pre-merge check and a runtime
	// signal); plus the SRE failure-pattern additions (11 runtime signals,
	// 17 pre-merge checks) and 01.model-call-timeouts (pre-merge, added
	// 2026-11-14 for model calls without a timeout), and the 4 fallback
	// runtime signals that catch any database, cache, dependency or consumer
	// failure, and AR08.conversation-history-rejected (runtime, added
	// 2026-12-15 as the production side of the shared conversation memory
	// check), and R16.memory-corruption-crash and
	// R12.memory-corruption-after-deploy (runtime, added 2026-12-15). Only the
	// v1 subset carries
	// detection logic; the rest are catalogued as candidate or deferred and
	// are not scored.
	const catalogue = 264 + 4 + 378 + 151*2
	variants := 0
	for id := range set.Checks {
		base, ok := VariantBase(id)
		if !ok {
			continue
		}
		variants++
		if set.Checks[base] == nil {
			t.Errorf("%s varies %s, which is not in the catalogue", id, base)
		}
	}
	if st.Total != catalogue+variants {
		t.Errorf("total = %d, want %d catalogue checks + %d language variants", st.Total, catalogue, variants)
	}
	if st.ByTier[TierCommunity] != st.Total {
		t.Errorf("every catalogue check must be tier community; got %v", st.ByTier)
	}
	// Every scored check is implemented and ships its own examples
	// (rules/v1/pre-merge/<language>/<id>/tests or rules/v1/runtime/<id>/tests),
	// and the catalogue itself adds no logic.
	dirs := ruleDirs(t, filepath.Join(repoRoot(t), "rules", "v1"))
	for _, c := range set.Checks {
		if !c.Scored() {
			continue
		}
		dir, ok := dirs[c.ID]
		if !ok {
			t.Errorf("%s is scored but has no folder under rules/v1/pre-merge/<language>/ or rules/v1/runtime/", c.ID)
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "tests", "positive")); err != nil {
			t.Errorf("%s is scored but has no examples in %s", c.ID, dir)
		}
		if _, err := os.Stat(filepath.Join(dir, "tests", "negative")); err != nil {
			t.Errorf("%s is scored but has no negative examples", c.ID)
		}
	}
	if st.Scored == 0 {
		t.Error("expected implemented checks")
	}
}

func TestErrorCodeRowExpandsToPairedChecks(t *testing.T) {
	set, err := LoadPaths(filepath.Join(repoRoot(t), "rules", "v1", "error-codes.yaml"),
		filepath.Join(repoRoot(t), "rules", "v1", "runtime-signals.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	pm, ok := set.Checks["E01.http-429.pre-merge"]
	if !ok {
		t.Fatal("missing pre-merge half of E01.http-429")
	}
	if pm.Kind != KindPreMerge || pm.PairsWith[0] != "E01.http-429.runtime" {
		t.Fatalf("unexpected: %+v", pm)
	}
	if rt := set.Checks["E01.http-429.runtime"]; rt == nil || rt.Kind != KindRuntime {
		t.Fatal("missing runtime half")
	}
}

func TestDeeperFilesOverlayCatalogue(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "checks", "01.x"), 0o755)
	os.WriteFile(filepath.Join(dir, "catalogue.yaml"), []byte("kind: pre-merge\ndefaults: {status: candidate}\ncategories: [{id: \"01\", name: S}]\nchecks:\n  - {id: 01.x, category: \"01\", name: X}\n"), 0o644)
	// "checks/..." sorts before "catalogue.yaml" lexically; depth must win.
	os.WriteFile(filepath.Join(dir, "checks", "01.x", "check.yaml"), []byte("checks:\n  - id: 01.x\n    category: \"01\"\n    kind: pre-merge\n    status: active\n    detect: {analyzer: cel, target: call, condition: \"true\"}\n"), 0o644)
	set, err := LoadPaths(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := set.Checks["01.x"]
	if c.Status != StatusActive || c.Detect == nil || c.Name != "X" {
		t.Fatalf("overlay not applied: %+v", c)
	}
}

// ruleDirs maps each rule folder's name (its check id) to its path, under
// rules/v1/pre-merge/<language>/ and rules/v1/runtime/.
func ruleDirs(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, glob := range []string{"pre-merge/*/*", "runtime/*"} {
		ms, err := filepath.Glob(filepath.Join(root, glob))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ms {
			if fi, err := os.Stat(m); err == nil && fi.IsDir() {
				out[filepath.Base(m)] = m
			}
		}
	}
	return out
}

// The rules are laid out by kind and language: every folder sits under
// pre-merge/<language>/ (its check's kind is pre-merge and its first language
// names the folder, TypeScript with JavaScript) or runtime/ (kind runtime).
func TestRulesLayoutByKindAndLanguage(t *testing.T) {
	root := filepath.Join(repoRoot(t), "rules", "v1")
	if _, err := os.Stat(filepath.Join(root, "relpatterndetectors")); err == nil {
		t.Fatal("rules/v1/relpatterndetectors should be gone: rules live under pre-merge/<language>/ and runtime/")
	}
	dirs := ruleDirs(t, root)
	if len(dirs) == 0 {
		t.Fatal("no rule folders found")
	}
	set, err := LoadPaths(root)
	if err != nil {
		t.Fatal(err)
	}
	for id, dir := range dirs {
		c := set.Checks[id]
		if c == nil {
			t.Errorf("%s: folder name must be the check id", dir)
			continue
		}
		rel, _ := filepath.Rel(root, dir)
		parts := strings.Split(filepath.ToSlash(rel), "/")
		switch c.Kind {
		case KindRuntime:
			if parts[0] != "runtime" {
				t.Errorf("%s is a runtime signal but sits in %s", id, rel)
			}
		default:
			want := "python"
			if len(c.Scope.Languages) > 0 {
				want = c.Scope.Languages[0]
			}
			if want == "typescript" {
				want = "javascript"
			}
			if parts[0] != "pre-merge" || len(parts) != 3 || parts[1] != want {
				t.Errorf("%s is a %s pre-merge check but sits in %s", id, want, rel)
			}
		}
	}
}

func TestErrorCodeRowStatus(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "codes.yaml"), []byte(`
schema_version: 1
kind: error-code
defaults: {tier: community, status: candidate, languages: [python]}
codes:
  - {id: E01.http-499, family: E01, code: "HTTP 499", pre_merge: a, runtime: b, fix: c, impact: d}
  - {id: E07.mongo-11000, family: E07, code: "11000", pre_merge: a, runtime: b, fix: c, impact: d, status: deferred}
`), 0o644)
	set, err := LoadPaths(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s := set.Checks["E01.http-499.pre-merge"].Status; s != StatusCandidate {
		t.Errorf("default row status %q", s)
	}
	for _, id := range []string{"E07.mongo-11000.pre-merge", "E07.mongo-11000.runtime"} {
		if s := set.Checks[id].Status; s != StatusDeferred {
			t.Errorf("%s status %q, want deferred", id, s)
		}
	}
}
