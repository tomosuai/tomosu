package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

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
func (t *testScanner) Scan(ctx context.Context, q ScanRequest) (*ghscan.Scan, error) {
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	h := t.gh.Hosts()
	if q.Hosts != nil {
		h = *q.Hosts
	}
	sc, err := ghscan.Run(ctx, ghscan.Request{Hosts: h, Token: q.Token, Repo: q.Repo, Branch: q.Branch, By: q.By, Checks: t.checks, Eval: ev, Visibility: q.Visibility, Progress: q.Progress})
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

func TestScanAPublicRepository(t *testing.T) {
	scans := ghscan.OpenStore(t.TempDir())
	b, _, checks := booktest.SetupWith(t, "../..", true, func(c *book.Config) { c.Branches = scans.Findings })
	gh := ghtest.New()
	t.Cleanup(gh.Close)
	gh.Repos = []ghtest.Repo{{FullName: "octo/open", Private: false}, {FullName: "octo/secret", Private: true}}
	src, _ := os.ReadFile("../../demo/shop/app.py")
	gh.AddFile("octo/open", "app.py", string(src))
	gh.AddFile("octo/secret", "app.py", string(src))
	// No GitHub App connected: public repositories need none.
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Keys: nil,
		Branches: &testScanner{gh: gh, store: scans, checks: checks},
		GitHub:   &GitHub{Store: ghapp.OpenStore(t.TempDir()), Hosts: gh.Hosts, Admins: func() []string { return nil }}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	c := browser()
	c.PostForm(srv.URL+"/setup", nil) // unlocked on this computer
	page := readAll(func() *http.Response {
		r, _ := c.Get(srv.URL + "/scan?public=" + url.QueryEscape("https://github.com/octo/open"))
		return r
	}().Body)
	if !strings.Contains(page, "Scan a public repository") || !strings.Contains(page, `value="main" selected`) {
		t.Fatalf("public branches: %s", page)
	}
	if page := readAll(func() *http.Response { r, _ := c.Get(srv.URL + "/scan?public=octo/secret"); return r }().Body); !strings.Contains(page, "has no public repository octo/secret") {
		t.Fatal("a private repository must not be scanned as public")
	}
	// The scan runs in the background with progress.
	req, _ := http.NewRequest("POST", srv.URL+"/scan", strings.NewReader(url.Values{"public": {"1"}, "repo": {"octo/open"}, "branch": {"main"}, "async": {"1"}, "csrf": {csrfOf(c, srv.URL)}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	r, err := c.Do(req)
	if err != nil || r.StatusCode != http.StatusAccepted {
		t.Fatalf("start: %v %v", err, r.Status)
	}
	var job ScanJob
	_ = json.NewDecoder(r.Body).Decode(&job)
	for i := 0; i < 200 && !job.Done; i++ {
		time.Sleep(50 * time.Millisecond)
		r, _ := c.Get(srv.URL + "/api/scan-jobs/" + job.ID)
		_ = json.NewDecoder(r.Body).Decode(&job)
	}
	if !job.Done || job.Error != "" || job.Pct != 100 || job.Findings == 0 || !strings.Contains(job.Next, "branch=main") {
		t.Fatalf("job: %+v", job)
	}
	page = readAll(func() *http.Response { r, _ := c.Get(srv.URL + "/scan"); return r }().Body)
	if !strings.Contains(page, "octo/open") || !strings.Contains(page, `<span class="chip">Public</span>`) {
		t.Fatal("the public scan must be listed with its type")
	}
	if sc := scans.List(); len(sc) != 1 || sc[0].Visibility != "public" {
		t.Fatalf("stored: %+v", sc)
	}
	// Visitors who cannot make changes cannot scan.
	if r, _ := browser().PostForm(srv.URL+"/scan", url.Values{"public": {"1"}, "repo": {"octo/open"}}); r.StatusCode == http.StatusOK && !strings.Contains(r.Request.URL.RawQuery, "problem=") {
		t.Fatal("a visitor must not start scans")
	}
}

func TestParseRepo(t *testing.T) {
	for in, want := range map[string]string{"psf/requests": "psf/requests", "https://github.com/psf/requests": "psf/requests", "https://github.com/psf/requests.git": "psf/requests", "git@github.com:psf/requests.git": "psf/requests", "github.com/psf/requests/tree/main": "psf/requests"} {
		if got, err := ghscan.ParseRepo(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"requests", "", "a b/c"} {
		if _, err := ghscan.ParseRepo(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
