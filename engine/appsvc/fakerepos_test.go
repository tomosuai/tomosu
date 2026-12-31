// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeRepos is the part of the stand-in GitHub the service calls for its
// own work: repositories, refs, contents, pull requests, collaborator
// permissions, workflow dispatches, and comments. Every call is
// recorded, whatever its answer.
type fakeRepos struct {
	mu    sync.Mutex
	repos map[string]*fakeRepo
	calls []apiCall
	next  int // pull request numbers
}

type apiCall struct {
	Method, Path, Query, Auth string
	Body                      map[string]any
}

type fakeRepo struct {
	ID            int64
	FullName      string
	DefaultBranch string
	Archived      bool
	Empty         bool
	// files are each branch's files, by path.
	files map[string]map[string]string
	refs  map[string]string
	pulls []*fakePull
	// perms are collaborators' permissions: "admin", "write", "maintain"
	// (reported as write, role maintain), "triage" or "read".
	perms map[string]string
	// refuseDispatch answers 422, as GitHub does for a workflow without
	// these inputs.
	refuseDispatch bool
	// spamRefs answers every ref creation with 422 "Validation Failed", as
	// GitHub does when the endpoint has been spammed.
	spamRefs bool
}

type fakePull struct {
	Number      int
	Head, Base  string
	HeadRepo    string // "" for a deleted fork
	Open        bool
	Title, Body string
}

func newFakeRepos() *fakeRepos { return &fakeRepos{repos: map[string]*fakeRepo{}, next: 40} }

func sha(s string) string { h := sha1.Sum([]byte(s)); return hex.EncodeToString(h[:]) }

// add puts a repository with one commit (a README) on its default branch.
func (f *fakeRepos) add(id int64, fullName string, mod ...func(*fakeRepo)) *fakeRepo {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := &fakeRepo{ID: id, FullName: fullName, DefaultBranch: "main",
		files: map[string]map[string]string{}, refs: map[string]string{}, perms: map[string]string{}}
	for _, m := range mod {
		m(r)
	}
	if !r.Empty {
		r.files[r.DefaultBranch] = map[string]string{"README.md": "# " + fullName + "\n"}
		r.refs[r.DefaultBranch] = sha(fullName + "@" + r.DefaultBranch)
	}
	f.repos[fullName] = r
	return r
}

func (f *fakeRepos) do(fn func()) { f.mu.Lock(); defer f.mu.Unlock(); fn() }

func (f *fakeRepos) recorded() []apiCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]apiCall(nil), f.calls...)
}

// find returns the recorded calls with this method whose path ends with
// suffix.
func (f *fakeRepos) find(method, suffix string) []apiCall {
	var out []apiCall
	for _, c := range f.recorded() {
		if c.Method == method && strings.HasSuffix(c.Path, suffix) {
			out = append(out, c)
		}
	}
	return out
}

var repoPath = regexp.MustCompile(`^/repos/([^/]+/[^/]+)(/.*)?$`)

