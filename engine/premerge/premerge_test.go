// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package premerge

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/rules"
)

func check(id, target, cond string, status rules.Status) *rules.Check {
	return &rules.Check{ID: id, Category: "01", Kind: rules.KindPreMerge, Name: id, Version: 1, Status: status,
		Tier: rules.TierUnassigned, Scope: rules.Scope{Languages: []string{"python"}}, Weight: 0.8,
		Risk: "risk " + id, Remediation: rules.Remediation{Summary: "fix " + id},
		Detect: &rules.Detect{Analyzer: "cel", Target: target, Condition: cond}}
}

func write(t *testing.T, dir, rel, body string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, root string, checks []*rules.Check, o Options, io IndexOptions) *Result {
	t.Helper()
	idx, err := IndexRepo(context.Background(), root, io)
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	res, err := Evaluate(context.Background(), ev, checks, idx, o)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

const noTimeout = `site.callee == "requests.get" && !("timeout" in site.kwargs)`

func TestEvaluateFindsAndLabels(t *testing.T) {
	root := t.TempDir()
	write(t, root, "svc/api.py", "import requests\n\ndef f(u):\n    return requests.get(u)\n")
	write(t, root, "tests/test_api.py", "import requests\nrequests.get('x')\n")
	write(t, root, ".venv/lib/x.py", "import requests\nrequests.get('x')\n")
	write(t, root, "README.md", "requests.get(u)\n")
	res := run(t, root, []*rules.Check{check("01.t", "call", noTimeout, rules.StatusActive)}, Options{SourceRoot: root, RulesVersion: "v"}, IndexOptions{})
	if len(res.Findings) != 1 {
		t.Fatalf("findings %+v", res.Findings)
	}
	f := res.Findings[0]
	if f.Origin != finding.OriginPreMerge || f.Origin.Label() != "Pre-merge review" {
		t.Errorf("origin %s", f.Origin)
	}
	if f.Location.File != "svc/api.py" || f.Location.StartLine != 4 || f.Location.Symbol != "f" || f.RulesVersion != "v" {
		t.Errorf("location %+v", f.Location)
	}
	if f.Fix == nil || f.Fix.Before != "    return requests.get(u)" {
		t.Errorf("before %+v", f.Fix)
	}
	if res.Stats.TestFiles != 1 {
		t.Errorf("test files skipped %d", res.Stats.TestFiles)
	}
	// Including tests reports the test file too; .venv is never scanned.
	res = run(t, root, []*rules.Check{check("01.t", "call", noTimeout, rules.StatusActive)}, Options{IncludeTests: true}, IndexOptions{})
	if len(res.Findings) != 2 {
		t.Fatalf("with tests: %d findings", len(res.Findings))
	}
}

func TestStatusesAndScope(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.py", "import requests\nrequests.get(u)\n")
	checks := []*rules.Check{
		check("01.active", "call", noTimeout, rules.StatusActive),
		check("01.shadow", "call", noTimeout, rules.StatusShadow),
		check("01.candidate", "call", noTimeout, rules.StatusCandidate),
		check("01.retired", "call", noTimeout, rules.StatusRetired),
	}
	fw := check("01.fw", "call", noTimeout, rules.StatusActive)
	fw.Scope.Frameworks = []string{"httpx"}
	checks = append(checks, fw)
	res := run(t, root, checks, Options{}, IndexOptions{})
	if len(res.Findings) != 1 || res.Findings[0].CheckID != "01.active" {
		t.Fatalf("findings %+v", res.Findings)
	}
	if res.Stats.ShadowMatches["01.shadow"] != 1 {
		t.Errorf("shadow matches %v", res.Stats.ShadowMatches)
	}
}

func TestFindingIDsSurviveUnrelatedEdits(t *testing.T) {
	root := t.TempDir()
	c := []*rules.Check{check("01.t", "call", noTimeout, rules.StatusActive)}
	write(t, root, "a.py", "import requests\n\ndef f(u):\n    return requests.get(u)\n")
	before := run(t, root, c, Options{}, IndexOptions{Repo: "r"}).Findings[0]
	write(t, root, "a.py", "import requests\n# a comment\n\n\ndef f(u):\n    return requests.get(u)\n")
	after := run(t, root, c, Options{}, IndexOptions{Repo: "r"}).Findings[0]
	if before.ID != after.ID || before.Location.StartLine == after.Location.StartLine {
		t.Fatalf("id changed with line: %s@%d vs %s@%d", before.ID, before.Location.StartLine, after.ID, after.Location.StartLine)
	}
}

func TestCheckErrorsAreCountedNotFatal(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.py", "import requests\nrequests.get(u)\n")
	bad := check("01.bad", "call", `site.callee.size() > "x"`, rules.StatusActive)
	res := run(t, root, []*rules.Check{bad, check("01.t", "call", noTimeout, rules.StatusActive)}, Options{}, IndexOptions{})
	if len(res.Findings) != 1 || res.Stats.CheckErrors["01.bad"] == 0 {
		t.Fatalf("findings %v errors %v", res.Findings, res.Stats.CheckErrors)
	}
}

func TestParseUnifiedDiff(t *testing.T) {
	d := `diff --git a/a.py b/a.py
index 1..2 100644
--- a/a.py
+++ b/a.py
@@ -3,0 +4,2 @@ def f():
+    x = 1
+    y = 2
@@ -10 +12 @@
-old
+new
@@ -20,3 +21,0 @@
-gone
diff --git a/new.py b/new.py
new file mode 100644
--- /dev/null
+++ b/new.py
@@ -0,0 +1,3 @@
+a
diff --git a/del.py b/del.py
deleted file mode 100644
--- a/del.py
+++ /dev/null
`
	ch := ParseUnifiedDiff(d)
	if !ch.Touches("a.py", [2]int{5, 5}) || !ch.Touches("a.py", [2]int{12, 12}) || ch.Touches("a.py", [2]int{8, 11}) {
		t.Errorf("a.py ranges %v", ch["a.py"])
	}
	if !ch.Touches("new.py", [2]int{100, 100}) {
		t.Error("new file should be entirely changed")
	}
	if ch.HasFile("del.py") {
		t.Error("deleted file should not be listed")
	}
}

func TestGitChangesOnlyReportsTheBranch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	g := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	g("init", "-q", "-b", "main")
	write(t, root, "a.py", "import requests\nrequests.get(u)\n")
	g("add", ".")
	g("commit", "-qm", "base")
	g("checkout", "-qb", "feature")
	write(t, root, "a.py", "import requests\nrequests.get(u)\nrequests.get(v)\n")
	write(t, root, "b.py", "import requests\nrequests.get(w)\n") // untracked
	ch, err := GitChanges(root, "main")
	if err != nil {
		t.Fatal(err)
	}
	res := run(t, root, []*rules.Check{check("01.t", "call", noTimeout, rules.StatusActive)}, Options{Changed: ch}, IndexOptions{})
	got := map[string]int{}
	for _, f := range res.Findings {
		got[f.Location.File] = f.Location.StartLine
	}
	if len(res.Findings) != 2 || got["a.py"] != 3 || got["b.py"] != 2 {
		t.Fatalf("diff findings %v", got)
	}
}

