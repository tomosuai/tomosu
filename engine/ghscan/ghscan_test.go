package ghscan_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghapp/ghtest"
	"github.com/tomosuai/tomosu/engine/ghscan"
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
	tmpBefore, _ := filepath.Glob(filepath.Join(os.TempDir(), "branch-scan-*"))
	sc, err := ghscan.Run(ctx, ghscan.Request{Hosts: gh.Hosts(), Token: tok.Access, Repo: "acme/shop", Branch: "feature/pay", By: "octo",
		Checks: set.Sorted(), RulesVersion: "test", Eval: ev})
	if err != nil {
		t.Fatal(err)
	}
	if sc.Files != 1 || sc.Commit != "head-feature/pay" || len(sc.Findings) == 0 {
		t.Fatalf("scan: files %d commit %s findings %d", sc.Files, sc.Commit, len(sc.Findings))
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
		t.Fatal("one scan per branch")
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
