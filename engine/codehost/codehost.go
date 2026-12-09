// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package codehost talks to GitHub, GitLab and Bitbucket: checking a
// connection, posting one pull/merge request comment that is updated in place
// (found by a hidden marker), publishing native scan reports (Bitbucket Code
// Insights), and opening contribution pull requests (GitHub).
//
// Every call is made with a token the customer configured, only when a person
// or their CI asks for it. A repository that is public never receives runtime
// evidence: callers check Public before deciding what to post.
package codehost

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/safehttp"
)

// Marker identifies the engine's own comment so it is updated, not repeated.
const Marker = "<!-- reliability-scan-summary -->"

// Host is one code host.
type Host interface {
	// Name is github, gitlab or bitbucket.
	Name() string
	// Check confirms the token can read the repository and reports whether
	// the repository is public.
	Check(ctx context.Context) (public bool, desc string, err error)
	// UpsertComment posts body on a pull/merge request, replacing the
	// engine's earlier comment there. It returns the comment's URL or id.
	UpsertComment(ctx context.Context, number int, body string) (string, error)
}

type client struct {
	base    string
	headers map[string]string
	http    *http.Client
}

func newClient(base string, headers map[string]string) client {
	return client{base: strings.TrimRight(base, "/"), headers: headers, http: safehttp.Guard(&http.Client{Timeout: 30 * time.Second})}
}

// APIError is a non-2xx answer.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	msg := strings.TrimSpace(e.Body)
	if len(msg) > 300 {
		msg = msg[:300] + "…"
	}
	switch e.Status {
	case 401:
		return "the token was refused (401): check that it is set and not expired"
	case 403:
		return "the token lacks permission (403): " + msg
	case 404:
		return "not found (404): check the repository name and that the token can see it"
	}
	return fmt.Sprintf("the code host answered %d: %s", e.Status, msg)
}

func (c client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if res.StatusCode/100 != 2 {
		return &APIError{Status: res.StatusCode, Body: string(b)}
	}
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}

// --- GitHub ---

// GitHub is a repository on GitHub (or GitHub Enterprise via APIURL).
type GitHub struct {
	c    client
	Repo string // owner/name
}

// NewGitHub returns a GitHub client. api "" means https://api.github.com.
func NewGitHub(api, repo, token string) *GitHub {
	if api == "" {
		api = "https://api.github.com"
	}
	return &GitHub{c: newClient(api, map[string]string{"Authorization": "Bearer " + token, "X-GitHub-Api-Version": "2022-11-28"}), Repo: repo}
}

func (g *GitHub) Name() string { return "github" }

func (g *GitHub) Check(ctx context.Context) (bool, string, error) {
	var r struct {
		FullName      string `json:"full_name"`
		Private       bool   `json:"private"`
		Visibility    string `json:"visibility"`
		DefaultBranch string `json:"default_branch"`
	}
	if err := g.c.do(ctx, "GET", "/repos/"+g.Repo, nil, &r); err != nil {
		return false, "", err
	}
	return !r.Private, fmt.Sprintf("%s (%s, default branch %s)", r.FullName, visibility(!r.Private), r.DefaultBranch), nil
}

func (g *GitHub) UpsertComment(ctx context.Context, number int, body string) (string, error) {
	var cs []struct {
		ID      int64  `json:"id"`
		Body    string `json:"body"`
		HTMLURL string `json:"html_url"`
	}
	path := fmt.Sprintf("/repos/%s/issues/%d/comments", g.Repo, number)
	if err := g.c.do(ctx, "GET", path+"?per_page=100", nil, &cs); err != nil {
		return "", err
	}
	var out struct {
		HTMLURL string `json:"html_url"`
	}
	for _, c := range cs {
		if strings.Contains(c.Body, Marker) {
			err := g.c.do(ctx, "PATCH", fmt.Sprintf("/repos/%s/issues/comments/%d", g.Repo, c.ID), map[string]string{"body": body}, &out)
			return out.HTMLURL, err
		}
	}
	err := g.c.do(ctx, "POST", path, map[string]string{"body": body}, &out)
	return out.HTMLURL, err
}

