// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// SetupPRTitle is the setup pull request's title, and the message of the
// commit that adds the workflow.
var SetupPRTitle = "Add " + brand.DisplayName + " reliability checks"

// queueSetup opens setup pull requests for the repositories of an
// installation or installation_repositories event, off the request. At most
// SetupPRLimit repositories are looked at; the rest are logged.
func (s *Server) queueSetup(event string, in Installation, repos []Repository) {
	limit := s.cfg.SetupPRLimit
	if limit <= 0 || len(repos) == 0 {
		return
	}
	if in.Suspended {
		s.logf("setup: installation %d is suspended; no setup pull requests", in.ID)
		return
	}
	if len(repos) > limit {
		var rest []string
		for _, r := range repos[limit:] {
			rest = append(rest, r.FullName)
		}
		s.logf("setup: %s lists %d repositories; setup pull requests for the first %d only (limit), not for: %s",
			event, len(repos), limit, strings.Join(rest, ", "))
		repos = repos[:limit]
	}
	repos = append([]Repository(nil), repos...)
	s.queue.add("setup "+event, func(ctx context.Context) {
		for _, r := range repos {
			if ctx.Err() != nil {
				s.logf("setup: stopped before %s: %v", r.FullName, ctx.Err())
				return
			}
			outcome, err := s.openSetupPR(ctx, in.ID, r)
			if err != nil {
				s.logf("setup: %s: %v", r.FullName, err)
				continue
			}
			s.logf("setup: %s: %s", r.FullName, outcome)
		}
	})
}

// openSetupPR opens the setup pull request in one repository, unless it is
// archived or empty, already has the workflow on its default branch, or
// already has a setup pull request open. It writes only to a setup branch it
// has just created (never to one that was already there), and never merges.
// It reports what it did.
func (s *Server) openSetupPR(ctx context.Context, inst int64, r Repository) (string, error) {
	c, err := s.forRepo(inst, r.ID, r.FullName)
	if err != nil {
		return "", err
	}
	var info struct {
		Archived      bool   `json:"archived"`
		Disabled      bool   `json:"disabled"`
		DefaultBranch string `json:"default_branch"`
	}
	if err := c.call(ctx, "setup", http.MethodGet, "", nil, &info); err != nil {
		return "", fmt.Errorf("reading the repository: %w", err)
	}
	switch {
	case info.Archived:
		return "skipped: archived", nil
	case info.Disabled:
		return "skipped: disabled", nil
	case info.DefaultBranch == "":
		return "skipped: empty", nil
	}
	base := info.DefaultBranch

	var head struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	err = c.call(ctx, "setup", http.MethodGet, "/git/ref/heads/"+ghapp.EscapePath(base), nil, &head)
	if ghapp.IsStatus(err, http.StatusNotFound) || ghapp.IsStatus(err, http.StatusConflict) {
		return "skipped: empty", nil // GitHub answers 409 for a repository with no commits
	}
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", base, err)
	}
	if head.Object.SHA == "" {
		return "skipped: empty", nil
	}

	contents := "/contents/" + workflowPath()
	err = c.call(ctx, "setup", http.MethodGet, contents+"?ref="+url.QueryEscape(base), nil, nil)
	if err == nil {
		return "skipped: " + workflowPath() + " is already on " + base, nil
	}
	if !ghapp.IsStatus(err, http.StatusNotFound) {
		return "", fmt.Errorf("looking for %s: %w", workflowPath(), err)
	}

	if n, err := c.openSetupPull(ctx); err != nil {
		return "", fmt.Errorf("looking for an open setup pull request: %w", err)
	} else if n > 0 {
		return fmt.Sprintf("skipped: setup pull request #%d is open", n), nil
	}

	// A new branch from the default branch's head. A setup branch that is
	// already there (left by a closed setup pull request, or made by someone
	// else) is never written to: a fresh one named after the commit is made
	// instead, and when that one exists too the repository is skipped.
	branch := SetupBranch
	created, err := c.createBranch(ctx, branch, head.Object.SHA)
	if err == nil && !created {
		branch = freshSetupBranch(head.Object.SHA)
		created, err = c.createBranch(ctx, branch, head.Object.SHA)
	}
	if err != nil {
		return "", fmt.Errorf("creating branch %s: %w", branch, err)
	}
	if !created {
		return fmt.Sprintf("skipped: branches %s and %s already exist; delete them for a new setup pull request", SetupBranch, branch), nil
	}

	put := map[string]string{
		"message": SetupPRTitle,
		"content": base64.StdEncoding.EncodeToString([]byte(WorkflowYAML(base, s.cfg.WorkflowRef))),
		"branch":  branch,
	}
	if err := c.call(ctx, "setup", http.MethodPut, contents, put, nil); err != nil {
		return "", fmt.Errorf("adding %s on %s: %w", workflowPath(), branch, err)
	}

	var pr struct {
		Number int `json:"number"`
	}
	if err := c.call(ctx, "setup", http.MethodPost, "/pulls", map[string]any{
		"title": SetupPRTitle, "head": branch, "base": base, "body": s.setupPRBody(r.FullName, base),
	}, &pr); err != nil {
		return "", fmt.Errorf("opening the pull request: %w", err)
	}
	return fmt.Sprintf("opened setup pull request #%d", pr.Number), nil
}

