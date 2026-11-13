package premerge

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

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
