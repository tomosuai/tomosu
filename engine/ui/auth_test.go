package ui

import (
	"context"
	"encoding/json"
	"github.com/tomosuai/tomosu/engine/accesskeys"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghapp/ghtest"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
	"github.com/tomosuai/tomosu/engine/rules"
)

type authRig struct {
	srv    *httptest.Server
	gh     *ghtest.Fake
	store  *ghapp.Store
	mu     sync.Mutex
	admins []string
	events []string
}

func newAuthRig(t *testing.T) *authRig {
	t.Helper()
	b, _, _ := booktest.Setup(t, "../..", true)
	rig := &authRig{gh: ghtest.New(), store: ghapp.OpenStore(t.TempDir())}
	t.Cleanup(rig.gh.Close)
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Keys: accesskeys.Open(t.TempDir()), GitHub: &GitHub{
		Store:  rig.store,
		Hosts:  rig.gh.Hosts,
		Admins: func() []string { rig.mu.Lock(); defer rig.mu.Unlock(); return rig.admins },
		OnEvent: func(kind, actor, detail string) {
			rig.mu.Lock()
			rig.events = append(rig.events, kind+" "+actor+" "+detail)
			rig.mu.Unlock()
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	rig.srv = httptest.NewServer(h)
	t.Cleanup(rig.srv.Close)
	return rig
}

func browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

func (rig *authRig) connect(t *testing.T) {
	t.Helper()
	c := browser()
	resp, err := c.PostForm(rig.srv.URL+"/connect/github/start", url.Values{"token": {testToken}})
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(page), rig.gh.URL+"/settings/apps/new?state=") {
		t.Fatalf("the continue page must post to GitHub: %s", page)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "form-action 'self' "+rig.gh.URL) {
		t.Fatalf("CSP must allow posting to GitHub: %s", csp)
	}
	action := between(string(page), `action="`, `"`)
	manifest := between(string(page), `name="manifest" value="`, `"`)
	manifest = htmlUnescape(manifest)
	var m ghapp.Manifest
	if err := json.Unmarshal([]byte(manifest), &m); err != nil {
		t.Fatalf("manifest: %v (%s)", err, manifest)
	}
	if m.Public || m.HookAttributes != nil || m.DefaultPermissions["contents"] != "write" || m.DefaultPermissions["pull_requests"] != "write" {
		t.Fatalf("the app must be private, without a webhook, with contents and pull request write: %+v", m)
	}
	// The browser submits the form to GitHub, which comes back with a code.
	resp, err = c.PostForm(htmlUnescape(action), url.Values{"manifest": {manifest}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !strings.HasSuffix(resp.Request.URL.Path, "/apps/tomosu-test/installations/new") {
		t.Fatalf("after creating the app the user chooses repositories, got %s", resp.Request.URL)
	}
	if a := rig.store.App(); a == nil || a.ClientID != "Iv1.fake" || a.Owner != "acme" {
		t.Fatalf("app not kept: %+v", a)
	}
}

func (rig *authRig) signIn(t *testing.T) *http.Client {
	t.Helper()
	c := browser()
	resp, err := c.Get(rig.srv.URL + "/auth/github/login?next=/dashboard")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Request.URL.Path != "/dashboard" {
		t.Fatalf("sign-in should end on the page asked for, got %s", resp.Request.URL)
	}
	return c
}

func csrfOf(c *http.Client, u string) string {
	pu, _ := url.Parse(u)
	for _, k := range c.Jar.Cookies(pu) {
		if k.Name == csrfCookie {
			return k.Value
		}
	}
	return ""
}

func between(s, a, b string) string {
	i := strings.Index(s, a)
	if i < 0 {
		return ""
	}
	s = s[i+len(a):]
	j := strings.Index(s, b)
	if j < 0 {
		return ""
	}
	return s[:j]
}

func htmlUnescape(s string) string {
	return strings.NewReplacer("&#34;", `"`, "&quot;", `"`, "&amp;", "&", "&lt;", "<", "&gt;", ">", "&#39;", "'", "&#43;", "+").Replace(s)
}

func TestConnectNeedsTheStartupKey(t *testing.T) {
	rig := newAuthRig(t)
	resp, err := browser().PostForm(rig.srv.URL+"/connect/github/start", url.Values{"token": {"wrong-token-000000000"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Request.URL.Query().Get("problem") == "" || rig.gh.Calls["/api/v3/app-manifests/manifest-code/conversions"] != 0 {
		t.Fatalf("connect without the key must be refused, got %s", resp.Request.URL)
	}
	// An unknown state is refused too: nobody can push their own app in.
	resp, _ = browser().Get(rig.srv.URL + "/connect/github/created?code=x&state=forged")
	if resp.Request.URL.Query().Get("problem") == "" || rig.store.App() != nil {
		t.Fatal("a forged callback must not save an app")
	}
}

func TestSignInAndScopes(t *testing.T) {
	rig := newAuthRig(t)
	id := findingID(t, rig.srv, "01.retry-backoff", "checkout")
	rig.connect(t)

	// Not signed in: the token-free change is refused with a sign-in hint.
	resp, _ := http.PostForm(rig.srv.URL+"/api/findings/"+id+"/accept", nil)
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(b), "sign in with GitHub") {
		t.Fatalf("not signed in: %s %s", resp.Status, b)
	}
	// The machine key keeps working for CI and scripts.
	resp, _ = http.PostForm(rig.srv.URL+"/api/findings/"+id+"/accept", url.Values{"token": {testToken}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("machine key: %s", resp.Status)
	}

	c := rig.signIn(t)
	var me map[string]any
	r, _ := c.Get(rig.srv.URL + "/api/auth/me")
	json.NewDecoder(r.Body).Decode(&me)
	r.Body.Close()
	if me["user"] != "octo" || me["signed_in"] != true || me["admin"] != true {
		t.Fatalf("me: %v", me)
	}

	rid := findingID(t, rig.srv, "24.expiry-stampede", "top_products")
	// Without the CSRF value a signed-in change is refused.
	resp, _ = c.PostForm(rig.srv.URL+"/api/findings/"+rid+"/reject", url.Values{"reason": {"false-positive"}})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing CSRF must be refused: %s", resp.Status)
	}
	resp, _ = c.PostForm(rig.srv.URL+"/api/findings/"+rid+"/reject", url.Values{"reason": {"false-positive"}, "csrf": {csrfOf(c, rig.srv.URL)}})
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("signed-in reject: %s %s", resp.Status, b)
	}

	// With an admin list that does not name octo, octo can still act on
	// findings (push access) but cannot change settings.
	rig.mu.Lock()
	rig.admins = []string{"someone-else"}
	rig.mu.Unlock()
	resp, _ = c.PostForm(rig.srv.URL+"/connect/github/disconnect", url.Values{"csrf": {csrfOf(c, rig.srv.URL)}})
	if resp.Request.URL.Query().Get("problem") == "" || rig.store.App() == nil {
		t.Fatalf("a non-admin must not disconnect: %s", resp.Request.URL)
	}
	rig.mu.Lock()
	rig.admins = []string{"@OCTO"}
	rig.mu.Unlock()
	resp, _ = c.PostForm(rig.srv.URL+"/connect/github/disconnect", url.Values{"csrf": {csrfOf(c, rig.srv.URL)}})
	if resp.Request.URL.Query().Get("done") == "" || rig.store.App() != nil {
		t.Fatalf("an admin disconnects: %s", resp.Request.URL)
	}
	rig.mu.Lock()
	ev := strings.Join(rig.events, "\n")
	rig.mu.Unlock()
	for _, want := range []string{"connected app tomosu-test", "octo signed in with GitHub", "octo disconnected"} {
		if !strings.Contains(ev, want) {
			t.Fatalf("operations log misses %q:\n%s", want, ev)
		}
	}
}

func TestNoWriteAccessNoChange(t *testing.T) {
	rig := newAuthRig(t)
	// octo can push elsewhere (so counts as an admin here), but can only
	// read demo/shop, the repository of this finding: GitHub decides.
	rig.gh.Repos = []ghtest.Repo{{FullName: "acme/other", Push: true}, {FullName: "demo/shop"}}
	id := findingID(t, rig.srv, "01.retry-backoff", "checkout")
	rig.connect(t)
	c := rig.signIn(t)
	resp, _ := c.PostForm(rig.srv.URL+"/api/findings/"+id+"/accept", url.Values{"csrf": {csrfOf(c, rig.srv.URL)}})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("read-only user must not accept: %s", resp.Status)
	}
	b, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(b), "no write access to demo/shop") {
		t.Fatalf("the refusal names the repository: %s", b)
	}
}

// evaluatorForTest is a fresh evaluator with the default limits.
func evaluatorForTest() *rules.Evaluator {
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	return ev
}

// testPRs opens fix pull requests with the real fixpr package.
type testPRs struct {
	gh     *ghtest.Fake
	store  *fixpr.Store
	checks map[string]*rules.Check
}

func (p *testPRs) Open(ctx context.Context, it *book.Item, token, login, link string) (*fixpr.Record, error) {
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	rec, err := fixpr.Open(ctx, fixpr.Request{Finding: it.Finding, Check: p.checks[it.CheckID], Eval: ev, Hosts: p.gh.Hosts(), Token: token, Login: login, Link: link})
	if err == nil {
		_, err = p.store.Put(*rec)
	}
	return rec, err
}

// OpenBatch opens one pull request for several accepted findings, with the
// real fixpr package against the fake GitHub.
func (p *testPRs) OpenBatch(ctx context.Context, items []*book.Item, token, login string, link func(id string) string) (*fixpr.BatchResult, error) {
	var rs []fixpr.Request
	for _, it := range items {
		l := ""
		if link != nil {
			l = link(it.ID)
		}
		rs = append(rs, fixpr.Request{Finding: it.Finding, Check: p.checks[it.CheckID], Eval: evaluatorForTest(), Hosts: p.gh.Hosts(),
			Token: token, Login: login, Link: l})
	}
	res, err := fixpr.OpenBatch(ctx, rs)
	if err != nil {
		return res, err
	}
	for _, rec := range res.Records {
		if _, err := p.store.Put(rec); err != nil {
			return res, err
		}
	}
	return res, nil
}

func (p *testPRs) Record(r fixpr.Record) error        { _, err := p.store.Put(r); return err }
func (p *testPRs) List() ([]fixpr.Record, error)      { return p.store.List() }
func (p *testPRs) ForFinding(id string) *fixpr.Record { return p.store.ForFinding(id) }
func (p *testPRs) Refresh(ctx context.Context) error {
	_, err := p.store.Refresh(ctx, p.gh.Hosts(), func(context.Context, string) (string, error) { return "", nil })
	return err
}

func TestAcceptOpensAFixPullRequestAsTheUser(t *testing.T) {
	b, _, checks := booktest.Setup(t, "../..", true)
	gh := ghtest.New()
	t.Cleanup(gh.Close)
	gh.Repos = []ghtest.Repo{{FullName: "demo/shop", Push: true, Private: true}}
	src, _ := os.ReadFile("../../demo/shop/app.py")
	gh.AddFile("demo/shop", "app.py", string(src))
	byID := map[string]*rules.Check{}
	for _, c := range checks {
		byID[c.ID] = c
	}
	store := ghapp.OpenStore(t.TempDir())
	prs := &testPRs{gh: gh, store: fixpr.OpenStore(t.TempDir()), checks: byID}
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, FixPRs: prs,
		GitHub: &GitHub{Store: store, Hosts: gh.Hosts, Admins: func() []string { return nil }}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	rig := &authRig{srv: srv, gh: gh, store: store}
	id := findingID(t, srv, "01.retry-backoff", "checkout")

	// Every open card in the list carries Accept and Reject.
	list := get(t, srv.URL+"/findings")
	if a, c := strings.Count(list, `aria-label="Accept"`), strings.Count(list, `<div class="row">`); a == 0 || a != c || strings.Count(list, `aria-label="Reject"`) != c {
		t.Fatalf("accept forms %d for %d cards", a, c)
	}

	rig.connect(t)
	c := rig.signIn(t)
	resp, err := c.PostForm(srv.URL+"/api/findings/"+id+"/accept", url.Values{"format": {"html"}, "back": {"/findings?view=open"}, "csrf": {csrfOf(c, srv.URL)}})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	q := resp.Request.URL.Query()
	if resp.Request.URL.Path != "/findings" || q.Get("done") != "accepted" || q.Get("view") != "open" || !strings.Contains(q.Get("pr"), "/demo/shop/pull/1") {
		t.Fatalf("accept from the list should come back to it with the pull request: %s", resp.Request.URL)
	}
	if !strings.Contains(string(body), "Pull request opened") {
		t.Fatal("the list says a pull request was opened")
	}
	ps := gh.Pulls("demo/shop")
	if len(ps) != 1 || ps[0].AutoMerge == "" || !strings.Contains(ps[0].Body, "@octo") {
		t.Fatalf("pull: %+v", ps)
	}
	if !strings.Contains(get(t, srv.URL+"/findings/"+id), "demo/shop#1") {
		t.Fatal("the finding shows its pull request")
	}
	var api struct {
		Stats fixpr.Stats `json:"stats"`
	}
	json.Unmarshal([]byte(get(t, srv.URL+"/api/fix-prs")), &api)
	if api.Stats.Opened != 1 || api.Stats.Open != 1 {
		t.Fatalf("stats: %+v", api.Stats)
	}
}

func TestPersonalAppSaysItCannotReachOrganisations(t *testing.T) {
	rig := newAuthRig(t)
	rig.connect(t)
	page := get(t, rig.srv.URL+"/connect/github")
	if strings.Contains(page, "belongs to the personal account") || !strings.Contains(page, "Add or remove repositories") {
		t.Fatal("an organisation's app needs no warning")
	}
	rig2 := newAuthRig(t)
	rig2.gh.OwnerType = "User"
	rig2.connect(t)
	if a := rig2.store.App(); a == nil || !a.PersonalOwner() {
		t.Fatalf("owner type not kept: %+v", a)
	}
	// A personal app is a fine setup, so the note says what it can do
	// before what it cannot, and is not dressed as an error.
	page = get(t, rig2.srv.URL+"/connect/github")
	for _, want := range []string{"belongs to your personal account", "private ones included", "move the app to that organisation"} {
		if !strings.Contains(page, want) {
			t.Errorf("the note about a personal app must contain %q", want)
		}
	}
	if strings.Contains(page, `class="banner bad"`) {
		t.Error("a personal app is not an error, so it must not be shown as one")
	}
}

func TestKeysPageForSignedInPeople(t *testing.T) {
	// Someone signed in without admin rights is told why, and how to fix it,
	// instead of being sent back to the sign-in page.
	rig := newAuthRig(t)
	rig.gh.Repos = []ghtest.Repo{{FullName: "acme/shop", Push: true}}
	rig.admins = []string{"someone-else"}
	rig.connect(t)
	c := rig.signIn(t)
	r, _ := c.Get(rig.srv.URL + "/settings/keys")
	page := readAll(r.Body)
	if !strings.Contains(page, "You are signed in as <strong>octo</strong>") || !strings.Contains(page, "Use a key instead") {
		t.Fatal("a signed-in non-admin must see why and what to do")
	}
	if r, _ := c.Get(rig.srv.URL + "/unlock?next=/settings/keys&key=1"); strings.Contains(readAll(r.Body), "Sign in with GitHub</a>") {
		t.Fatal("'use a key instead' must show the key form, not sign-in again")
	}
	// The person who owns a personal app is an admin and can make keys.
	rig2 := newAuthRig(t)
	rig2.gh.OwnerType, rig2.gh.User.Login = "User", "acme"
	rig2.admins = []string{"someone-else"}
	rig2.connect(t)
	c2 := rig2.signIn(t)
	r, _ = c2.Get(rig2.srv.URL + "/settings/keys")
	if page := readAll(r.Body); !strings.Contains(page, "Create key") {
		t.Fatal("the app's owner must be able to create keys")
	}
}

func TestInstallingSignsYouIn(t *testing.T) {
	rig := newAuthRig(t)
	rig.connect(t)
	// A sign-in code arriving without state and without having gone to the
	// install page from this console is refused.
	if r, _ := browser().Get(rig.srv.URL + "/auth/github/callback?code=x&installation_id=7&setup_action=install"); r.Request.URL.Query().Get("problem") == "" {
		t.Fatal("an install sign-in must only be accepted from a browser that went to the install page")
	}
	// From the console: choose repositories on GitHub, come back signed in.
	c := browser()
	r, err := c.Get(rig.srv.URL + "/connect/github/install")
	if err != nil {
		t.Fatal(err)
	}
	link := between(readAll(r.Body), `<a href="`, `"`)
	r, err = c.Get(htmlUnescape(link))
	if err != nil {
		t.Fatal(err)
	}
	page := readAll(r.Body)
	if r.Request.URL.Path != "/connect/github" || !strings.Contains(page, "you are signed in as octo") || !strings.Contains(page, "Signed in as <strong>octo</strong>") {
		t.Fatalf("installing must sign the person in at the same time: %s\n%s", r.Request.URL, page)
	}
	// The cookie is used once.
	if r, _ := c.Get(htmlUnescape(link)); r.Request.URL.Query().Get("problem") == "" {
		t.Fatal("the install sign-in must not work twice")
	}
}

func TestConnectChecksTheOrganisation(t *testing.T) {
	rig := newAuthRig(t)
	start := func(org string) *http.Response {
		r, err := browser().PostForm(rig.srv.URL+"/connect/github/start", url.Values{"token": {testToken}, "where": {"org"}, "org": {org}})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for org, want := range map[string]string{
		"acme corp": "have no spaces",
		"nope-org":  "no organisation called",
		"octo":      "is a personal account",
		"":          "Type the organisation",
	} {
		if r := start(org); !strings.Contains(r.Request.URL.Query().Get("problem"), want) {
			t.Errorf("%q: want %q, got %q", org, want, r.Request.URL.Query().Get("problem"))
		}
	}
	// A pasted address or another spelling becomes GitHub's exact name.
	r := start("https://github.com/ACME/")
	page := readAll(r.Body)
	if !strings.Contains(page, "/organizations/acme/settings/apps/new") || !strings.Contains(page, "Tomosu for acme") && !strings.Contains(page, " for acme") {
		t.Fatalf("normalised organisation: %s", page)
	}
}

func TestNormalizeOrg(t *testing.T) {
	for in, want := range map[string]string{"acme": "acme", " @acme ": "acme", "github.com/acme": "acme", "https://github.com/orgs/acme/people": "acme", "https://github.com/acme?tab=repos": "acme"} {
		if got := ghapp.NormalizeOrg(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestAppCreatedElsewhereIsReported(t *testing.T) {
	rig := newAuthRig(t)
	c := browser()
	r, _ := c.PostForm(rig.srv.URL+"/connect/github/start", url.Values{"token": {testToken}, "where": {"org"}, "org": {"acme"}})
	page := readAll(r.Body)
	action, manifest := htmlUnescape(between(page, `action="`, `"`)), htmlUnescape(between(page, `name="manifest" value="`, `"`))
	// GitHub ends up creating it in the person's own account.
	rig.gh.Owner, rig.gh.OwnerType = "octo", "User"
	r, err := c.PostForm(action, url.Values{"manifest": {manifest}})
	if err != nil {
		t.Fatal(err)
	}
	if p := r.Request.URL.Query().Get("problem"); r.Request.URL.Path != "/connect/github" || !strings.Contains(p, "You asked for acme, but GitHub created the app in octo") {
		t.Fatalf("a mismatch must be reported before installing: %s", r.Request.URL)
	}
}

func TestReconnectToAnotherAccount(t *testing.T) {
	rig := newAuthRig(t)
	rig.connect(t)
	c := rig.signIn(t)
	page := readAll(func() *http.Response { r, _ := c.Get(rig.srv.URL + "/connect/github"); return r }().Body)
	for _, want := range []string{"Change account or disconnect", "Reconnect to an organisation", "Reconnect to my personal account", "Disconnect only"} {
		if !strings.Contains(page, want) {
			t.Fatalf("missing %q", want)
		}
	}
	if strings.Contains(get(t, rig.srv.URL+"/connect/github"), "Change account or disconnect") {
		t.Fatal("visitors must not see the disconnect controls")
	}
	r, _ := c.PostForm(rig.srv.URL+"/connect/github/disconnect", url.Values{"where": {"personal"}, "csrf": {csrfOf(c, rig.srv.URL)}})
	page = readAll(r.Body)
	if rig.store.App() != nil || !strings.Contains(page, `value="personal" checked`) || !strings.Contains(page, "create the app in your personal account") {
		t.Fatalf("reconnect to personal: %s", r.Request.URL)
	}
	if me := meOf(t, c, rig.srv.URL); me["can_change"] != true {
		t.Fatalf("the browser must stay able to connect again: %v", me)
	}
}
