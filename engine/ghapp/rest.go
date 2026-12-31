// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ghapp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Small REST helpers shared by the callers of Client.API that work on one
// repository (the app service, app run and fix pull requests).

// RepoPath is the REST path of repository owner/name: /repos/OWNER/NAME,
// each part escaped.
func RepoPath(repo string) string {
	owner, name, _ := strings.Cut(repo, "/")
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name)
}

// EscapePath escapes each part of a slash-separated name (a branch, a file)
// for a URL path, keeping the slashes.
func EscapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// RepoRef is a repository as GitHub names it in a pull request's head or
// base.
type RepoRef struct {
	ID       int64  `json:"id,omitempty"`
	FullName string `json:"full_name"`
}

// FromFork says whether a pull request whose head repository is head comes
// from another repository than repo. A deleted fork (head nil) counts as one.
func FromFork(head *RepoRef, repo string) bool {
	return head == nil || !strings.EqualFold(head.FullName, repo)
}

// PullFromFork reads pull request n of repo and says whether it comes from
// a fork: its head repository is not its base repository (compared by id
// when GitHub gives both, else by name with repo), or was deleted.
func (c *Client) PullFromFork(ctx context.Context, token, repo string, n int) (bool, error) {
	var pr struct {
		Head struct {
			Repo *RepoRef `json:"repo"`
		} `json:"head"`
		Base struct {
			Repo *RepoRef `json:"repo"`
		} `json:"base"`
	}
	if err := c.API(ctx, http.MethodGet, fmt.Sprintf("%s/pulls/%d", RepoPath(repo), n), token, nil, &pr); err != nil {
		return false, err
	}
	head, base := pr.Head.Repo, pr.Base.Repo
	if head != nil && base != nil && head.ID > 0 && base.ID > 0 {
		return head.ID != base.ID, nil
	}
	return FromFork(head, repo), nil
}

// CommentPath is where comments on issue or pull request n of repo are
// posted.
func CommentPath(repo string, n int) string {
	return fmt.Sprintf("%s/issues/%d/comments", RepoPath(repo), n)
}

// Comment posts body as a new comment on issue or pull request n of repo,
// and returns the comment's page.
func (c *Client) Comment(ctx context.Context, token, repo string, n int, body string) (string, error) {
	var r struct {
		HTMLURL string `json:"html_url"`
	}
	err := c.API(ctx, http.MethodPost, CommentPath(repo, n), token, map[string]string{"body": body}, &r)
	return r.HTMLURL, err
}
