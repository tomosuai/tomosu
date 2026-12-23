// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ghscan_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/archmap"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghapp/ghtest"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/rules"
)

func TestScanABranchAndFixIt(t *testing.T) {
	gh := ghtest.New()
	defer gh.Close()
	gh.Repos = []ghtest.Repo{{FullName: "acme/shop", Push: true, Private: true}}
	src, _ := os.ReadFile("../../demo/shop/app.py")
	gh.AddFile("acme/shop", "app.py", "print('main is fine')\n")
	gh.AddBranch("acme/shop", "feature/pay")
	gh.AddFileOn("acme/shop", "feature/pay", "app.py", string(src))
	ctx := context.Background()
	tok, err := ghapp.NewClient(gh.Hosts()).Exchange(ctx, &ghapp.App{ClientID: "x"}, gh.Code(), "x")
	if err != nil {
		t.Fatal(err)
	}
	bs, def, err := ghscan.Branches(ctx, gh.Hosts(), tok.Access, "acme/shop")
	if err != nil || def != "main" || len(bs) != 2 || bs[0].Name != "main" {
		t.Fatalf("branches: %v %s %+v", err, def, bs)
	}
	set, err := rules.LoadPaths("../../rules")
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	// A temporary folder of its own: other packages' tests scan branches
	// at the same time and would otherwise show up in the count.
	t.Setenv("TMPDIR", t.TempDir())
	tmpBefore, _ := filepath.Glob(filepath.Join(os.TempDir(), "branch-scan-*"))
	sc, err := ghscan.Run(ctx, ghscan.Request{Hosts: gh.Hosts(), Token: tok.Access, Repo: "acme/shop", Branch: "feature/pay", By: "octo",
		Checks: set.Sorted(), RulesVersion: "test", Eval: ev})
	if err != nil {
		t.Fatal(err)
	}
	if sc.Files != 1 || sc.Commit != "head-feature/pay" || len(sc.Findings) == 0 {
		t.Fatalf("scan: files %d commit %s findings %d", sc.Files, sc.Commit, len(sc.Findings))
	}
	if len(sc.Indexed) != 1 || sc.Indexed[0].Lines == 0 || sc.Lines == 0 || len(sc.Languages) != 1 {
		t.Fatalf("the scan keeps what it indexed, file by file: %+v", sc.Indexed)
	}
	tmpAfter, _ := filepath.Glob(filepath.Join(os.TempDir(), "branch-scan-*"))
	if len(tmpAfter) > len(tmpBefore) {
		t.Fatal("the downloaded code must be deleted after the scan")
	}
	if _, err := os.Stat(filepath.Join(os.TempDir(), "escape.py")); err == nil {
		t.Fatal("an archive entry escaped the scan folder")
	}
	var fix *int
	for i, f := range sc.Findings {
		if f.Location.Branch != "feature/pay" || !strings.HasPrefix(f.ID, "fb-") || f.Severity == "" {
			t.Fatalf("finding %+v", f.Location)
		}
		if f.CheckID == "01.retry-backoff" && f.Fix.DropIn() {
			fix = &i
		}
	}
	if fix == nil {
		t.Fatal("expected a fixable finding on the branch")
	}
	st := ghscan.OpenStore(t.TempDir())
	st.Put(*sc)
	st.Put(*sc)
	if len(st.List()) != 1 || len(st.Findings()) != len(sc.Findings) {
		t.Fatal("putting the same scan twice is one row")
	}

	// Accepting a branch finding opens the pull request into that branch.
	f := sc.Findings[*fix]
	var check *rules.Check
	for _, c := range set.Sorted() {
		if c.ID == f.CheckID {
			check = c
		}
	}
	rec, err := fixpr.Open(ctx, fixpr.Request{Finding: f, Check: check, Eval: ev, Hosts: gh.Hosts(), Token: tok.Access, Login: "octo"})
	if err != nil {
		t.Fatal(err)
	}
	if ps := gh.Pulls("acme/shop"); len(ps) != 1 || ps[0].Base != "feature/pay" {
		t.Fatalf("pull: %+v (%+v)", ps, rec)
	}
	if main, _ := gh.File("acme/shop", "main", "app.py"); main != "print('main is fine')\n" {
		t.Fatal("main untouched")
	}
}

