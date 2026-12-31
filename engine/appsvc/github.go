// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/tomosuai/tomosu/engine/ghapp"
)

// ServicePermissions are the permissions of the tokens the service mints
// for its own calls, each for one repository and only for the call that
// needs it:
//   - setup: open the setup pull request (a branch, the workflow file, the
//     pull request). Writing a file under .github/workflows needs workflows.
//   - dispatch: check who may run a command (metadata) and start the
//     workflow (actions).
//   - reply: react to a command, read a pull request to see whether it is
//     from a fork, and answer on it. GitHub takes pull requests write for
//     reactions to and comments on a pull request's conversation.
var ServicePermissions = map[string]map[string]string{
	"setup":    {"contents": "write", "workflows": "write", "pull_requests": "write", "metadata": "read"},
	"dispatch": {"actions": "write", "metadata": "read"},
	"reply":    {"pull_requests": "write", "metadata": "read"},
}

var (
	fullNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	loginPattern    = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})(?:\[bot\])?$`)
)

// repoClient calls GitHub for one repository with tokens of the app's
// installation scoped to that repository. Each scope's token is minted on
// first use and kept for the rest of the piece of work only.
type repoClient struct {
	s      *Server
	inst   int64
	repoID int64
	repo   string // owner/name
	tokens map[string]string
}

func (s *Server) forRepo(inst, repoID int64, fullName string) (*repoClient, error) {
	if inst <= 0 || repoID <= 0 || !fullNamePattern.MatchString(fullName) || strings.Contains(fullName, "..") {
		return nil, fmt.Errorf("no usable installation or repository (installation %d, repository %d %q)", inst, repoID, fullName)
	}
	return &repoClient{s: s, inst: inst, repoID: repoID, repo: fullName, tokens: map[string]string{}}, nil
}

func (c *repoClient) owner() string { o, _, _ := strings.Cut(c.repo, "/"); return o }

func (c *repoClient) token(ctx context.Context, scope string) (string, error) {
	if t, ok := c.tokens[scope]; ok {
		return t, nil
	}
	perms, ok := ServicePermissions[scope]
	if !ok {
		return "", fmt.Errorf("unknown token scope %q", scope)
	}
	tok, err := c.s.gh.ScopedInstallationToken(ctx, c.s.app, c.inst, ghapp.TokenScope{
		RepositoryIDs: []int64{c.repoID}, Permissions: maps.Clone(perms)})
	if err != nil {
		return "", fmt.Errorf("token (%s): %w", scope, err)
	}
	c.tokens[scope] = tok.Token
	return tok.Token, nil
}

// call sends method to /repos/{owner}/{name}{path} with scope's token.
func (c *repoClient) call(ctx context.Context, scope, method, path string, in, out any) error {
	tok, err := c.token(ctx, scope)
	if err != nil {
		return err
	}
	return c.s.gh.API(ctx, method, "/repos/"+c.repo+path, tok, in, out)
}

// escapeRef escapes each part of a branch name for a URL path.
func escapeRef(ref string) string {
	parts := strings.Split(ref, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// defaultBranch is given when the event named it, else asked of GitHub.
func (c *repoClient) defaultBranch(ctx context.Context, given, scope string) (string, error) {
	if given != "" {
		return given, nil
	}
	var r struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := c.call(ctx, scope, http.MethodGet, "", nil, &r); err != nil {
		return "", err
	}
	if r.DefaultBranch == "" {
		return "", errors.New("the repository has no default branch")
	}
	return r.DefaultBranch, nil
}

// canWrite reports whether login has write access (write, maintain or
// admin) to the repository.
func (c *repoClient) canWrite(ctx context.Context, login string) (bool, error) {
	if !loginPattern.MatchString(login) {
		return false, nil
	}
	var p struct {
		Permission string `json:"permission"`
		RoleName   string `json:"role_name"`
	}
	err := c.call(ctx, "dispatch", http.MethodGet, "/collaborators/"+url.PathEscape(login)+"/permission", nil, &p)
	if ghapp.IsStatus(err, http.StatusNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, v := range []string{p.Permission, p.RoleName} {
		switch v {
		case "admin", "maintain", "write":
			return true, nil
		}
	}
	return false, nil
}

// errNoWorkflow: the workflow is not on the default branch.
// errWorkflowRefused: it is there, but takes no workflow_dispatch with
// these inputs (an older or edited file).
var (
	errNoWorkflow      = errors.New("the workflow file is not on the default branch")
	errWorkflowRefused = errors.New("the workflow does not accept the command")
)

// dispatch starts the workflow on the default branch with inputs.
func (c *repoClient) dispatch(ctx context.Context, branch string, inputs map[string]string) error {
	err := c.call(ctx, "dispatch", http.MethodPost, "/actions/workflows/"+url.PathEscape(WorkflowFile)+"/dispatches",
		map[string]any{"ref": branch, "inputs": inputs}, nil)
	switch {
	case ghapp.IsStatus(err, http.StatusNotFound):
		return errNoWorkflow
	case ghapp.IsStatus(err, http.StatusUnprocessableEntity):
		return fmt.Errorf("%w: %v", errWorkflowRefused, err)
	}
	return err
}

// comment posts body on issue or pull request n.
func (c *repoClient) comment(ctx context.Context, n int, body string) error {
	return c.call(ctx, "reply", http.MethodPost, fmt.Sprintf("/issues/%d/comments", n), map[string]string{"body": body}, nil)
}

// react adds content (eyes, …) to an issue or pull request comment.
func (c *repoClient) react(ctx context.Context, commentID int64, content string) error {
	return c.call(ctx, "reply", http.MethodPost, fmt.Sprintf("/issues/comments/%d/reactions", commentID), map[string]string{"content": content}, nil)
}

// fromFork reports whether pull request n comes from another repository
// (or from one that was deleted).
func (c *repoClient) fromFork(ctx context.Context, n int) (bool, error) {
	var pr struct {
		Head struct {
			Repo *struct {
				FullName string `json:"full_name"`
			} `json:"repo"`
		} `json:"head"`
	}
	if err := c.call(ctx, "reply", http.MethodGet, fmt.Sprintf("/pulls/%d", n), nil, &pr); err != nil {
		return false, err
	}
	return pr.Head.Repo == nil || !strings.EqualFold(pr.Head.Repo.FullName, c.repo), nil
}
