// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixpr

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"

	"github.com/tomosuai/tomosu/engine/ghapp"
)

// FileAt reads one file of a repository from GitHub with the person's token,
// as it is on the given branch (the repository's default branch when branch
// is empty). The CI/CD check uses it to see whether a corrected fix applies to
// the code as it is now, before any branch or pull request exists.
func FileAt(ctx context.Context, hosts ghapp.Hosts, token, repo, branch, file string) ([]byte, error) {
	repo = ghapp.NormalizeRepo(repo, hosts.Web)
	if repo == "" || file == "" {
		return nil, fmt.Errorf("%w: %q", ErrNotGitHub, repo)
	}
	cl := ghapp.NewClient(hosts)
	if branch == "" {
		var info repoInfo
		if err := cl.API(ctx, "GET", "/repos/"+repo, token, nil, &info); err != nil {
			return nil, err
		}
		branch = info.DefaultBranch
	}
	var f struct {
		Content string `json:"content"`
	}
	if err := cl.API(ctx, "GET", "/repos/"+repo+"/contents/"+ghapp.EscapePath(file)+"?ref="+url.QueryEscape(branch), token, nil, &f); err != nil {
		return nil, err
	}
	src, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
	if err != nil {
		return nil, fmt.Errorf("reading %s from GitHub: %w", file, err)
	}
	return src, nil
}