func (f *fakeRepos) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := apiCall{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization")}
	if b, _ := io.ReadAll(r.Body); len(b) > 0 {
		json.Unmarshal(b, &c.Body)
	}
	f.calls = append(f.calls, c)
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if v != nil {
			json.NewEncoder(w).Encode(v)
		}
	}
	fail := func(status int, msg string) { reply(status, map[string]string{"message": msg}) }
	if c.Auth != "Bearer ghs_test_token" {
		fail(http.StatusUnauthorized, "Bad credentials")
		return
	}
	m := repoPath.FindStringSubmatch(r.URL.Path)
	repo := f.repos[m[1]]
	if repo == nil {
		fail(http.StatusNotFound, "Not Found")
		return
	}
	rest, q := m[2], r.URL.Query()
	str := func(k string) string { s, _ := c.Body[k].(string); return s }
	switch {
	case r.Method == http.MethodGet && rest == "":
		reply(http.StatusOK, map[string]any{"id": repo.ID, "full_name": repo.FullName, "archived": repo.Archived, "default_branch": repo.DefaultBranch})

	case r.Method == http.MethodGet && strings.HasPrefix(rest, "/git/ref/heads/"):
		if repo.Empty {
			fail(http.StatusConflict, "Git Repository is empty.")
			return
		}
		s, ok := repo.refs[strings.TrimPrefix(rest, "/git/ref/heads/")]
		if !ok {
			fail(http.StatusNotFound, "Not Found")
			return
		}
		reply(http.StatusOK, map[string]any{"object": map[string]string{"sha": s}})

	case r.Method == http.MethodPost && rest == "/git/refs":
		branch := strings.TrimPrefix(str("ref"), "refs/heads/")
		if repo.spamRefs {
			fail(http.StatusUnprocessableEntity, "Validation Failed")
			return
		}
		if _, ok := repo.refs[branch]; ok {
			fail(http.StatusUnprocessableEntity, "Reference already exists")
			return
		}
		var from string
		for b, s := range repo.refs {
			if s == str("sha") {
				from = b
			}
		}
		if from == "" {
			fail(http.StatusUnprocessableEntity, "Object does not exist")
			return
		}
		repo.refs[branch] = str("sha")
		repo.files[branch] = map[string]string{}
		for p, v := range repo.files[from] {
			repo.files[branch][p] = v
		}
		reply(http.StatusCreated, map[string]any{"ref": str("ref")})

	case r.Method == http.MethodGet && strings.HasPrefix(rest, "/contents/"):
		ref := q.Get("ref")
		if ref == "" {
			ref = repo.DefaultBranch
		}
		v, ok := repo.files[ref][strings.TrimPrefix(rest, "/contents/")]
		if !ok {
			fail(http.StatusNotFound, "Not Found")
			return
		}
		enc := base64.StdEncoding.EncodeToString([]byte(v))
		reply(http.StatusOK, map[string]any{"sha": sha(v), "encoding": "base64", "content": enc[:len(enc)/2] + "\n" + enc[len(enc)/2:]})

	case r.Method == http.MethodPut && strings.HasPrefix(rest, "/contents/"):
		path, branch := strings.TrimPrefix(rest, "/contents/"), str("branch")
		files, ok := repo.files[branch]
		if !ok {
			fail(http.StatusNotFound, "Branch not found")
			return
		}
		if old, ok := files[path]; ok && str("sha") != sha(old) {
			fail(http.StatusUnprocessableEntity, `"sha" wasn't supplied`)
			return
		}
		b, err := base64.StdEncoding.DecodeString(str("content"))
		if err != nil {
			fail(http.StatusUnprocessableEntity, "content is not base64")
			return
		}
		files[path] = string(b)
		repo.refs[branch] = sha(branch + string(b))
		reply(http.StatusCreated, map[string]any{"content": map[string]string{"path": path}})

	case r.Method == http.MethodGet && rest == "/pulls":
		var out []map[string]any
		for _, p := range repo.pulls {
			owner, _, _ := strings.Cut(repo.FullName, "/")
			if (q.Get("state") != "open" || p.Open) && (q.Get("head") == "" || q.Get("head") == owner+":"+p.Head) {
				var hr any
				if p.HeadRepo != "" {
					hr = map[string]string{"full_name": p.HeadRepo}
				}
				out = append(out, map[string]any{"number": p.Number, "head": map[string]any{"ref": p.Head, "repo": hr}})
			}
		}
		reply(http.StatusOK, out)

	case r.Method == http.MethodGet && strings.HasPrefix(rest, "/pulls/"):
		n, _ := strconv.Atoi(strings.TrimPrefix(rest, "/pulls/"))
		for _, p := range repo.pulls {
			if p.Number == n {
				// As GitHub: each side's repository with its id (a fork's is
				// another id), and null for a deleted fork.
				var hr any
				if p.HeadRepo != "" {
					id := repo.ID
					if !strings.EqualFold(p.HeadRepo, repo.FullName) {
						id = 900000 + int64(n)
					}
					hr = map[string]any{"id": id, "full_name": p.HeadRepo}
				}
				reply(http.StatusOK, map[string]any{"number": n, "head": map[string]any{"ref": p.Head, "repo": hr},
					"base": map[string]any{"ref": p.Base, "repo": map[string]any{"id": repo.ID, "full_name": repo.FullName}}})
				return
			}
		}
		fail(http.StatusNotFound, "Not Found")

	case r.Method == http.MethodPost && rest == "/pulls":
		for _, p := range repo.pulls {
			if p.Open && p.Head == str("head") && p.HeadRepo == repo.FullName {
				fail(http.StatusUnprocessableEntity, "A pull request already exists")
				return
			}
		}
		if _, ok := repo.refs[str("head")]; !ok {
			fail(http.StatusUnprocessableEntity, "head not found")
			return
		}
		f.next++
		p := &fakePull{Number: f.next, Head: str("head"), Base: str("base"), HeadRepo: repo.FullName, Open: true, Title: str("title"), Body: str("body")}
		repo.pulls = append(repo.pulls, p)
		reply(http.StatusCreated, map[string]any{"number": p.Number})

	case r.Method == http.MethodGet && strings.HasPrefix(rest, "/collaborators/") && strings.HasSuffix(rest, "/permission"):
		login := strings.TrimSuffix(strings.TrimPrefix(rest, "/collaborators/"), "/permission")
		p, ok := repo.perms[login]
		if !ok {
			fail(http.StatusNotFound, "is not a user")
			return
		}
		perm := p
		switch p {
		case "maintain":
			perm = "write"
		case "triage":
			perm = "read"
		}
		reply(http.StatusOK, map[string]any{"permission": perm, "role_name": p})

	case r.Method == http.MethodPost && strings.HasPrefix(rest, "/actions/workflows/") && strings.HasSuffix(rest, "/dispatches"):
		file := strings.TrimSuffix(strings.TrimPrefix(rest, "/actions/workflows/"), "/dispatches")
		if _, ok := repo.files[str("ref")][".github/workflows/"+file]; !ok {
			fail(http.StatusNotFound, "Not Found")
			return
		}
		if repo.refuseDispatch {
			fail(http.StatusUnprocessableEntity, "Unexpected inputs provided")
			return
		}
		reply(http.StatusNoContent, nil)

	case r.Method == http.MethodPost && regexp.MustCompile(`^/issues/\d+/comments$`).MatchString(rest):
		reply(http.StatusCreated, map[string]any{"id": 9000})

	default:
		fail(http.StatusNotFound, "Not Found")
	}
}

