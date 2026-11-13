package ui

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghapp/ghtest"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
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
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, GitHub: &GitHub{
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
	if m.Public || m.HookAttributes["active"] != false || m.DefaultPermissions["contents"] != "write" || m.DefaultPermissions["pull_requests"] != "write" {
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
