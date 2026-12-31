// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package apprun is what `app run` does on GitHub, in the repository's own
// GitHub Actions runner: it reads the run's event, keeps the default
// branch's baseline, compares a pull request's findings with its merge base,
// renders the check run, the pull request comment and the job summary, and
// talks to GitHub's REST API with the installation token the app service
// gives the run.
//
// The client below can only do what a scan and a fix need. It never merges,
// never updates or deletes a ref, and never pushes to a branch it did not
// just create: fixes are proposals in a pull request of their own.
package apprun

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
	"strconv"
	"strings"
)

// GitHub is a GitHub REST client with one installation token.
type GitHub struct {
	// API is the REST address, https://api.github.com or https://HOST/api/v3.
	API   string
	Token string
	HTTP  *http.Client
	// DryRun, when set, receives every write instead of GitHub: what would
	// be sent, never the token. Reads still go to GitHub.
	DryRun io.Writer
}

// APIError is GitHub's refusal. It carries GitHub's message, never the token.
type APIError struct {
	Method, Path string
	Status       int
	Message      string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("GitHub %s %s: HTTP %d: %s", e.Method, e.Path, e.Status, e.Message)
}

// IsStatus says whether err is GitHub answering with this status.
func IsStatus(err error, status int) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == status
}

func (g *GitHub) do(ctx context.Context, method, path string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	if method != http.MethodGet && g.DryRun != nil {
		fmt.Fprintf(g.DryRun, "dry run: would %s %s\n", method, path)
		if in != nil {
			var pretty bytes.Buffer
			if json.Indent(&pretty, body, "  ", "  ") == nil {
				fmt.Fprintf(g.DryRun, "  %s\n", pretty.String())
			}
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(g.API, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("Authorization", "Bearer "+g.Token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := g.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		// The URL holds no token; the error is safe to show.
		return fmt.Errorf("GitHub %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode/100 != 2 {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &e)
		msg := e.Message
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return &APIError{Method: method, Path: path, Status: resp.StatusCode, Message: msg}
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("GitHub %s %s: the answer was not understood", method, path)
	}
	return nil
}

func repoPath(repo string) string {
	owner, name, _ := strings.Cut(repo, "/")
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name)
}

// ── Pull requests ────────────────────────────────────────────────────────────

// Pull is the part of a pull request app run reads.
type Pull struct {
	Number  int     `json:"number"`
	State   string  `json:"state"`
	Title   string  `json:"title"`
	HTMLURL string  `json:"html_url"`
	Head    PullRef `json:"head"`
	Base    PullRef `json:"base"`
}

// PullRef is one side of a pull request.
type PullRef struct {
	SHA  string    `json:"sha"`
	Ref  string    `json:"ref"`
	Repo *RepoName `json:"repo"`
}

// RepoName is a repository as GitHub names it.
type RepoName struct {
	FullName string `json:"full_name"`
}

// FromFork says whether the pull request's head is in another repository
// than repo (a deleted fork counts as one).
func (p *Pull) FromFork(repo string) bool {
	return p.Head.Repo == nil || !strings.EqualFold(p.Head.Repo.FullName, repo)
}

// PullRequest reads pull request n.
func (g *GitHub) PullRequest(ctx context.Context, repo string, n int) (*Pull, error) {
	var p Pull
	if err := g.do(ctx, http.MethodGet, repoPath(repo)+"/pulls/"+strconv.Itoa(n), nil, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// OpenPull opens a pull request from head into base. Its head is always a
// branch this run just created.
func (g *GitHub) OpenPull(ctx context.Context, repo, title, head, base, body string) (*Pull, error) {
	var p Pull
	err := g.do(ctx, http.MethodPost, repoPath(repo)+"/pulls", map[string]any{"title": title, "head": head, "base": base, "body": body}, &p)
	return &p, err
}

// ── Check runs ───────────────────────────────────────────────────────────────

// AnnotationsPerCall is GitHub's limit of annotations in one request.
const AnnotationsPerCall = 50

// Annotation is a check run annotation.
type Annotation struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Level     string `json:"annotation_level"`
	Title     string `json:"title,omitempty"`
	Message   string `json:"message"`
}

// CheckAction is a button on a check run.
type CheckAction struct {
	Label       string `json:"label"`
	Description string `json:"description"`
	Identifier  string `json:"identifier"`
}

// CheckRun is a finished check run to post.
type CheckRun struct {
	Name, HeadSHA, Conclusion string
	Title, Summary            string
	Annotations               []Annotation
	Actions                   []CheckAction
}

// maxSummary is GitHub's limit on a check run's summary.
const maxSummary = 65535

// PostCheckRun creates the check run and adds its annotations, 50 a request;
// the run is completed with the last request. It returns the run's page.
func (g *GitHub) PostCheckRun(ctx context.Context, repo string, cr CheckRun) (string, error) {
	batches := [][]Annotation{nil}
	if len(cr.Annotations) > 0 {
		batches = batches[:0]
		for i := 0; i < len(cr.Annotations); i += AnnotationsPerCall {
			batches = append(batches, cr.Annotations[i:min(i+AnnotationsPerCall, len(cr.Annotations))])
		}
	}
	summary := cr.Summary
	if len(summary) > maxSummary {
		summary = summary[:maxSummary-20] + "\n\n…(cut)"
	}
	output := func(anns []Annotation) map[string]any {
		o := map[string]any{"title": cr.Title, "summary": summary}
		if len(anns) > 0 {
			o["annotations"] = anns
		}
		return o
	}
	finish := func(b map[string]any) {
		b["status"], b["conclusion"] = "completed", cr.Conclusion
		if len(cr.Actions) > 0 {
			b["actions"] = cr.Actions
		}
	}
	first := map[string]any{"name": cr.Name, "head_sha": cr.HeadSHA, "output": output(batches[0])}
	if len(batches) == 1 {
		finish(first)
	} else {
		first["status"] = "in_progress"
	}
	var created struct {
		ID      int64  `json:"id"`
		HTMLURL string `json:"html_url"`
	}
	if err := g.do(ctx, http.MethodPost, repoPath(repo)+"/check-runs", first, &created); err != nil {
		return "", err
	}
	for i := 1; i < len(batches); i++ {
		b := map[string]any{"output": output(batches[i])}
		if i == len(batches)-1 {
			finish(b)
		}
		if err := g.do(ctx, http.MethodPatch, repoPath(repo)+"/check-runs/"+strconv.FormatInt(created.ID, 10), b, nil); err != nil {
			return created.HTMLURL, err
		}
	}
	return created.HTMLURL, nil
}

// ── Comments ─────────────────────────────────────────────────────────────────

type comment struct {
	ID      int64  `json:"id"`
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
	User    struct {
		Type string `json:"type"`
	} `json:"user"`
}

// maxCommentPages bounds how far back the marked comment is looked for.
const maxCommentPages = 10

// UpsertComment keeps one comment on pull request n: the bot comment that
// starts with marker is updated in place; without one, a comment is created
// when create is true. It returns the comment's page ("" when none).
func (g *GitHub) UpsertComment(ctx context.Context, repo string, n int, marker, body string, create bool) (string, error) {
	var found *comment
	for page := 1; page <= maxCommentPages; page++ {
		var cs []comment
		path := fmt.Sprintf("%s/issues/%d/comments?per_page=100&page=%d", repoPath(repo), n, page)
		if err := g.do(ctx, http.MethodGet, path, nil, &cs); err != nil {
			return "", err
		}
		for i := range cs {
			// Only a bot's: a person quoting the marker is never edited.
			if cs[i].User.Type == "Bot" && strings.HasPrefix(strings.TrimSpace(cs[i].Body), marker) {
				found = &cs[i]
			}
		}
		if len(cs) < 100 {
			break
		}
	}
	if found != nil {
		var c comment
		if err := g.do(ctx, http.MethodPatch, fmt.Sprintf("%s/issues/comments/%d", repoPath(repo), found.ID), map[string]string{"body": body}, &c); err != nil {
			return "", err
		}
		return firstNonEmpty(c.HTMLURL, found.HTMLURL), nil
	}
	if !create {
		return "", nil
	}
	return g.Comment(ctx, repo, n, body)
}

// Comment posts a new comment on pull request (or issue) n.
func (g *GitHub) Comment(ctx context.Context, repo string, n int, body string) (string, error) {
	var c comment
	err := g.do(ctx, http.MethodPost, fmt.Sprintf("%s/issues/%d/comments", repoPath(repo), n), map[string]string{"body": body}, &c)
	return c.HTMLURL, err
}

// ── Git data: a commit made by the app, on a new branch ──────────────────────

// TreeEntry is one file of a new tree.
type TreeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
}

type shaOnly struct {
	SHA string `json:"sha"`
}

// CreateBlob stores a file's new content.
func (g *GitHub) CreateBlob(ctx context.Context, repo string, content []byte) (string, error) {
	var r shaOnly
	err := g.do(ctx, http.MethodPost, repoPath(repo)+"/git/blobs",
		map[string]string{"content": base64.StdEncoding.EncodeToString(content), "encoding": "base64"}, &r)
	return r.SHA, err
}

// CreateTree makes a tree: baseTree with entries replaced.
func (g *GitHub) CreateTree(ctx context.Context, repo, baseTree string, entries []TreeEntry) (string, error) {
	var r shaOnly
	err := g.do(ctx, http.MethodPost, repoPath(repo)+"/git/trees", map[string]any{"base_tree": baseTree, "tree": entries}, &r)
	return r.SHA, err
}

// CreateCommit makes a commit; with an installation token its author is
// the app.
func (g *GitHub) CreateCommit(ctx context.Context, repo, message, tree string, parents []string) (string, error) {
	var r shaOnly
	err := g.do(ctx, http.MethodPost, repoPath(repo)+"/git/commits", map[string]any{"message": message, "tree": tree, "parents": parents}, &r)
	return r.SHA, err
}

// ErrBranchExists is CreateBranch finding the branch already there: it is
// never moved.
var ErrBranchExists = errors.New("the branch already exists")

// CreateBranch creates a new branch at sha. An existing branch is an error,
// never an update.
func (g *GitHub) CreateBranch(ctx context.Context, repo, branch, sha string) error {
	err := g.do(ctx, http.MethodPost, repoPath(repo)+"/git/refs", map[string]string{"ref": "refs/heads/" + branch, "sha": sha}, nil)
	if IsStatus(err, http.StatusUnprocessableEntity) {
		return ErrBranchExists
	}
	return err
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
