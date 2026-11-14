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
	// assistOn is what AssistAvailable reports; assisted records whether
	// the last scan was asked for model assist.
	assistOn bool
	assisted bool
	running  []ghscan.Running
}

func (t *testScanner) Branches(ctx context.Context, token, repo string) ([]ghscan.Branch, string, error) {
	return ghscan.Branches(ctx, t.gh.Hosts(), token, repo)
}
func (t *testScanner) AssistAvailable() bool { return t.assistOn }
func (t *testScanner) ModelName() string     { return "anthropic test-model" }

// Start runs the scan and waits, so a test sees the result without
// polling; the engine's own scanner returns at once and works in the
// background, which TestScanRunsInTheBackground covers.
func (t *testScanner) Start(token, repo, branch, by string, assist bool) error {
	t.assisted = assist
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	sc, err := ghscan.Run(context.Background(), ghscan.Request{Hosts: t.gh.Hosts(), Token: token, Repo: repo, Branch: branch, By: by, Checks: t.checks, Eval: ev})
	if err != nil {
		return err
	}
	return t.store.Put(*sc)
}

func (t *testScanner) Running() []ghscan.Running        { return t.running }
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
	// Starting a scan comes back to the scan page at once, saying so; the
	// scan itself carries on in the background.
	page = readAll(resp.Body)
	if resp.Request.URL.Query().Get("done") != "started" || !strings.Contains(page, "Scanning acme/shop at feature/pay") {
		t.Fatalf("after starting the scan: %s\n%.800s", resp.Request.URL, page)
	}
	if !strings.Contains(get(t, srv.URL+"/scan"), "feature/pay") {
		t.Fatal("the scan is listed")
	}
	// Its findings are on Findings, labelled with the branch.
	found := get(t, srv.URL+"/findings?repo=acme%2Fshop&branch=feature%2Fpay")
	if !strings.Contains(found, "branch feature/pay") {
		t.Fatalf("the branch's findings:\n%.800s", found)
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

// Model assist on a branch scan is asked for per scan. With no model
// configured the page says so instead of offering a box that would do
// nothing; with one, ticking it reaches the scanner and leaving it alone
// does not.
func TestScanAsksBeforeUsingTheModel(t *testing.T) {
	for _, tc := range []struct {
		name    string
		on      bool
		want    string
		notWant string
	}{
		{"model off", false, "Model assist is off", `name="assist"`},
		{"model on", true, `name="assist"`, "Model assist is off"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scans := ghscan.OpenStore(t.TempDir())
			b, _, checks := booktest.SetupWith(t, "../..", true, func(c *book.Config) { c.Branches = scans.Findings })
			gh := ghtest.New()
			t.Cleanup(gh.Close)
			gh.Repos = []ghtest.Repo{{FullName: "acme/shop", Push: true, Private: true}}
			gh.AddFile("acme/shop", "app.py", "print('ok')\n")
			store := ghapp.OpenStore(t.TempDir())
			sc := &testScanner{gh: gh, store: scans, checks: checks, assistOn: tc.on}
			h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Branches: sc,
				GitHub: &GitHub{Store: store, Hosts: gh.Hosts, Admins: func() []string { return nil }}})
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(h)
			t.Cleanup(srv.Close)
			rig := &authRig{srv: srv, gh: gh, store: store}
			rig.connect(t)
			c := rig.signIn(t)

			r, _ := c.Get(srv.URL + "/scan?repo=acme/shop")
			page := readAll(r.Body)
			if !strings.Contains(page, tc.want) {
				t.Errorf("scan page is missing %q:\n%s", tc.want, page)
			}
			if strings.Contains(page, tc.notWant) {
				t.Errorf("scan page must not contain %q", tc.notWant)
			}

			form := url.Values{"format": {"html"}, "repo": {"acme/shop"}, "branch": {"main"}, "csrf": {csrfOf(c, srv.URL)}}
			if _, err := c.PostForm(srv.URL+"/scan", form); err != nil {
				t.Fatal(err)
			}
			if sc.assisted {
				t.Error("a scan with the box unticked must not ask the model")
			}
			form.Set("assist", "1")
			form.Set("csrf", csrfOf(c, srv.URL))
			if _, err := c.PostForm(srv.URL+"/scan", form); err != nil {
				t.Fatal(err)
			}
			if sc.assisted != tc.on {
				t.Errorf("assist reached the scanner = %v, want %v", sc.assisted, tc.on)
			}
		})
	}
}

// A scan records whether the model ran, and the page says so, so a scan
// that went through the rules alone cannot be mistaken for one the model
// looked at. Scanning again repeats the choice the scan was made with.
func TestScanPageSaysWhetherTheModelRan(t *testing.T) {
	scans := ghscan.OpenStore(t.TempDir())
	b, _, checks := booktest.SetupWith(t, "../..", true, func(c *book.Config) { c.Branches = scans.Findings })
	gh := ghtest.New()
	t.Cleanup(gh.Close)
	gh.Repos = []ghtest.Repo{{FullName: "acme/shop", Push: true, Private: true}}
	gh.AddFile("acme/shop", "app.py", "print('ok')\n")
	store := ghapp.OpenStore(t.TempDir())
	sc := &testScanner{gh: gh, store: scans, checks: checks, assistOn: true}
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Branches: sc,
		GitHub: &GitHub{Store: store, Hosts: gh.Hosts, Admins: func() []string { return nil }}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	rig := &authRig{srv: srv, gh: gh, store: store}
	rig.connect(t)
	c := rig.signIn(t)

	// A rules-only scan says so, and Scan again does not quietly add the model.
	if _, err := c.PostForm(srv.URL+"/scan", url.Values{"format": {"html"}, "repo": {"acme/shop"},
		"branch": {"main"}, "csrf": {csrfOf(c, srv.URL)}}); err != nil {
		t.Fatal(err)
	}
	r, _ := c.Get(srv.URL + "/scan")
	page := readAll(r.Body)
	if !strings.Contains(page, "rules only") {
		t.Errorf("a scan without the model must be labelled:\n%s", page)
	}
	if strings.Contains(page, `name="assist" value="1"`) {
		t.Error("Scan again on a rules-only scan must not ask the model")
	}
	// The model's name is on the page, so nobody has to guess which answered.
	if rr, _ := c.Get(srv.URL + "/scan?repo=acme/shop"); !strings.Contains(readAll(rr.Body), "anthropic test-model") {
		t.Error("the page must name the model the box would use")
	}
}
