// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"context"
	"github.com/tomosuai/tomosu/engine/internal/brand"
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
	progress []int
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
	return t.StartWith(ScanStart{Token: token, Repo: repo, Branch: branch, By: by, Assist: assist})
}
func (t *testScanner) StartWith(q ScanStart) error {
	t.assisted = q.Assist
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	h := t.gh.Hosts()
	if q.Hosts != nil {
		h = *q.Hosts
	}
	t.progress = nil
	sc, err := ghscan.Run(context.Background(), ghscan.Request{Hosts: h, Token: q.Token, Repo: q.Repo, Branch: q.Branch, By: q.By, Checks: t.checks, Eval: ev,
		Visibility: q.Visibility, Progress: func(stage string, pct int) { t.progress = append(t.progress, pct) }, Source: q.Source, Host: q.Host})
	if err != nil {
		return err
	}
	return t.store.Put(*sc)
}

func (t *testScanner) Running() []ghscan.Running { return t.running }
func (t *testScanner) Scans() []ghscan.Scan      { return t.store.List() }
func (t *testScanner) Remove(id string) error    { return t.store.Remove(id) }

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

	// Pre-Merge has no GitHub box of its own: one link to Connect, which
	// comes back here.
	if page := get(t, srv.URL+"/scan"); !strings.Contains(page, `href="/integrations?next=/scan#github">Connect GitHub</a>`) || strings.Contains(page, "data-ghstatus") {
		t.Fatal("scan sends people to Connect for their own repositories")
	}
	rig.connect(t)
	if page := get(t, srv.URL+"/scan"); !strings.Contains(page, "Show my repositories</a>") || strings.Contains(page, "data-ghstatus") {
		t.Fatal("connected but signed out, scan shows the repositories in one click")
	}
	c := rig.signIn(t)
	// Repositories added to the app on GitHub after signing in show up when
	// GitHub sends the person back, with no new sign-in.
	gh.Repos = append(gh.Repos, ghtest.Repo{FullName: "acme/private-api", Push: true, Private: true})
	if r, _ := c.Get(srv.URL + "/connect/github/installed?installation_id=1"); !strings.Contains(readAll(r.Body), "use 2 repositories") {
		t.Fatal("coming back from GitHub must refresh the repositories")
	}
	if page := readAll(func() *http.Response { r, _ := c.Get(srv.URL + "/scan"); return r }().Body); !strings.Contains(page, "acme/private-api") || !strings.Contains(page, "Signed in as <strong>octo</strong> · 2 repositories") {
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
	// Scan straight from the repository list, without choosing a branch:
	// the default branch.
	if r, _ := c.PostForm(srv.URL+"/scan", url.Values{"format": {"html"}, "repo": {"acme/shop"}, "csrf": {csrfOf(c, srv.URL)}}); r.Request.URL.Query().Get("branch") != "main" || r.Request.URL.Query().Get("done") != "started" {
		t.Fatalf("no branch chosen scans the default branch: %s", r.Request.URL)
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
	if len(scans.List()) != 1 || strings.Contains(get(t, srv.URL+"/findings"), "branch feature/pay") {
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
// Tomosu Intelligence follows Settings: there is no
// tick box. With the agent on, every scan uses it (assist=0 still asks for
// rules only); with it off, the page shows what is missed and links to
// Settings.
func TestScanUsesIntelligenceFromSettings(t *testing.T) {
	for _, tc := range []struct {
		name    string
		on      bool
		want    string
		notWant string
	}{
		{"model off", false, "Intelligence is off: scans use rules only", "Intelligence is off"},
		{"model on", true, "Scan this branch", "Intelligence is off"},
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
			if tc.on && strings.Contains(page, tc.notWant) {
				t.Errorf("scan page must not contain %q", tc.notWant)
			}
			if strings.Contains(page, `name="assist"`) {
				t.Error("the tick box is gone: Settings decides")
			}
			if !tc.on && !strings.Contains(page, `href="/settings#agent"`) {
				t.Error("the teaser must link to the setting")
			}

			form := url.Values{"format": {"html"}, "repo": {"acme/shop"}, "branch": {"main"}, "csrf": {csrfOf(c, srv.URL)}}
			if _, err := c.PostForm(srv.URL+"/scan", form); err != nil {
				t.Fatal(err)
			}
			if sc.assisted != tc.on {
				t.Errorf("a scan uses the model when Settings has it on: got %v, want %v", sc.assisted, tc.on)
			}
			form.Set("assist", "0")
			form.Set("csrf", csrfOf(c, srv.URL))
			if _, err := c.PostForm(srv.URL+"/scan", form); err != nil {
				t.Fatal(err)
			}
			if sc.assisted {
				t.Error("assist=0 asks for rules only")
			}
		})
	}
}

// A scan records whether the model ran, and the page says so, so a scan
// that went through the rules alone cannot be mistaken for one the model
// looked at. Scan again follows Settings.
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

	// A rules-only scan says so.
	if _, err := c.PostForm(srv.URL+"/scan", url.Values{"format": {"html"}, "repo": {"acme/shop"},
		"branch": {"main"}, "assist": {"0"}, "csrf": {csrfOf(c, srv.URL)}}); err != nil {
		t.Fatal(err)
	}
	r, _ := c.Get(srv.URL + "/scan")
	page := readAll(r.Body)
	if !strings.Contains(page, "rules only") {
		t.Errorf("a scan without the model must be labelled:\n%s", page)
	}
	if !strings.Contains(page, "Scan again, with "+brand.DisplayName+" Intelligence") {
		t.Error("Scan again follows Settings, which has the agent on")
	}
}