// PullRequest opens a pull request adding files on a new branch. It never
// pushes to an existing branch.
func (g *GitHub) PullRequest(ctx context.Context, branch, title, body, message string, files map[string]string) (string, int, error) {
	var repo struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := g.c.do(ctx, "GET", "/repos/"+g.Repo, nil, &repo); err != nil {
		return "", 0, err
	}
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := g.c.do(ctx, "GET", "/repos/"+g.Repo+"/git/ref/heads/"+url.PathEscape(repo.DefaultBranch), nil, &ref); err != nil {
		return "", 0, err
	}
	if err := g.c.do(ctx, "POST", "/repos/"+g.Repo+"/git/refs", map[string]string{"ref": "refs/heads/" + branch, "sha": ref.Object.SHA}, nil); err != nil {
		return "", 0, err
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		in := map[string]string{"message": message, "branch": branch, "content": base64.StdEncoding.EncodeToString([]byte(files[p]))}
		if err := g.c.do(ctx, "PUT", "/repos/"+g.Repo+"/contents/"+escapePath(p), in, nil); err != nil {
			return "", 0, err
		}
	}
	var pr struct {
		HTMLURL string `json:"html_url"`
		Number  int    `json:"number"`
	}
	err := g.c.do(ctx, "POST", "/repos/"+g.Repo+"/pulls", map[string]string{"title": title, "head": branch, "base": repo.DefaultBranch, "body": body}, &pr)
	return pr.HTMLURL, pr.Number, err
}

