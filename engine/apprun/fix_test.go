// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package apprun

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/finding"
)

func TestPlanFixesNeverTouchesWorkflows(t *testing.T) {
	dir := t.TempDir()
	fix := &finding.Fix{Kind: finding.FixTemplate, Patch: "+x", Edits: []finding.TextEdit{{Line: 1, Col: 1, Text: "x"}}}
	var fs []finding.Finding
	for i, p := range []string{".github/workflows/ci.py", "./.github/workflows/x/a.py", ".GitHub/Workflows/b.py"} {
		fs = append(fs, finding.Finding{ID: fmt.Sprintf("f-%d", i), Fix: fix, Location: finding.Location{File: p, StartLine: 1}})
	}
	plan := PlanFixes(context.Background(), Git{Root: dir}, dir, "HEAD", fs)
	if len(plan.Files) != 0 || len(plan.Refused) != 3 || !strings.Contains(plan.Refused[0], ".github/workflows") {
		t.Fatalf("plan: %+v", plan)
	}
}

func TestPlanFixesAppliesDropInFixesOnly(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "svc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "svc", "a.py"), []byte("call(u)\ncall(v)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fix := func(line int) *finding.Fix {
		return &finding.Fix{Kind: finding.FixTemplate, Patch: "+timeout", Edits: []finding.TextEdit{{Line: line, Col: 7, Text: ", timeout=5"}}}
	}
	at := func(id, file string, f *finding.Fix) finding.Finding {
		return finding.Finding{ID: id, Fix: f, Location: finding.Location{File: file, StartLine: 1}}
	}
	plan := PlanFixes(context.Background(), Git{Root: dir}, dir, "HEAD", []finding.Finding{
		at("f-000000000001", "svc/a.py", fix(1)),
		at("f-000000000002", "svc/a.py", fix(2)),
		at("f-000000000003", "svc/a.py", &finding.Fix{Kind: finding.FixTemplate}), // guidance only
		at("f-000000000004", "../outside.py", fix(1)),
		at("f-000000000005", "svc/missing.py", fix(1)),
		at("f-000000000006", "svc/a.py", nil),
	})
	if len(plan.Files) != 1 || plan.Files[0].Path != "svc/a.py" || plan.Files[0].Mode != "100644" ||
		string(plan.Files[0].Content) != "call(u, timeout=5)\ncall(v, timeout=5)\n" {
		t.Fatalf("files: %+v", plan.Files)
	}
	if len(plan.Applied) != 2 {
		t.Errorf("applied: %+v", plan.Applied)
	}
	refused := strings.Join(plan.Refused, "\n")
	for _, want := range []string{"`f-000000000003`: no drop-in fix", "`f-000000000004`: outside the repository",
		"`f-000000000005`: could not be read", "`f-000000000006`: no drop-in fix"} {
		if !strings.Contains(refused, want) {
			t.Errorf("no %q in\n%s", want, refused)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "svc", "a.py")); string(b) != "call(u)\ncall(v)\n" {
		t.Errorf("the checkout was written: %q", b)
	}
}

func TestFixText(t *testing.T) {
	pr := &Pull{Number: 7}
	f := finding.Finding{ID: "f-000000000001", CheckID: "py.timeout", Risk: "Hangs.\n", Fix: &finding.Fix{Guidance: "Pass a timeout."},
		Location: finding.Location{File: "svc/a.py", StartLine: 3}}
	name := func(id string) string { return map[string]string{"py.timeout": "HTTP call without a timeout"}[id] }
	title, body := FixText("Tomosu", pr, Dispatch{RequestedBy: "octocat"}, FixPlan{Applied: []finding.Finding{f}, Refused: []string{"`f-2`: no drop-in fix"}}, name)
	if title != "Tomosu fix: HTTP call without a timeout in svc/a.py" {
		t.Errorf("title %q", title)
	}
	for _, want := range []string{"- `f-000000000001` **HTTP call without a timeout** at `svc/a.py:3`: Hangs. Fix: Pass a timeout.\n",
		"Left out: `f-2`: no drop-in fix.", "Requested by @octocat on #7.", "Tomosu never merges"} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in\n%s", want, body)
		}
	}
	title, body = FixText("Tomosu", pr, Dispatch{}, FixPlan{Applied: []finding.Finding{f, f}}, nil)
	if title != "Tomosu fixes for #7" || !strings.Contains(body, "Requested on #7.") || !strings.Contains(body, "**py.timeout**") {
		t.Errorf("%q\n%s", title, body)
	}
}

func TestGitWorktreesAndDiffs(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	ctx := context.Background()
	root := t.TempDir()
	g := Git{Root: root}
	run := func(args ...string) string {
		t.Helper()
		out, err := g.Run(ctx, root, []string{"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.test", "GIT_COMMITTER_NAME=t",
			"GIT_COMMITTER_EMAIL=t@example.test"}, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(root, "a.py"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	write("one\n")
	run("add", ".")
	run("commit", "-q", "-m", "one")
	first := run("rev-parse", "HEAD")
	write("one\ntwo\n")
	run("commit", "-q", "-am", "two")
	second := run("rev-parse", "HEAD")

	// At HEAD: the checkout itself.
	if dir, done, err := g.CheckoutAt(ctx, second, ""); err != nil || dir != root {
		t.Fatalf("at HEAD: %q %v", dir, err)
	} else {
		done()
	}
	// Elsewhere: a worktree, removed by done.
	dir, done, err := g.CheckoutAt(ctx, first, "")
	if err != nil || dir == root {
		t.Fatalf("worktree: %q %v", dir, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.py")); string(b) != "one\n" {
		t.Errorf("worktree content %q", b)
	}
	done()
	if _, err := os.Stat(dir); !os.IsNotExist(err) || strings.Count(run("worktree", "list"), "\n") != 0 {
		t.Errorf("the worktree was left: %v\n%s", err, run("worktree", "list"))
	}
	if mb, err := g.MergeBase(ctx, first, second); err != nil || mb != first {
		t.Errorf("merge base %q %v", mb, err)
	}
	ch, err := g.Changed(ctx, first, second)
	if err != nil || !ch.Touches("a.py", [2]int{2, 2}) || ch.Touches("a.py", [2]int{1, 1}) {
		t.Errorf("changed lines: %+v %v", ch, err)
	}
	if tree, err := g.Tree(ctx, second); err != nil || len(tree) != 40 {
		t.Errorf("tree %q %v", tree, err)
	}
	// A commit that is not there, with no remote to fetch it from.
	if err := g.EnsureCommit(ctx, strings.Repeat("0", 40), "refs/heads/nope"); err == nil || !strings.Contains(err.Error(), "could not be fetched") {
		t.Errorf("missing commit: %v", err)
	}
	if env := strings.Join(FetchAuth("", "tok"), "\n"); !strings.Contains(env, "http.https://github.com/.extraheader") || strings.Contains(env, "tok\n") {
		t.Errorf("fetch auth %q", env)
	}
}
