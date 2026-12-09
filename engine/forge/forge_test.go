// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package forge

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
)

const appPy = "import requests\n\ndef pay():\n    return requests.post(URL)\n"

func tarball(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range map[string]string{"top-abc/app.py": appPy, "top-abc/README.md": "hi"} {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

// fake records what a fake host was asked to do.
type fake struct {
	mu      sync.Mutex
	commits []map[string]string // branch, from, files
	opened  int
	merged  bool
}

// gitlabServer is a small GitLab: OAuth, projects, branches, archives,
// files, commits and merge requests.
func gitlabServer(t *testing.T, f *fake) *httptest.Server {
	tb := tarball(t)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.EscapedPath()
		js := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		if strings.HasPrefix(p, "/api/") && r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", 401)
			return
		}
		switch {
		case p == "/oauth/token":
			_ = r.ParseForm()
			if r.Form.Get("client_secret") != "s3cret" || (r.Form.Get("code") != "abc" && r.Form.Get("refresh_token") != "ref") {
				w.WriteHeader(400)
				js(map[string]string{"error": "invalid_grant"})
				return
			}
			js(map[string]any{"access_token": "tok", "refresh_token": "ref", "expires_in": 7200})
		case p == "/api/v4/user":
			js(map[string]string{"username": "ana", "name": "Ana"})
		case p == "/api/v4/projects":
			js([]map[string]any{
				{"path_with_namespace": "grp/sub/shop", "default_branch": "main", "visibility": "private", "permissions": map[string]any{"project_access": map[string]int{"access_level": 40}}},
				{"path_with_namespace": "grp/docs", "default_branch": "main", "visibility": "public", "permissions": map[string]any{"group_access": map[string]int{"access_level": 20}}},
			})
		case p == "/api/v4/projects/grp%2Fsub%2Fshop":
			js(map[string]any{"default_branch": "main", "visibility": "private", "permissions": map[string]any{"project_access": map[string]int{"access_level": 30}}})
		case p == "/api/v4/projects/grp%2Fsub%2Fshop/repository/branches":
			js([]map[string]any{{"name": "dev", "commit": map[string]string{"id": "c2"}}, {"name": "main", "commit": map[string]string{"id": "c1"}}})
		case p == "/api/v4/projects/grp%2Fsub%2Fshop/repository/branches/main":
			js(map[string]any{"commit": map[string]string{"id": "c1"}})
		case p == "/api/v4/projects/grp%2Fsub%2Fshop/repository/archive.tar.gz":
			_, _ = w.Write(tb)
		case p == "/api/v4/projects/grp%2Fsub%2Fshop/repository/files/app.py/raw":
			_, _ = io.WriteString(w, appPy)
		case strings.HasPrefix(p, "/api/v4/projects/grp%2Fsub%2Fshop/repository/branches/") && r.Method == "DELETE":
			w.WriteHeader(204)
		case p == "/api/v4/projects/grp%2Fsub%2Fshop/repository/commits":
			var in struct {
				Branch  string              `json:"branch"`
				Start   string              `json:"start_branch"`
				Actions []map[string]string `json:"actions"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			f.mu.Lock()
			f.commits = append(f.commits, map[string]string{"branch": in.Branch, "from": in.Start, "app.py": in.Actions[0]["content"]})
			f.mu.Unlock()
			w.WriteHeader(201)
			js(map[string]string{"id": "c9"})
		case p == "/api/v4/projects/grp%2Fsub%2Fshop/merge_requests" && r.Method == "POST":
			f.mu.Lock()
			f.opened++
			f.mu.Unlock()
			w.WriteHeader(201)
			js(map[string]any{"iid": 7, "web_url": "https://gitlab.example/grp/sub/shop/-/merge_requests/7"})
		case p == "/api/v4/projects/grp%2Fsub%2Fshop/merge_requests/7/merge":
			f.mu.Lock()
			f.merged = true
			f.mu.Unlock()
			js(map[string]string{"state": "opened"})
		case p == "/api/v4/projects/grp%2Fsub%2Fshop/merge_requests/7":
			js(map[string]string{"state": "opened", "description": "x"})
		default:
			t.Logf("gitlab fake: %s %s", r.Method, p)
			http.NotFound(w, r)
		}
	}))
}

func bitbucketServer(t *testing.T, f *fake) *httptest.Server {
	tb := tarball(t)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.EscapedPath()
		js := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		if p != "/site/oauth2/access_token" && r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", 401)
			return
		}
		switch {
		case p == "/site/oauth2/access_token":
			if u, pw, ok := r.BasicAuth(); !ok || u != "key" || pw != "s3cret" {
				w.WriteHeader(401)
				js(map[string]string{"error": "invalid_client"})
				return
			}
			js(map[string]any{"access_token": "tok", "refresh_token": "ref", "expires_in": 7200})
		case p == "/2.0/user":
			js(map[string]string{"username": "ben", "display_name": "Ben"})
		case p == "/2.0/user/workspaces":
			js(map[string]any{"values": []map[string]any{{"workspace": map[string]string{"slug": "ws"}}}})
		case p == "/2.0/user/permissions/repositories":
			// Retired by Bitbucket: it answers 404, so the engine must not call it.
			w.WriteHeader(404)
		case p == "/2.0/user/workspaces/ws/permissions/repositories":
			js(map[string]any{"values": []map[string]any{
				{"permission": "write", "repository": map[string]string{"full_name": "ws/shop"}},
				{"permission": "read", "repository": map[string]string{"full_name": "ws/docs"}},
			}})
		case p == "/2.0/repositories/ws/shop":
			js(map[string]any{"is_private": true, "mainbranch": map[string]string{"name": "main"}})
		case p == "/2.0/repositories/ws/shop/refs/branches":
			js(map[string]any{"values": []map[string]any{{"name": "main", "target": map[string]string{"hash": "h1"}}}})
		case p == "/2.0/repositories/ws/shop/refs/branches/main":
			js(map[string]any{"target": map[string]string{"hash": "h1"}})
		case p == "/ws/shop/get/h1.tar.gz":
			_, _ = w.Write(tb)
		case strings.HasPrefix(p, "/2.0/repositories/ws/shop/src/") && r.Method == "GET":
			_, _ = io.WriteString(w, appPy)
		case p == "/2.0/repositories/ws/shop/src" && r.Method == "POST":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("multipart: %v", err)
			}
			fh := r.MultipartForm.File["app.py"]
			body := ""
			if len(fh) == 1 {
				fl, _ := fh[0].Open()
				b, _ := io.ReadAll(fl)
				body = string(b)
			}
			f.mu.Lock()
			f.commits = append(f.commits, map[string]string{"branch": r.FormValue("branch"), "from": r.FormValue("parents"), "app.py": body})
			f.mu.Unlock()
			w.WriteHeader(201)
		case p == "/2.0/repositories/ws/shop/pullrequests" && r.Method == "POST":
			f.mu.Lock()
			f.opened++
			f.mu.Unlock()
			w.WriteHeader(201)
			js(map[string]any{"id": 3, "links": map[string]any{"html": map[string]string{"href": "https://bitbucket.example/ws/shop/pull-requests/3"}}})
		case p == "/2.0/repositories/ws/shop/pullrequests/3":
			js(map[string]string{"state": "OPEN", "title": "t", "description": "d"})
		default:
			t.Logf("bitbucket fake: %s %s", r.Method, p)
			http.NotFound(w, r)
		}
	}))
}

func drafted() finding.Finding {
	return finding.Finding{ID: "f-1", CheckID: "01.timeout", Title: "Outbound call without a timeout", Risk: "hangs",
		Location: finding.Location{Repo: "", File: "app.py", StartLine: 4, Symbol: "pay"},
		Fix:      &finding.Fix{Kind: finding.FixAIDraft, Patch: "--- a/app.py\n+++ b/app.py\n@@ -4,1 +4,1 @@\n-    return requests.post(URL)\n+    return requests.post(URL, timeout=10)\n"}}
}

func TestGitLabSignInScanAndMergeRequest(t *testing.T) {
	f := &fake{}
	srv := gitlabServer(t, f)
	defer srv.Close()
	a := &App{Host: GitLab, Web: srv.URL, ClientID: "id", Secret: "s3cret"}
	c := New(a)
	ctx := context.Background()

	u, _ := url.Parse(c.AuthorizeURL("https://engine/auth/gitlab/callback", "st"))
	if u.Path != "/oauth/authorize" || u.Query().Get("redirect_uri") != "https://engine/auth/gitlab/callback" || u.Query().Get("scope") != "api read_user" {
		t.Fatalf("authorize: %s", u)
	}
	tok, err := c.Exchange(ctx, "abc", "https://engine/auth/gitlab/callback")
	if err != nil || tok.Access != "tok" || tok.Expiry.IsZero() {
		t.Fatalf("exchange: %+v %v", tok, err)
	}
	if _, err := c.Exchange(ctx, "wrong", ""); err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		t.Fatalf("a bad code is refused in words: %v", err)
	}
	me, err := c.Me(ctx, tok.Access)
	if err != nil || me.Login != "ana" {
		t.Fatalf("me: %+v %v", me, err)
	}
	repos, err := c.Repos(ctx, tok.Access)
	if err != nil || len(repos) != 2 {
		t.Fatalf("repos: %+v %v", repos, err)
	}
	if repos[1].FullName != "grp/sub/shop" || !repos[1].Push || !repos[1].Admin || !repos[1].Private || repos[0].Push {
		t.Fatalf("access levels: %+v", repos)
	}
	bs, def, err := c.Branches(ctx, tok.Access, "grp/sub/shop")
	if err != nil || def != "main" || bs[0].Name != "main" {
		t.Fatalf("branches: %+v %s %v", bs, def, err)
	}
	dir := t.TempDir()
	src := c.Source(tok.Access)
	sha, err := src.Head(ctx, "grp/sub/shop", "main")
	if err != nil || sha != "c1" {
		t.Fatalf("head: %s %v", sha, err)
	}
	if err := src.Download(ctx, "grp/sub/shop", sha, dir, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "app.py")); string(b) != appPy {
		t.Fatalf("download: %q", b)
	}

	fd := drafted()
	fd.Location.Repo = "grp/sub/shop"
	rec, err := fixpr.OpenOn(ctx, fixpr.Request{Finding: fd, Login: "ana", FixSource: "ai-drafted"}, Bound{C: c, Tok: tok.Access})
	if err != nil {
		t.Fatal(err)
	}
	// Never set to merge when the pipeline succeeds (security review S6).
	if rec.Host != GitLab || rec.Number != 7 || rec.AutoMerge || f.merged || f.opened != 1 {
		t.Fatalf("merge request: %+v merged=%v opened=%d", rec, f.merged, f.opened)
	}
	if len(f.commits) != 1 || f.commits[0]["from"] != "main" || !strings.Contains(f.commits[0]["app.py"], "timeout=10") {
		t.Fatalf("commit: %+v", f.commits)
	}
	// A second fix in the same repository and branch joins the open request.
	fd2 := fd
	fd2.ID = "f-2"
	rec2, err := fixpr.OpenOn(ctx, fixpr.Request{Finding: fd2, Login: "ana", OpenPRs: []fixpr.Record{*rec}}, Bound{C: c, Tok: tok.Access})
	if err != nil || !rec2.Joined || f.opened != 1 || len(f.commits) != 2 || f.commits[1]["branch"] != rec.Branch || f.commits[1]["from"] != "" {
		t.Fatalf("join: %+v %v commits=%+v", rec2, err, f.commits)
	}
}

func TestBitbucketSignInScanAndPullRequest(t *testing.T) {
	f := &fake{}
	srv := bitbucketServer(t, f)
	defer srv.Close()
	a := &App{Host: Bitbucket, Web: srv.URL, API: srv.URL + "/2.0", ClientID: "key", Secret: "s3cret"}
	c := New(a)
	ctx := context.Background()
	if u, _ := url.Parse(c.AuthorizeURL("ignored", "st")); u.Path != "/site/oauth2/authorize" || u.Query().Get("client_id") != "key" {
		t.Fatalf("authorize: %s", u)
	}
	tok, err := c.Exchange(ctx, "abc", "")
	if err != nil || tok.Access != "tok" {
		t.Fatalf("exchange: %v", err)
	}
	if me, err := c.Me(ctx, tok.Access); err != nil || me.Login != "ben" {
		t.Fatalf("me: %+v %v", me, err)
	}
	repos, err := c.Repos(ctx, tok.Access)
	if err != nil || len(repos) != 2 || repos[1].FullName != "ws/shop" || !repos[1].Push || repos[0].Push {
		t.Fatalf("repos: %+v %v", repos, err)
	}
	dir := t.TempDir()
	if err := c.Download(ctx, tok.Access, "ws/shop", "h1", dir, nil); err != nil {
		t.Fatal(err)
	}
	fd := drafted()
	fd.Location.Repo, fd.Location.Host = "ws/shop", Bitbucket
	rec, err := fixpr.OpenOn(ctx, fixpr.Request{Finding: fd, Login: "ben"}, Bound{C: c, Tok: tok.Access})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Host != Bitbucket || rec.Number != 3 || rec.AutoMerge || !strings.Contains(rec.Note, "waits for a person") {
		t.Fatalf("pull request: %+v", rec)
	}
	if len(f.commits) != 1 || f.commits[0]["from"] != "h1" || !strings.Contains(f.commits[0]["app.py"], "timeout=10") {
		t.Fatalf("commit: %+v", f.commits)
	}
}

func TestStoreKeepsTheSecretPrivate(t *testing.T) {
	dir := t.TempDir()
	st := OpenStore(dir)
	if st.App(GitLab) != nil {
		t.Fatal("nothing connected yet")
	}
	if err := st.Save(App{Host: GitLab, ClientID: "id"}); err == nil {
		t.Fatal("a secret is required")
	}
	if err := st.Save(App{Host: GitLab, Web: "not a url", ClientID: "id", Secret: "s"}); err == nil {
		t.Fatal("the address is checked")
	}
	if err := st.Save(App{Host: GitLab, ClientID: " id ", Secret: "s"}); err != nil {
		t.Fatal(err)
	}
	a := st.App(GitLab)
	if a == nil || a.ClientID != "id" || a.Web != "https://gitlab.com" || a.APIBase() != "https://gitlab.com/api/v4" {
		t.Fatalf("saved: %+v", a)
	}
	fi, _ := os.Stat(filepath.Join(dir, "state", "state.db"))
	if fi == nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if (&App{Host: Bitbucket, Web: "https://bitbucket.org"}).APIBase() != "https://api.bitbucket.org/2.0" {
		t.Fatal("bitbucket api")
	}
	_ = st.Delete(GitLab)
	if st.App(GitLab) != nil {
		t.Fatal("deleted")
	}
}

func TestAnOlderForgesFolderIsImportedOnce(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "forges"), 0o700)
	os.WriteFile(filepath.Join(dir, "forges", "gitlab.json"), []byte(`{"client_id":"cid","secret":"s","web":"https://gitlab.com"}`), 0o600)
	s := OpenStore(dir)
	if a := s.App(GitLab); a == nil || a.ClientID != "cid" || a.Host != GitLab {
		t.Fatalf("%+v", a)
	}
	if _, err := os.Stat(filepath.Join(dir, "forges", "gitlab.json.migrated")); err != nil {
		t.Fatal("the old file must be kept as .migrated")
	}
	if err := s.Delete(GitLab); err != nil || s.App(GitLab) != nil {
		t.Fatal("delete")
	}
}
