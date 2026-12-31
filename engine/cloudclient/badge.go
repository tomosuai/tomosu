// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"context"
	"net/http"
	"net/url"

	"github.com/tomosuai/tomosu/engine/pri"
)

// The public PRI badge: a maintainer publishes a repository's PRI, linked to
// the repository's name, so it can be shown in its README. Publishing is a
// separate, explicit choice from the PRI channel: it is the only call that
// names a repository, and only one the person proved they maintain.

// BadgePayload is everything a badge publish sends. There is deliberately no
// field for findings, file names or the person publishing.
type BadgePayload struct {
	Repository    string            `json:"repository"` // owner/name on GitHub
	Commit        string            `json:"commit"`
	Branch        string            `json:"branch"`
	EngineVersion string            `json:"engine_version,omitempty"`
	RulesVersion  string            `json:"rules_version,omitempty"`
	ScannedAt     string            `json:"scanned_at"`
	Target        pri.TargetPayload `json:"target"`
}

// BadgePass is what the cloud hands back after a browser sign-in proved the
// person may publish (or remove) a repository's badge: a short-lived,
// single-use pass for that one repository.
type BadgePass struct {
	Pass          string `json:"pass"`
	ExpiresAt     string `json:"expires_at"`
	Action        string `json:"action"`
	Repository    string `json:"repository"`
	RepositoryID  string `json:"repository_id"`
	DefaultBranch string `json:"default_branch"`
	Commit        string `json:"commit"`
}

// BadgeResult is the published score and the line to paste in a README.
type BadgeResult struct {
	Repository string `json:"repository"`
	PRI        int    `json:"pri"`
	Band       string `json:"band"`
	Color      string `json:"color"`
	Label      string `json:"label"`
	BadgeURL   string `json:"badge_url"`
	ReportURL  string `json:"report_url"`
	Markdown   string `json:"markdown"`
}

// BadgeStartURL is where the browser goes to sign in with GitHub for a badge
// action. commit is empty for "unpublish".
func (c *Client) BadgeStartURL(action, repo, commit, state, challenge, returnURL string) string {
	q := url.Values{"action": {action}, "repo": {repo}, "state": {state}, "challenge": {challenge}, "return": {returnURL}}
	if commit != "" {
		q.Set("commit", commit)
	}
	return c.base.String() + "/api/v1/badge/auth/start?" + q.Encode()
}

// BadgeExchange trades the one-time code from the browser for a pass.
func (c *Client) BadgeExchange(ctx context.Context, code, verifier string) (BadgePass, error) {
	var p BadgePass
	err := c.do(ctx, http.MethodPost, "/api/v1/badge/pass", "", 1, map[string]string{"code": code, "verifier": verifier}, &p)
	return p, err
}

// BadgePublish sends a badge with a pass or a GitHub Actions token. One
// attempt only: a pass works once.
func (c *Client) BadgePublish(ctx context.Context, token string, p BadgePayload) (BadgeResult, error) {
	var r BadgeResult
	err := c.do(ctx, http.MethodPost, "/api/v1/badge/publish", token, 1, p, &r)
	return r, err
}

// BadgePreviewPayload asks what a pull request would do to a repository's
// PRI ("PRI if merged"): the nameless facts of the merge base and of the
// pull request's head. Base is null when the base could not be scored.
// Like a publish it names the repository and nothing else; the cloud scores
// both and stores nothing.
type BadgePreviewPayload struct {
	Repository string             `json:"repository"`
	Base       *pri.TargetPayload `json:"base"`
	Head       pri.TargetPayload  `json:"head"`
}

// BadgeScore is one scored side of a preview.
type BadgeScore struct {
	PRI   int    `json:"pri"`
	Band  string `json:"band"`
	Color string `json:"color"`
}

// BadgePreviewResult is the preview's answer. Base is nil when no base was
// sent (or the cloud could not score it).
type BadgePreviewResult struct {
	Base *BadgeScore `json:"base"`
	Head *BadgeScore `json:"head"`
}

// BadgePreview scores a pull request's base and head with a GitHub Actions
// token. One attempt: the answer is a nicety, never worth holding a run up.
func (c *Client) BadgePreview(ctx context.Context, token string, p BadgePreviewPayload) (BadgePreviewResult, error) {
	var r BadgePreviewResult
	err := c.do(ctx, http.MethodPost, "/api/v1/badge/preview", token, 1, p, &r)
	return r, err
}

// BadgeUnpublish takes a repository's badge and report down.
func (c *Client) BadgeUnpublish(ctx context.Context, token, repo string) error {
	return c.do(ctx, http.MethodPost, "/api/v1/badge/unpublish", token, 1, map[string]string{"repository": repo}, nil)
}

// BadgeClient is a client for the badge calls, with this link's address,
// proxy and certificate settings. It fails while the cloud is off. Unlike
// every other call it sends no install id: a badge names a repository, so
// nothing may tie it to a computer.
func (l *Link) BadgeClient() (*Client, error) {
	c, err := l.client()
	if err != nil {
		return nil, err
	}
	c.installID = ""
	return c, nil
}
