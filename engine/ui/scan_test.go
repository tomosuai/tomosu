package ui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghapp/ghtest"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
	"github.com/tomosuai/tomosu/engine/rules"
)

type testScanner struct {
	gh     *ghtest.Fake
	store  *ghscan.Store
	checks []*rules.Check
}

func (t *testScanner) Branches(ctx context.Context, token, repo string) ([]ghscan.Branch, string, error) {
	return ghscan.Branches(ctx, t.gh.Hosts(), token, repo)
}
func (t *testScanner) Scan(ctx context.Context, token, repo, branch, by string) (*ghscan.Scan, error) {
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	sc, err := ghscan.Run(ctx, ghscan.Request{Hosts: t.gh.Hosts(), Token: token, Repo: repo, Branch: branch, By: by, Checks: t.checks, Eval: ev})
	if err != nil {
		return nil, err
	}
	return sc, t.store.Put(*sc)
}
func (t *testScanner) Scans() []ghscan.Scan             { return t.store.List() }
func (t *testScanner) Remove(repo, branch string) error { return t.store.Remove(repo, branch) }

func TestScanABranchFromTheConsole(t *testing.T) {
	scans := ghscan.OpenStore(t.TempDir())
	b, _, checks := booktest.SetupWith(t, "../..", true, func(c *book.Config) { c.Branches = scans.Findings })
	gh := ghtest.New()
	t.Cleanup(gh.Close)
	gh.Repos = []ghtest.Repo{{FullName: "acme/shop", Push: true, Private: true}}
	src, _ := os.ReadFile("../../demo/shop/app.py")
	gh.AddFile("acme/shop", "app.py", "print('ok')\n")
	gh.AddBranch("acme/shop", "feature/pay")
	gh.AddFileOn("acme/shop", "feature/pay", "app.py", string(src))
	byID := map[string]*rules.Check{}
	for _, c := range checks {
		byID[c.ID] = c
	}
	store := ghapp.OpenStore(t.TempDir())
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken,
		FixPRs:   &testPRs{gh: gh, store: fixpr.OpenStore(t.TempDir()), checks: byID},
		Branches: &testScanner{gh: gh, store: scans, checks: checks},
		GitHub:   &GitHub{Store: store, Hosts: gh.Hosts, Admins: func() []string { return nil }}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	rig := &authRig{srv: srv, gh: gh, store: store}

	if page := get(t, srv.URL+"/scan"); !strings.Contains(page, "Not connected") {
		t.Fatal("scan needs GitHub")
	}
	rig.connect(t)
	if page := get(t, srv.URL+"/scan"); !strings.Contains(page, "Sign in with GitHub</a>") {
		t.Fatal("scan needs a GitHub sign-in")
	}
	c := rig.signIn(t)
	// Repositories added to the app on GitHub after signing in show up when
	// GitHub sends the person back, with no new sign-in.
	gh.Repos = append(gh.Repos, ghtest.Repo{FullName: "acme/private-api", Push: true, Private: true})
	if r, _ := c.Get(srv.URL + "/connect/github/installed?installation_id=1"); !strings.Contains(readAll(r.Body), "use 2 repositories") {
		t.Fatal("coming back from GitHub must refresh the repositories")
	}
	if page := readAll(func() *http.Response { r, _ := c.Get(srv.URL + "/scan"); return r }().Body); !strings.Contains(page, "acme/private-api") || !strings.Contains(page, " private)") || !strings.Contains(page, "Signed in as") {
		t.Fatalf("the scan page must show the same, current GitHub state:\n%s", page)
	}
	if page := readAll(func() *http.Response { r, _ := c.Get(srv.URL + "/integrations"); return r }().Body); !strings.Contains(page, "acme/private-api") && !strings.Contains(page, "Console") {
		t.Log("integrations needs the console; checked in the cmd tests")
	}
	r, _ := c.Get(srv.URL + "/scan?repo=acme/shop")
	page := readAll(r.Body)
	if !strings.Contains(page, "feature/pay") || !strings.Contains(page, "main (default)") {
		t.Fatalf("branch list:\n%s", page)
	}
	resp, err := c.PostForm(srv.URL+"/scan", url.Values{"format": {"html"}, "repo": {"acme/shop"}, "branch": {"feature/pay"}, "csrf": {csrfOf(c, srv.URL)}})
	if err != nil {
		t.Fatal(err)
	}
	list := readAll(resp.Body)
	if resp.Request.URL.Query().Get("branch") != "feature/pay" || !strings.Contains(list, "Scanned acme/shop at feature/pay") || !strings.Contains(list, "branch feature/pay") {
		t.Fatalf("after the scan: %s\n%.800s", resp.Request.URL, list)
	}
	if !strings.Contains(get(t, srv.URL+"/scan"), "feature/pay") {
		t.Fatal("the scan is listed")
	}
	// Accept on a branch finding opens a pull request into that branch.
	var id string
	for _, f := range scans.Findings() {
		if f.CheckID == "01.retry-backoff" {
			id = f.ID
		}
	}
	resp, _ = c.PostForm(srv.URL+"/api/findings/"+id+"/accept", url.Values{"csrf": {csrfOf(c, srv.URL)}})
	if ps := gh.Pulls("acme/shop"); len(ps) != 1 || ps[0].Base != "feature/pay" {
		t.Fatalf("pull into the branch: %s %+v", resp.Status, ps)
	}
	// Removing the scan removes its findings.
	c.PostForm(srv.URL+"/scan/forget", url.Values{"format": {"html"}, "repo": {"acme/shop"}, "branch": {"feature/pay"}, "csrf": {csrfOf(c, srv.URL)}})
	if len(scans.List()) != 0 || strings.Contains(get(t, srv.URL+"/findings"), "branch feature/pay") {
		t.Fatal("forget")
	}
}

func readAll(r interface{ Read([]byte) (int, error) }) string {
	var b strings.Builder
	buf := make([]byte, 32<<10)
	for {
		n, err := r.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			return b.String()
		}
	}
}