// Model assist reaches a branch scan through the Assist hook. It is given
// the findings, the index and the folder the code is still in, and what it
// returns is what the scan reports. Without it the scan is rules only.
func TestAssistHookSeesTheCodeBeforeItIsDeleted(t *testing.T) {
	gh := ghtest.New()
	defer gh.Close()
	gh.Repos = []ghtest.Repo{{FullName: "acme/shop", Push: true, Private: true}}
	src, _ := os.ReadFile("../../demo/shop/app.py")
	gh.AddFile("acme/shop", "app.py", string(src))
	ctx := context.Background()
	tok, err := ghapp.NewClient(gh.Hosts()).Exchange(ctx, &ghapp.App{ClientID: "x"}, gh.Code(), "x")
	if err != nil {
		t.Fatal(err)
	}
	set, err := rules.LoadPaths("../../rules")
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	req := ghscan.Request{Hosts: gh.Hosts(), Token: tok.Access, Repo: "acme/shop", Branch: "main", By: "octo",
		Checks: set.Sorted(), RulesVersion: "test", Eval: ev}

	plain, err := ghscan.Run(ctx, req)
	if err != nil || len(plain.Findings) == 0 {
		t.Fatalf("rules-only scan: %v, %d findings", err, len(plain.Findings))
	}

	var sawRoot string
	var sawFindings, sawFiles int
	req.Assist = func(_ context.Context, idx *indexer.Index, root string, arch *archmap.Map, fs []finding.Finding) ([]finding.Finding, string) {
		sawRoot, sawFindings, sawFiles = root, len(fs), len(idx.Files)
		// The code is still on disk while the hook runs: the model needs it.
		if _, err := os.Stat(filepath.Join(root, "app.py")); err != nil {
			t.Errorf("the source must still be there for the model: %v", err)
		}
		arch.Claims = []archmap.Claim{{Aspect: "reliability", Text: "x", Findings: []string{"model-1"}}}
		return append(fs, finding.Finding{ID: "model-1", CheckID: "ai.suggested"}), "model (test): 1 drafted"
	}
	withModel, err := ghscan.Run(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if sawRoot == "" || sawFiles == 0 || sawFindings != len(plain.Findings) {
		t.Errorf("hook saw root %q, %d files, %d findings; want the scan's own %d", sawRoot, sawFiles, sawFindings, len(plain.Findings))
	}
	if withModel.Model != "model (test): 1 drafted" {
		t.Errorf("the scan must record what the model did, got %q", withModel.Model)
	}
	if plain.Model != "" {
		t.Errorf("a rules-only scan must record no model line, got %q", plain.Model)
	}
	if len(withModel.Findings) != len(plain.Findings)+1 {
		t.Errorf("findings = %d, want the hook's extra one on top of %d", len(withModel.Findings), len(plain.Findings))
	}
	// What the hook adds is labelled with the branch like any other finding.
	last := withModel.Findings[len(withModel.Findings)-1]
	// A claim names the finding by the id the scan gives it.
	if a := withModel.Architecture; a == nil || len(a.Claims) != 1 || a.Claims[0].Findings[0] != last.ID {
		t.Errorf("the scan's architecture and its claims: %+v", a)
	}
	if last.Location.Branch != "main" {
		t.Errorf("a model finding must carry the branch, got %q", last.Location.Branch)
	}
	if _, err := os.Stat(sawRoot); !os.IsNotExist(err) {
		t.Errorf("the code must be deleted once the scan is done: %v", err)
	}
}
