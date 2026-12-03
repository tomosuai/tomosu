// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/forge"
	"github.com/tomosuai/tomosu/engine/ghapp/ghtest"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
)

// A tiny GitLab: OAuth, the user, their projects and branches.
func tinyGitLab(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		js := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch p := r.URL.EscapedPath(); p {
		case "/oauth/token":
			js(map[string]any{"access_token": "tok", "refresh_token": "ref", "expires_in": 7200})
		case "/api/v4/user":
			js(map[string]string{"username": "ana", "name": "Ana"})
		case "/api/v4/projects":
			js([]map[string]any{{"path_with_namespace": "grp/sub/shop", "default_branch": "main", "visibility": "private", "permissions": map[string]any{"project_access": map[string]int{"access_level": 30}}}})
		case "/api/v4/projects/grp%2Fsub%2Fshop":
			js(map[string]any{"default_branch": "main"})
		case "/api/v4/projects/grp%2Fsub%2Fshop/repository/branches":
			js([]map[string]any{{"name": "main", "commit": map[string]string{"id": "c1"}}})
		case "/api/v4/projects/grp%2Fsub%2Fshop/repository/branches/main":
			js(map[string]any{"commit": map[string]string{"id": "c1"}})
		case "/api/v4/projects/grp%2Fsub%2Fshop/repository/archive.tar.gz":
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			tw := tar.NewWriter(gz)
			body := "import requests\n\ndef pay():\n    return requests.post('https://pay.example/charge')\n"
			_ = tw.WriteHeader(&tar.Header{Name: "shop-c1/app.py", Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
			_, _ = tw.Write([]byte(body))
			_ = tw.Close()
			_ = gz.Close()
			_, _ = w.Write(buf.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestConnectGitLabSignInAndScanPage(t *testing.T) {
	gl := tinyGitLab(t)
	defer gl.Close()
	scans := ghscan.OpenStore(t.TempDir())
	b, _, checks := booktest.SetupWith(t, "../..", true, func(c *book.Config) { c.Branches = scans.Findings })
	gh := ghtest.New()
	t.Cleanup(gh.Close)
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Forges: forge.OpenStore(t.TempDir()), Branches: &testScanner{gh: gh, store: scans, checks: checks}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	if !strings.Contains(get(t, srv.URL+"/connect/bitbucket"), "Code: Bitbucket") {
		t.Fatal("Bitbucket has its own connect page")
	}
	setup := get(t, srv.URL+"/connect/gitlab")
	if !strings.Contains(setup, "Code: GitLab") || !strings.Contains(setup, "An admin connects GitLab") || strings.Contains(setup, `name="secret"`) {
		t.Fatal("only an admin sees the setup form")
	}
	// Only an admin connects it.
	if r, _ := http.PostForm(srv.URL+"/connect/gitlab/save", url.Values{"client_id": {"id"}, "secret": {"s"}}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anyone could connect GitLab: %s", r.Status)
	}
	r, err := http.PostForm(srv.URL+"/connect/gitlab/save", url.Values{"token": {testToken}, "web": {gl.URL}, "client_id": {"id"}, "secret": {"s3cret"}})
	if err != nil || r.StatusCode != http.StatusOK {
		t.Fatalf("connect: %v %v", r.Status, err)
	}
	if strings.Contains(get(t, srv.URL+"/connect/gitlab"), "s3cret") {
		t.Fatal("the secret is never shown again")
	}

	// Sign in: the console sends the browser to GitLab, GitLab sends it back.
	jar, _ := cookiejar.New(nil)
	cl := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := cl.Get(srv.URL + "/auth/gitlab/login?next=/scan")
	if err != nil {
		t.Fatal(err)
	}
	loc, _ := url.Parse(res.Header.Get("Location"))
	if loc.Host != strings.TrimPrefix(gl.URL, "http://") || loc.Path != "/oauth/authorize" {
		t.Fatalf("sign-in goes to GitLab: %s", loc)
	}
	state := loc.Query().Get("state")
	res, err = cl.Get(srv.URL + "/auth/gitlab/callback?code=abc&state=" + url.QueryEscape(state))
	if err != nil {
		t.Fatal(err)
	}
	if to := res.Header.Get("Location"); !strings.HasPrefix(to, "/scan") || !strings.Contains(to, "Signed+in+with+GitLab+as+ana") {
		t.Fatalf("back to the page, signed in: %s", to)
	}
	cl.CheckRedirect = nil
	read := func(u string) string {
		res, err := cl.Get(srv.URL + u)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var sb strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := res.Body.Read(buf)
			sb.Write(buf[:n])
			if err != nil {
				break
			}
		}
		return sb.String()
	}
	if p := read("/connect/gitlab"); !strings.Contains(p, "Signed in as <strong>ana</strong>") || !strings.Contains(p, "grp/sub/shop") {
		t.Fatal("Connect shows the GitLab sign-in and repositories")
	}
	if p := read("/scan?repo=grp/sub/shop"); !strings.Contains(p, "Signed in with GitLab as <strong>ana</strong>") || !strings.Contains(p, `<option value="main" selected>main (default)`) {
		t.Fatal("Pre-Merge lists the GitLab repositories and their branches")
	}
	// Scan the GitLab branch as ana: the code is read from GitLab.
	var csrf string
	su, _ := url.Parse(srv.URL)
	for _, c := range jar.Cookies(su) {
		if c.Name == csrfCookie {
			csrf = c.Value
		}
	}
	res, err = cl.PostForm(srv.URL+"/scan", url.Values{"repo": {"grp/sub/shop"}, "branch": {"main"}, "csrf": {csrf}})
	if err != nil || res.StatusCode != http.StatusAccepted {
		t.Fatalf("scan: %v %v", res.Status, err)
	}
	sc := scans.List()
	if len(sc) != 1 || sc[0].Host != "gitlab" || sc[0].Repo != "grp/sub/shop" || sc[0].Files != 1 {
		t.Fatalf("scanned: %+v", sc)
	}
	for _, f := range sc[0].Findings {
		if f.Location.Host != "gitlab" {
			t.Fatalf("finding not marked as GitLab: %+v", f.Location)
		}
	}
	if !strings.Contains(read("/scan"), "· GitLab") {
		t.Fatal("Scanned branches says the scan came from GitLab")
	}
	var me map[string]any
	_ = json.Unmarshal([]byte(read("/api/auth/me")), &me)
	if me["signed_in"] != true || me["user"] != "ana" {
		t.Fatalf("me: %v", me)
	}
}