// PullState returns open, merged or closed.
func (g *GitHub) PullState(ctx context.Context, number int) (string, error) {
	var pr struct {
		State  string `json:"state"`
		Merged bool   `json:"merged"`
	}
	if err := g.c.do(ctx, "GET", fmt.Sprintf("/repos/%s/pulls/%d", g.Repo, number), nil, &pr); err != nil {
		return "", err
	}
	if pr.Merged {
		return "merged", nil
	}
	return pr.State, nil
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

// --- GitLab ---

// GitLab is a project on GitLab.com or a self-managed instance.
type GitLab struct {
	c       client
	Project string // id or path (group/name)
}

// NewGitLab returns a GitLab client. api is the v4 API URL
// ("https://gitlab.com/api/v4" when empty).
func NewGitLab(api, project, token string) *GitLab {
	if api == "" {
		api = "https://gitlab.com/api/v4"
	}
	return &GitLab{c: newClient(api, map[string]string{"PRIVATE-TOKEN": token}), Project: project}
}

func (g *GitLab) Name() string { return "gitlab" }

func (g *GitLab) path() string { return "/projects/" + url.PathEscape(g.Project) }

func (g *GitLab) Check(ctx context.Context) (bool, string, error) {
	var p struct {
		Path       string `json:"path_with_namespace"`
		Visibility string `json:"visibility"`
	}
	if err := g.c.do(ctx, "GET", g.path(), nil, &p); err != nil {
		return false, "", err
	}
	public := p.Visibility == "public"
	return public, fmt.Sprintf("%s (%s)", p.Path, visibility(public)), nil
}

func (g *GitLab) UpsertComment(ctx context.Context, number int, body string) (string, error) {
	var ns []struct {
		ID   int64  `json:"id"`
		Body string `json:"body"`
	}
	path := fmt.Sprintf("%s/merge_requests/%d/notes", g.path(), number)
	if err := g.c.do(ctx, "GET", path+"?per_page=100", nil, &ns); err != nil {
		return "", err
	}
	var out struct {
		ID int64 `json:"id"`
	}
	for _, n := range ns {
		if strings.Contains(n.Body, Marker) {
			err := g.c.do(ctx, "PUT", fmt.Sprintf("%s/%d", path, n.ID), map[string]string{"body": body}, &out)
			return fmt.Sprintf("note %d", out.ID), err
		}
	}
	err := g.c.do(ctx, "POST", path, map[string]string{"body": body}, &out)
	return fmt.Sprintf("note %d", out.ID), err
}

// --- Bitbucket ---

// Bitbucket is a repository on Bitbucket Cloud.
type Bitbucket struct {
	c                     client
	Workspace, Repository string
}

// NewBitbucket returns a Bitbucket client. api "" means
// https://api.bitbucket.org/2.0. token is a repository or workspace access
// token (Bearer).
func NewBitbucket(api, workspace, repo, token string) *Bitbucket {
	if api == "" {
		api = "https://api.bitbucket.org/2.0"
	}
	return &Bitbucket{c: newClient(api, map[string]string{"Authorization": "Bearer " + token}), Workspace: workspace, Repository: repo}
}

func (b *Bitbucket) Name() string { return "bitbucket" }

func (b *Bitbucket) path() string {
	return "/repositories/" + url.PathEscape(b.Workspace) + "/" + url.PathEscape(b.Repository)
}

func (b *Bitbucket) Check(ctx context.Context) (bool, string, error) {
	var r struct {
		FullName  string `json:"full_name"`
		IsPrivate bool   `json:"is_private"`
	}
	if err := b.c.do(ctx, "GET", b.path(), nil, &r); err != nil {
		return false, "", err
	}
	return !r.IsPrivate, fmt.Sprintf("%s (%s)", r.FullName, visibility(!r.IsPrivate)), nil
}

func (b *Bitbucket) UpsertComment(ctx context.Context, number int, body string) (string, error) {
	var page struct {
		Values []struct {
			ID      int64 `json:"id"`
			Content struct {
				Raw string `json:"raw"`
			} `json:"content"`
		} `json:"values"`
	}
	path := fmt.Sprintf("%s/pullrequests/%d/comments", b.path(), number)
	if err := b.c.do(ctx, "GET", path+"?pagelen=100", nil, &page); err != nil {
		return "", err
	}
	in := map[string]any{"content": map[string]string{"raw": body}}
	var out struct {
		ID int64 `json:"id"`
	}
	for _, c := range page.Values {
		if strings.Contains(c.Content.Raw, Marker) {
			err := b.c.do(ctx, "PUT", fmt.Sprintf("%s/%d", path, c.ID), in, &out)
			return fmt.Sprintf("comment %d", out.ID), err
		}
	}
	err := b.c.do(ctx, "POST", path, in, &out)
	return fmt.Sprintf("comment %d", out.ID), err
}

// Report is a Bitbucket Code Insights report and its annotations.
type Report struct {
	ID          string       `json:"-"`
	Title       string       `json:"title"`
	Details     string       `json:"details"`
	ReportType  string       `json:"report_type"`
	Reporter    string       `json:"reporter"`
	Result      string       `json:"result"`
	Data        []ReportData `json:"data,omitempty"`
	Annotations []Annotation `json:"-"`
}

// ReportData is one figure shown on the report.
type ReportData struct {
	Title string `json:"title"`
	Type  string `json:"type"`
	Value any    `json:"value"`
}

// Annotation is one finding on a line.
type Annotation struct {
	ExternalID     string `json:"external_id"`
	AnnotationType string `json:"annotation_type"`
	Summary        string `json:"summary"`
	Details        string `json:"details,omitempty"`
	Path           string `json:"path"`
	Line           int    `json:"line"`
	Severity       string `json:"severity"`
}

// PublishReport replaces the report on a commit and its annotations.
func (b *Bitbucket) PublishReport(ctx context.Context, commit string, r Report) error {
	base := fmt.Sprintf("%s/commit/%s/reports/%s", b.path(), url.PathEscape(commit), url.PathEscape(r.ID))
	if err := b.c.do(ctx, "PUT", base, r, nil); err != nil {
		return err
	}
	for i := 0; i < len(r.Annotations); i += 100 {
		end := min(i+100, len(r.Annotations))
		if err := b.c.do(ctx, "POST", base+"/annotations", r.Annotations[i:end], nil); err != nil {
			return err
		}
	}
	return nil
}

func visibility(public bool) string {
	if public {
		return "public"
	}
	return "private"
}

// ErrPublic is returned when something must not go to a public repository.
var ErrPublic = errors.New("the repository is public")
