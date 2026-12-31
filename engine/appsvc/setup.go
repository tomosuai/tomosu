// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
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

type contentsFile struct {
	SHA      string `json:"sha"`
	Content  string `json:"content"`
	Encoding string `json:"encoding"`
}

func (f *contentsFile) bytes() ([]byte, bool) {
	if f.Encoding != "base64" {
		return nil, false
	}
	b, err := base64.StdEncoding.DecodeString(strings.NewReplacer("\n", "", "\r", "").Replace(f.Content))
	return b, err == nil
}

// openSetupPR opens the setup pull request in one repository, unless it is
// archived or empty, already has the workflow on its default branch, or
// already has a setup pull request open. It writes only to SetupBranch, and
// never merges. It reports what it did.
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

	var open []struct {
		Number int `json:"number"`
	}
	q := url.Values{"state": {"open"}, "head": {c.owner() + ":" + SetupBranch}, "per_page": {"1"}}
	if err := c.call(ctx, "setup", http.MethodGet, "/pulls?"+q.Encode(), nil, &open); err != nil {
		return "", fmt.Errorf("looking for an open setup pull request: %w", err)
	}
	if len(open) > 0 {
		return fmt.Sprintf("skipped: setup pull request #%d is open", open[0].Number), nil
	}

	// The branch, from the default branch's head; one left by an earlier
	// setup pull request that was closed is reused.
	err = c.call(ctx, "setup", http.MethodPost, "/git/refs", map[string]string{"ref": "refs/heads/" + SetupBranch, "sha": head.Object.SHA}, nil)
	reused := ghapp.IsStatus(err, http.StatusUnprocessableEntity)
	if err != nil && !reused {
		return "", fmt.Errorf("creating branch %s: %w", SetupBranch, err)
	}

	want := []byte(WorkflowYAML(base, s.cfg.WorkflowRef))
	put := map[string]string{
		"message": SetupPRTitle,
		"content": base64.StdEncoding.EncodeToString(want),
		"branch":  SetupBranch,
	}
	write := true
	if reused {
		var existing contentsFile
		err := c.call(ctx, "setup", http.MethodGet, contents+"?ref="+url.QueryEscape(SetupBranch), nil, &existing)
		switch {
		case err == nil:
			put["sha"] = existing.SHA
			if b, ok := existing.bytes(); ok && bytes.Equal(b, want) {
				write = false
			}
		case !ghapp.IsStatus(err, http.StatusNotFound):
			return "", fmt.Errorf("reading %s on %s: %w", workflowPath(), SetupBranch, err)
		}
	}
	if write {
		if err := c.call(ctx, "setup", http.MethodPut, contents, put, nil); err != nil {
			return "", fmt.Errorf("adding %s on %s: %w", workflowPath(), SetupBranch, err)
		}
	}

	var pr struct {
		Number int `json:"number"`
	}
	if err := c.call(ctx, "setup", http.MethodPost, "/pulls", map[string]any{
		"title": SetupPRTitle, "head": SetupBranch, "base": base, "body": s.setupPRBody(r.FullName, base),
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