func TestScanAPublicRepository(t *testing.T) {
	scans := ghscan.OpenStore(t.TempDir())
	b, _, checks := booktest.SetupWith(t, "../..", true, func(c *book.Config) { c.Branches = scans.Findings })
	gh := ghtest.New()
	t.Cleanup(gh.Close)
	gh.Repos = []ghtest.Repo{{FullName: "octo/open"}, {FullName: "octo/secret", Private: true}}
	src, _ := os.ReadFile("../../demo/shop/app.py")
	gh.AddFile("octo/open", "app.py", string(src))
	gh.AddFile("octo/secret", "app.py", string(src))
	scanner := &testScanner{gh: gh, store: scans, checks: checks}
	// No GitHub App connected: public repositories need none.
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Branches: scanner,
		GitHub: &GitHub{Store: ghapp.OpenStore(t.TempDir()), Hosts: gh.Hosts, Admins: func() []string { return nil }}})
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
	// Scan a public repository comes after Scanned branches.
	if a, b := strings.Index(page, `id="scanned"`), strings.Index(page, `id="public"`); a < 0 || b < a {
		t.Error("Scan a public repository is placed after Scanned branches")
	}
	if page := readAll(func() *http.Response { r, _ := c.Get(srv.URL + "/scan?public=octo/secret"); return r }().Body); !strings.Contains(page, "has no public repository octo/secret") {
		t.Fatal("a private repository must not be scanned as public")
	}
	// Visitors who cannot make changes cannot scan.
	if r, _ := browser().PostForm(srv.URL+"/scan", url.Values{"public": {"1"}, "repo": {"octo/open"}}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a visitor must not start scans: %s", r.Status)
	}
	r, err := c.PostForm(srv.URL+"/scan", url.Values{"public": {"1"}, "repo": {"octo/open"}, "branch": {""}, "csrf": {csrfOf(c, srv.URL)}})
	if err != nil || r.StatusCode != http.StatusAccepted {
		t.Fatalf("start: %v %v", err, r.Status)
	}
	sc := scans.List()
	if len(sc) != 1 || sc[0].Visibility != "public" || sc[0].Branch != "main" || len(sc[0].Findings) == 0 {
		t.Fatalf("stored: %+v", sc)
	}
	// It reported its progress as it went, never going backwards.
	if n := len(scanner.progress); n < 4 || scanner.progress[n-1] != 97 {
		t.Fatalf("progress: %v", scanner.progress)
	}
	for i := 1; i < len(scanner.progress); i++ {
		if scanner.progress[i] < scanner.progress[i-1] {
			t.Fatalf("progress went backwards: %v", scanner.progress)
		}
	}
	page = readAll(func() *http.Response { r, _ := c.Get(srv.URL + "/scan"); return r }().Body)
	if !strings.Contains(page, `<span class="sub">Public</span>`) || !strings.Contains(page, `name="public" value="1"`) {
		t.Fatal("the public scan must be listed with its type, and rescan publicly")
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