// assertNoPushOrMerge fails when the service wrote anywhere but a setup
// branch, or called anything that merges.
func assertNoPushOrMerge(t *testing.T, f *fakeRepos) {
	t.Helper()
	for _, c := range f.recorded() {
		desc := fmt.Sprintf("%s %s %v", c.Method, c.Path, c.Body)
		if strings.Contains(c.Path, "/merge") || strings.HasSuffix(c.Path, "/merges") {
			t.Errorf("merge endpoint called: %s", desc)
		}
		if c.Method == http.MethodPatch || c.Method == http.MethodDelete {
			t.Errorf("%s called: %s", c.Method, desc)
		}
		switch {
		case strings.HasSuffix(c.Path, "/git/refs") && c.Method == http.MethodPost:
			if ref, _ := c.Body["ref"].(string); !isSetupBranch(strings.TrimPrefix(ref, "refs/heads/")) || !strings.HasPrefix(ref, "refs/heads/") {
				t.Errorf("a branch other than a setup branch created: %s", desc)
			}
		case strings.Contains(c.Path, "/contents/") && c.Method != http.MethodGet:
			if b, _ := c.Body["branch"].(string); !isSetupBranch(b) {
				t.Errorf("a file written outside a setup branch: %s", desc)
			}
		case strings.Contains(c.Path, "/git/") && c.Method != http.MethodGet:
			t.Errorf("git data written: %s", desc)
		case strings.HasSuffix(c.Path, "/pulls") && c.Method == http.MethodPost:
			if h, _ := c.Body["head"].(string); !isSetupBranch(h) {
				t.Errorf("a pull request from a branch other than a setup branch: %s", desc)
			}
		}
	}
}

// assertWritesOnlyTo fails when a file was written, a branch created or a
// pull request opened from any setup branch but branch: an existing one is
// never written to.
func assertWritesOnlyTo(t *testing.T, f *fakeRepos, repo, branch string) {
	t.Helper()
	for _, c := range f.recorded() {
		if !strings.HasPrefix(c.Path, "/repos/"+repo+"/") || c.Method == http.MethodGet {
			continue
		}
		switch {
		case strings.Contains(c.Path, "/contents/") && c.Body["branch"] != branch:
			t.Errorf("a file written on %v, not %s", c.Body["branch"], branch)
		case strings.HasSuffix(c.Path, "/pulls") && c.Body["head"] != branch:
			t.Errorf("a pull request from %v, not %s", c.Body["head"], branch)
		}
	}
}
