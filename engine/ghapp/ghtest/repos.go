// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ghtest

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Pull is a pull request in the fake.
type Pull struct {
	Number    int
	Title     string
	Body      string
	Head      string
	Base      string
	State     string
	Merged    bool
	MergedAt  *time.Time
	AutoMerge string // merge method, when on
	Author    string
}

// AddFile puts a file on repo's default branch.
func (f *Fake) AddFile(repo, path, content string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.branch(repo, "main")[path] = content
}

// AddBranch makes a branch from main (later AddFileOn changes it).
func (f *Fake) AddBranch(repo, branch string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.copyBranch(repo, "main", branch)
}

// AddFileOn puts a file on a branch.
func (f *Fake) AddFileOn(repo, branch, path, content string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.branch(repo, branch)[path] = content
}

// File returns a file on a branch.
func (f *Fake) File(repo, branch, path string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.files[repo][branch][path]
	return c, ok
}

// Pulls returns repo's pull requests.
func (f *Fake) Pulls(repo string) []Pull {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Pull
	for _, p := range f.pulls[repo] {
		out = append(out, *p)
	}
	return out
}

// Merge merges a pull request, as GitHub does once checks pass.
func (f *Fake) Merge(repo string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.pulls[repo] {
		if p.Number == n {
			t := time.Now().UTC()
			p.State, p.Merged, p.MergedAt = "closed", true, &t
			for k, v := range f.files[repo][p.Head] {
				f.branch(repo, p.Base)[k] = v
			}
		}
	}
}

func (f *Fake) branch(repo, b string) map[string]string {
	if f.files[repo] == nil {
		f.files[repo] = map[string]map[string]string{}
	}
	if f.files[repo][b] == nil {
		f.files[repo][b] = map[string]string{}
	}
	return f.files[repo][b]
}

func sha(s string) string { h := sha1.Sum([]byte(s)); return hex.EncodeToString(h[:]) }

func (f *Fake) repo(name string) *Repo {
	for i := range f.Repos {
		if strings.EqualFold(f.Repos[i].FullName, name) {
			return &f.Repos[i]
		}
	}
	return nil
}

func (f *Fake) pullJSON(repo string, p *Pull) map[string]any {
	m := map[string]any{"number": p.Number, "html_url": fmt.Sprintf("%s/%s/pull/%d", f.base(), repo, p.Number), "node_id": fmt.Sprintf("PR_%s_%d", repo, p.Number),
		"state": p.State, "merged": p.Merged, "merged_at": p.MergedAt, "title": p.Title, "head": map[string]any{"ref": p.Head, "sha": p.Head},
		"base": map[string]any{"ref": p.Base, "sha": fmt.Sprintf("pr-%d-base", p.Number)}, "auto_merge": nil}
	if p.AutoMerge != "" {
		m["auto_merge"] = map[string]any{"merge_method": strings.ToLower(p.AutoMerge)}
	}
	return m
}