func TestStripCredentials(t *testing.T) {
	for in, want := range map[string]string{
		"https://user:tok@github.com/o/r.git": "https://github.com/o/r.git",
		"https://github.com/o/r":              "https://github.com/o/r",
		"git@github.com:o/r.git":              "git@github.com:o/r.git",
	} {
		if got := stripCredentials(in); got != want {
			t.Errorf("%s -> %s, want %s", in, got, want)
		}
	}
}

// Checks can read the file's project facts: dependency versions and the
// runtime's minimum version, from the nearest manifest.
func TestProjectFactsReachChecks(t *testing.T) {
	root := t.TempDir()
	write(t, root, "svc/requirements.txt", "requests==2.31.0\n")
	write(t, root, "svc/pyproject.toml", "[project]\nrequires-python = \">=3.11\"\n")
	write(t, root, "svc/client.py", "import requests\n\n\ndef fetch(u):\n    return requests.get(u)\n")
	write(t, root, "other/client.py", "import requests\n\n\ndef fetch(u):\n    return requests.get(u)\n")
	c := check("01.versions", "call", noTimeout+` && code.deps["requests"] == "2.31.0" && code.runtime_major == 3 && code.runtime_minor >= 11`, rules.StatusActive)
	res := run(t, root, []*rules.Check{c}, Options{}, IndexOptions{})
	if len(res.Findings) != 1 || res.Findings[0].Location.File != "svc/client.py" {
		t.Fatalf("want one finding in svc/client.py, got %+v (errors %v)", res.Findings, res.Stats.CheckErrors)
	}
}