// setupPRBody is the setup pull request's description. The badge is
// offered, never turned on: merging the pull request as it is publishes
// nothing.
func (s *Server) setupPRBody(fullName, base string) string {
	name := brand.DisplayName
	var b strings.Builder
	fmt.Fprintf(&b, "This adds `%s`, which runs %s in your own GitHub Actions runner on pull requests and on pushes to `%s`. Your code is not sent to %s.\n\n",
		workflowPath(), name, base, name)
	fmt.Fprintf(&b, "Once it is merged, people with write access can ask for fixes and explanations in pull requests: comment `/%s fix <finding>`, `/%s explain <finding>` or `/%s rescan`. Fixes arrive as pull requests for you to review; nothing is merged for you.\n\n",
		brand.ProductName, brand.ProductName, brand.ProductName)
	b.WriteString("**Optional PRI badge.** ")
	if s.cfg.BadgeBaseURL != "" {
		u := s.cfg.BadgeBaseURL
		b.WriteString("To show your repository's reliability score in the README, set `publish-badge: true` in the workflow file and add this line (or leave both out; you can add them later):\n\n")
		fmt.Fprintf(&b, "`[![PRI](%s/badge/%s.svg)](%s/report/%s)`\n\n", u, fullName, u, fullName)
	} else {
		b.WriteString("To show your repository's reliability score in the README, set `publish-badge: true` in the workflow file and add the badge line from the badge documentation (or leave it out; you can add it later).\n\n")
	}
	fmt.Fprintf(&b, "Publishing the badge sends the score, the commit and the scanner version to %s, linked to this repository's name; no code or findings. Merging this pull request as it is does not publish anything", name)
	if s.cfg.DocsURL != "" {
		fmt.Fprintf(&b, "; see %s", s.cfg.DocsURL)
	}
	b.WriteString(".\n")
	return b.String()
}

// freshSetupBranch is the setup branch used when SetupBranch already exists:
// SetupBranch-<the first 7 characters of the default branch's commit>.
func freshSetupBranch(sha string) string {
	if len(sha) > 7 {
		sha = sha[:7]
	}
	return SetupBranch + "-" + sha
}

// isSetupBranch says whether ref is SetupBranch or a fresh one made after it.
func isSetupBranch(ref string) bool {
	return ref == SetupBranch || strings.HasPrefix(ref, SetupBranch+"-")
}

// maxPullPages bounds how many pages of open pull requests (100 each) are
// looked through for an open setup pull request.
const maxPullPages = 10

// openSetupPull is the number of an open pull request from a setup branch
// of this repository (not a fork's), 0 when there is none.
func (c *repoClient) openSetupPull(ctx context.Context) (int, error) {
	for page := 1; page <= maxPullPages; page++ {
		var open []struct {
			Number int `json:"number"`
			Head   struct {
				Ref  string         `json:"ref"`
				Repo *ghapp.RepoRef `json:"repo"`
			} `json:"head"`
		}
		q := url.Values{"state": {"open"}, "per_page": {"100"}, "page": {strconv.Itoa(page)}}
		if err := c.call(ctx, "setup", http.MethodGet, "/pulls?"+q.Encode(), nil, &open); err != nil {
			return 0, err
		}
		for _, p := range open {
			if isSetupBranch(p.Head.Ref) && !ghapp.FromFork(p.Head.Repo, c.repo) {
				return p.Number, nil
			}
		}
		if len(open) < 100 {
			break
		}
	}
	return 0, nil
}

// createBranch creates branch at sha. created is false, with no error, when
// the branch is already there (GitHub answers 422); it is then left as it is.
func (c *repoClient) createBranch(ctx context.Context, branch, sha string) (created bool, err error) {
	err = c.call(ctx, "setup", http.MethodPost, "/git/refs", map[string]string{"ref": "refs/heads/" + branch, "sha": sha}, nil)
	if ghapp.IsStatus(err, http.StatusUnprocessableEntity) {
		return false, nil
	}
	return err == nil, err
}