// repoAPI serves /repos/{owner}/{name}/... for a signed-in user.
func (f *Fake) repoAPI(w http.ResponseWriter, r *http.Request, rest string) {
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 2 {
		http.NotFound(w, r)
		return
	}
	name := parts[0] + "/" + parts[1]
	rp := f.repo(name)
	if rp == nil {
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		return
	}
	sub := ""
	if len(parts) == 3 {
		sub = parts[2]
	}
	write := func() bool {
		if !rp.Push {
			http.Error(w, `{"message":"Resource not accessible by integration"}`, http.StatusForbidden)
			return false
		}
		return true
	}
	switch {
	case sub == "" && r.Method == "GET":
		vis := "public"
		if rp.Private {
			vis = "private"
		}
		writeJSON(w, map[string]any{"full_name": rp.FullName, "default_branch": "main", "private": rp.Private, "visibility": vis,
			"allow_auto_merge": !f.AutoMergeOff, "allow_merge_commit": true, "allow_squash_merge": true,
			"permissions": map[string]bool{"push": rp.Push, "admin": rp.Admin}})
	case sub == "pulls" && r.Method == "GET":
		head := r.URL.Query().Get("head")
		var out []any
		for _, p := range f.pulls[name] {
			if p.State == "open" && (head == "" || strings.HasSuffix(head, ":"+p.Head)) {
				out = append(out, f.pullJSON(name, p))
			}
		}
		if out == nil {
			out = []any{}
		}
		writeJSON(w, out)
	case sub == "pulls" && r.Method == "POST":
		if !write() {
			return
		}
		var in struct{ Title, Head, Base, Body string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		if _, ok := f.files[name][in.Head]; !ok {
			http.Error(w, `{"message":"head branch missing"}`, http.StatusUnprocessableEntity)
			return
		}
		p := &Pull{Number: len(f.pulls[name]) + 1, Title: in.Title, Head: in.Head, Base: in.Base, Body: in.Body, State: "open", Author: f.User.Login}
		f.pulls[name] = append(f.pulls[name], p)
		// The base as it was when the pull request opened, for its files.
		f.copyBranch(name, in.Base, fmt.Sprintf("pr-%d-base", p.Number))
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, f.pullJSON(name, p))
	case strings.HasPrefix(sub, "pulls/") && r.Method == "PATCH":
		n, _ := strconv.Atoi(strings.TrimPrefix(sub, "pulls/"))
		var in struct {
			Body *string `json:"body"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		for i := range f.pulls[name] {
			if p := f.pulls[name][i]; p.Number == n {
				if in.Body != nil {
					p.Body = *in.Body
				}
				writeJSON(w, f.pullJSON(name, p))
				return
			}
		}
		http.NotFound(w, r)
	case strings.HasPrefix(sub, "pulls/") && strings.HasSuffix(sub, "/files") && r.Method == "GET":
		n, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(sub, "pulls/"), "/files"))
		var out []any
		for _, p := range f.pulls[name] {
			if p.Number != n {
				continue
			}
			base := f.files[name][fmt.Sprintf("pr-%d-base", n)]
			var paths []string
			for k, v := range f.files[name][p.Head] {
				if old, ok := base[k]; !ok || old != v {
					paths = append(paths, k)
				}
			}
			sort.Strings(paths)
			for _, k := range paths {
				st := "modified"
				if _, ok := base[k]; !ok {
					st = "added"
				}
				out = append(out, map[string]any{"filename": k, "status": st})
			}
		}
		if out == nil {
			out = []any{}
		}
		writeJSON(w, out)
	case strings.HasPrefix(sub, "pulls/") && r.Method == "GET":
		n, _ := strconv.Atoi(strings.TrimPrefix(sub, "pulls/"))
		for _, p := range f.pulls[name] {
			if p.Number == n {
				writeJSON(w, f.pullJSON(name, p))
				return
			}
		}
		http.NotFound(w, r)
	case sub == "branches" && r.Method == "GET":
		var out []any
		var names []string
		for b := range f.files[name] {
			names = append(names, b)
		}
		sort.Strings(names)
		if r.URL.Query().Get("page") != "" && r.URL.Query().Get("page") != "1" {
			names = nil
		}
		for _, b := range names {
			out = append(out, map[string]any{"name": b, "commit": map[string]any{"sha": "head-" + b}, "protected": b == "main"})
		}
		if out == nil {
			out = []any{}
		}
		writeJSON(w, out)
	case strings.HasPrefix(sub, "branches/") && r.Method == "GET":
		b := strings.TrimPrefix(sub, "branches/")
		if _, ok := f.files[name][b]; !ok {
			http.Error(w, `{"message":"Branch not found"}`, http.StatusNotFound)
			return
		}
		writeJSON(w, map[string]any{"name": b, "commit": map[string]any{"sha": "head-" + b}})
	case strings.HasPrefix(sub, "tarball/") && r.Method == "GET":
		b := strings.TrimPrefix(strings.TrimPrefix(sub, "tarball/"), "head-")
		files, ok := f.files[name][b]
		if !ok {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		f.Calls["tarball"]++
		w.Header().Set("Content-Type", "application/x-gzip")
		gz := gzip.NewWriter(w)
		tw := tar.NewWriter(gz)
		top := strings.ReplaceAll(name+"-"+b, "/", "-") + "/"
		_ = tw.WriteHeader(&tar.Header{Name: top, Typeflag: tar.TypeDir, Mode: 0o755})
		for p, c := range files {
			_ = tw.WriteHeader(&tar.Header{Name: top + p, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(c))})
			_, _ = tw.Write([]byte(c))
		}
		// A link and a path escaping the folder, which a download must skip.
		_ = tw.WriteHeader(&tar.Header{Name: top + "link.py", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"})
		_ = tw.WriteHeader(&tar.Header{Name: top + "../escape.py", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1})
		_, _ = tw.Write([]byte("x"))
		_ = tw.Close()
		_ = gz.Close()
	case strings.HasPrefix(sub, "contents/") && r.Method == "GET":
		path, ref := strings.TrimPrefix(sub, "contents/"), r.URL.Query().Get("ref")
		if ref == "" {
			ref = "main"
		}
		c, ok := f.files[name][ref][path]
		if !ok {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		writeJSON(w, map[string]any{"content": base64.StdEncoding.EncodeToString([]byte(c)), "encoding": "base64", "sha": sha(c)})
	case strings.HasPrefix(sub, "contents/") && r.Method == "PUT":
		if !write() {
			return
		}
		var in struct{ Message, Content, SHA, Branch string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.Branch == "" || in.Branch == "main" {
			http.Error(w, `{"message":"protected branch"}`, http.StatusConflict)
			return
		}
		path := strings.TrimPrefix(sub, "contents/")
		b, ok := f.files[name][in.Branch]
		if !ok {
			http.Error(w, `{"message":"no such branch"}`, http.StatusNotFound)
			return
		}
		if old, ok := b[path]; ok && sha(old) != in.SHA {
			http.Error(w, `{"message":"sha does not match"}`, http.StatusConflict)
			return
		}
		c, _ := base64.StdEncoding.DecodeString(in.Content)
		b[path] = string(c)
		f.commits++
		writeJSON(w, map[string]any{"commit": map[string]any{"sha": fmt.Sprintf("c%d", f.commits)}})
	case strings.HasPrefix(sub, "git/ref/heads/") && r.Method == "GET":
		b := strings.TrimPrefix(sub, "git/ref/heads/")
		if _, ok := f.files[name][b]; !ok {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]any{"object": map[string]any{"sha": "head-" + b}})
	case sub == "git/refs" && r.Method == "POST":
		if !write() {
			return
		}
		var in struct{ Ref, SHA string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		b := strings.TrimPrefix(in.Ref, "refs/heads/")
		if _, ok := f.files[name][b]; ok {
			http.Error(w, `{"message":"Reference already exists"}`, http.StatusUnprocessableEntity)
			return
		}
		f.copyBranch(name, strings.TrimPrefix(in.SHA, "head-"), b)
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, map[string]any{"ref": in.Ref})
	case strings.HasPrefix(sub, "git/refs/heads/") && r.Method == "PATCH":
		if !write() {
			return
		}
		var in struct{ SHA string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.copyBranch(name, strings.TrimPrefix(in.SHA, "head-"), strings.TrimPrefix(sub, "git/refs/heads/"))
		writeJSON(w, map[string]any{})
	default:
		http.NotFound(w, r)
	}
}

func (f *Fake) copyBranch(repo, from, to string) {
	src := f.branch(repo, from)
	dst := map[string]string{}
	for k, v := range src {
		dst[k] = v
	}
	f.files[repo][to] = dst
}

func (f *Fake) graphql(w http.ResponseWriter, r *http.Request) {
	if !f.authed(r) {
		http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
		return
	}
	var in struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	if !strings.Contains(in.Query, "enablePullRequestAutoMerge") {
		writeJSON(w, map[string]any{"errors": []any{map[string]string{"message": "unsupported in the fake"}}})
		return
	}
	if f.AutoMergeError != "" {
		writeJSON(w, map[string]any{"data": nil, "errors": []any{map[string]string{"message": f.AutoMergeError}}})
		return
	}
	id, _ := in.Variables["id"].(string)
	m, _ := in.Variables["m"].(string)
	for repo, ps := range f.pulls {
		for _, p := range ps {
			if fmt.Sprintf("PR_%s_%d", repo, p.Number) == id {
				p.AutoMerge = m
				writeJSON(w, map[string]any{"data": map[string]any{"enablePullRequestAutoMerge": map[string]any{"clientMutationId": nil}}})
				return
			}
		}
	}
	writeJSON(w, map[string]any{"errors": []any{map[string]string{"message": "Could not resolve to a node with the global id"}}})
}

// pullPage shows a pull request at /{owner}/{name}/pull/{n}, with a button
// that merges it as GitHub would once the repository's checks pass.
func (f *Fake) pullPage(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 4 || parts[2] != "pull" {
		http.NotFound(w, r)
		return
	}
	repo := parts[0] + "/" + parts[1]
	n, _ := strconv.Atoi(parts[3])
	var p *Pull
	for _, x := range f.pulls[repo] {
		if x.Number == n {
			p = x
		}
	}
	if p == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method == "POST" && len(parts) == 5 && parts[4] == "merge" {
		t := time.Now().UTC()
		p.State, p.Merged, p.MergedAt = "closed", true, &t
		for k, v := range f.files[repo][p.Head] {
			f.branch(repo, p.Base)[k] = v
		}
		http.Redirect(w, r, fmt.Sprintf("/%s/pull/%d", repo, n), http.StatusSeeOther)
		return
	}
	state := "Open"
	if p.Merged {
		state = "Merged"
	} else if p.AutoMerge != "" {
		state = "Open · auto-merge on (merges when the checks pass)"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!doctype html><body style="font:16px system-ui;margin:40px;max-width:900px"><p>Fake GitHub (not the real one)</p><h1>%s #%d</h1><p><b>%s</b> · opened by %s · %s ← %s</p><pre style="white-space:pre-wrap;background:#f4f4f4;padding:12px">%s</pre>`,
		html.EscapeString(p.Title), p.Number, html.EscapeString(state), html.EscapeString(p.Author), html.EscapeString(p.Base), html.EscapeString(p.Head), html.EscapeString(p.Body))
	if !p.Merged {
		fmt.Fprintf(w, `<form method="post" action="/%s/pull/%d/merge"><button style="font-size:16px;padding:8px 16px">Pretend the checks passed: merge</button></form>`, repo, n)
	}
	fmt.Fprint(w, `</body>`)
}

func (f *Fake) base() string {
	if f.PublicURL != "" {
		return f.PublicURL
	}
	return f.URL
}