// Cross-function facts link calls across files, packages and languages, and
// a check can see through a helper: a retry loop in a route calls a helper
// in another module that makes the HTTP call.
func TestCrossFunctionFacts(t *testing.T) {
	root := t.TempDir()
	write(t, root, "shop/__init__.py", "")
	write(t, root, "shop/lib/clients.py", "import requests\ndef charge(order):\n    return requests.post('https://pay/charge', json=order)\ndef helper():\n    return charge({})\n")
	write(t, root, "shop/util.py", "import time\ndef go():\n    time.sleep(1)\n")
	write(t, root, "shop/app.py", "from fastapi import FastAPI\nfrom shop.lib.clients import charge\nfrom . import util\napp = FastAPI()\n@app.post('/checkout')\ndef checkout(o):\n    for i in range(3):\n        try:\n            return charge(o)\n        except Exception:\n            pass\n    util.go()\n")
	write(t, root, "web/db.ts", "export async function getUser(id: number) { return fetch('/u/' + id); }\n")
	write(t, root, "web/api.ts", "import { getUser } from './db';\nexport async function handler() { await getUser(1); }\n")
	write(t, root, "gosvc/go.mod", "module github.com/acme/gosvc\n\ngo 1.22\n")
	write(t, root, "gosvc/main.go", "package main\n\nimport \"github.com/acme/gosvc/internal/db\"\n\nfunc main() {\n\tdb.Get()\n\thelper()\n}\n")
	write(t, root, "gosvc/helper.go", "package main\n\nimport \"time\"\n\nfunc helper() { time.Sleep(1) }\n")
	write(t, root, "gosvc/internal/db/db.go", "package db\n\nimport \"net/http\"\n\nfunc Get() { http.Get(\"x\") }\n")
	write(t, root, "rs/src/main.rs", "mod db;\nfn main() { db::get(); }\n")
	write(t, root, "rs/src/db.rs", "pub fn get() { reqwest::blocking::get(\"x\"); }\n")
	idx, err := IndexRepo(context.Background(), root, IndexOptions{})
	if err != nil {
		t.Fatal(err)
	}
	type key struct {
		file string
		line int
	}
	calls := map[key]map[string]any{}
	fns := map[string]map[string]any{}
	for _, f := range idx.Files {
		for _, s := range f.Sites {
			switch s.Kind {
			case "call":
				calls[key{f.Path, s.Line}] = s.Facts
			case "function":
				fns[f.Path+":"+s.Facts["name"].(string)] = s.Facts
			}
		}
	}
	hasEffect := func(v any, e string) bool {
		for _, x := range v.([]any) {
			if x == e {
				return true
			}
		}
		return false
	}
	for _, c := range []struct {
		file   string
		line   int
		target string
		effect string
	}{
		{"shop/app.py", 9, "shop/lib/clients.py", "http"},
		{"shop/app.py", 12, "shop/util.py", "sleep"},
		{"web/api.ts", 2, "web/db.ts", "http"},
		{"gosvc/main.go", 6, "gosvc/internal/db/db.go", "http"},
		{"gosvc/main.go", 7, "gosvc/helper.go", "sleep"},
		{"rs/src/main.rs", 2, "rs/src/db.rs", "http"},
	} {
		f := calls[key{c.file, c.line}]
		tg, _ := f["target"].(map[string]any)
		if tg == nil || tg["file"] != c.target || !hasEffect(f["target_effects"], c.effect) {
			t.Errorf("%s:%d target = %v effects = %v", c.file, c.line, f["target"], f["target_effects"])
		}
	}
	co := fns["shop/app.py:checkout"]
	if !hasEffect(co["reaches_effects"], "http") || !hasEffect(co["reaches_effects"], "sleep") || co["reachable_from_route"] != true {
		t.Errorf("checkout = %v", co)
	}
	// The helper two hops away is on a route path.
	if fns["shop/lib/clients.py:charge"]["reachable_from_route"] != true {
		t.Errorf("charge not reachable from the route: %v", fns["shop/lib/clients.py:charge"])
	}
	if calls[key{"shop/lib/clients.py", 3}]["in_route_path"] != true {
		t.Error("requests.post in charge is not on a route path")
	}
	// A check sees through the helper.
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	c := check("22.retry-through-helper", "call", `site.loop_depth > 0 && has(site.target_effects) && "http" in site.target_effects`, rules.StatusActive)
	res, err := Evaluate(context.Background(), ev, []*rules.Check{c}, idx, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Findings) != 1 || res.Findings[0].Location.File != "shop/app.py" || res.Findings[0].Location.StartLine != 9 {
		t.Fatalf("findings = %+v", res.Findings)
	}
}

func TestHiddenProjectFoldersAreScannedToolFoldersAreNot(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{".claude/skills/x/scripts/run.py", ".github/scripts/ci.py", ".git/hooks/x.py", ".venv/lib/y.py", ".mypy_cache/z.py", "app.py"} {
		p := filepath.Join(root, filepath.FromSlash(f))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("x = 1\n"), 0o644)
	}
	got, err := listFiles(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, f := range got {
		have[f] = true
	}
	for _, want := range []string{".claude/skills/x/scripts/run.py", ".github/scripts/ci.py", "app.py"} {
		if !have[want] {
			t.Errorf("%s must be scanned", want)
		}
	}
	for _, skip := range []string{".git/hooks/x.py", ".venv/lib/y.py", ".mypy_cache/z.py"} {
		if have[skip] {
			t.Errorf("%s is a tool folder and must be skipped", skip)
		}
	}
}

// Review R4: a scan whose rule evaluation runs past its budget gives no
// result rather than part of one.
func TestScanBudget(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 50; i++ {
		write(t, root, fmt.Sprintf("svc/m%d.py", i), "import requests\n\ndef f(u):\n    return requests.get(u)\n")
	}
	idx, err := IndexRepo(context.Background(), root, IndexOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	checks := []*rules.Check{check("01.t", "call", noTimeout, rules.StatusActive)}
	if _, err := Evaluate(context.Background(), ev, checks, idx, Options{SourceRoot: root, Budget: time.Nanosecond}); err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("want a budget error, got %v", err)
	}
	if res, err := Evaluate(context.Background(), ev, checks, idx, Options{SourceRoot: root}); err != nil || len(res.Findings) != 50 {
		t.Fatalf("default budget: %v, %d findings", err, len(res.Findings))
	}
}
