// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixpr

// Fix merge requests (GitLab) and pull requests (Bitbucket). Accept on a
// finding of a repository there opens one as the signed-in person, like on
// GitHub: the fix is recomputed on the current code, committed on its own
// branch, and the request asks to merge once the repository's pipeline
// passes where the host can do that. One request per repository and base
// branch: a later Accept adds a commit to the open one.

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/rules"
)

// ForgeInfo is what a forge says about a repository.
type ForgeInfo struct {
	DefaultBranch string
	Private       bool
	Push          bool
}

// Forge is GitLab or Bitbucket acting as the accepting person (package
// forge's Bound).
type Forge interface {
	Name() string
	RepoInfo(ctx context.Context, repo string) (ForgeInfo, error)
	File(ctx context.Context, repo, ref, path string) ([]byte, error)
	Commit(ctx context.Context, repo, branch, from, message string, files map[string][]byte) error
	OpenRequest(ctx context.Context, repo, branch, base, title, body string) (string, int, error)
	RequestState(ctx context.Context, repo string, number int) (string, error)
	AutoMerge(ctx context.Context, repo string, number int) string
	AddToDescription(ctx context.Context, repo string, number int, line string)
}

// OpenOn opens (or adds to) the fix request for r on a forge.
func OpenOn(ctx context.Context, r Request, f Forge) (*Record, error) {
	fd := r.Finding
	if fd.Location.File == "" || (fd.Origin == finding.OriginRuntime && !fd.Fix.HasChange()) {
		return nil, ErrNoCode
	}
	repo := strings.Trim(strings.TrimSuffix(strings.TrimSpace(fd.Location.Repo), ".git"), "/")
	if repo == "" || !strings.Contains(repo, "/") {
		return nil, fmt.Errorf("%q is not a repository path (group/name)", fd.Location.Repo)
	}
	drafted := fd.Fix != nil && fd.Fix.Kind == finding.FixAIDraft && fd.Fix.Patch != ""
	if r.Check == nil && !drafted {
		return nil, fmt.Errorf("the check %s is not loaded in this engine", fd.CheckID)
	}
	if r.Check == nil {
		r.Check = &rules.Check{ID: fd.CheckID, Name: firstNonEmpty(fd.Title, fd.CheckID)}
	}
	host := f.Name()
	word := "pull request"
	if host == "gitlab" {
		word = "merge request"
	}
	info, err := f.RepoInfo(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("%s is not reachable with your sign-in: %w", repo, err)
	}
	if !info.Push {
		return nil, fmt.Errorf("you cannot push to %s", repo)
	}
	base := firstNonEmpty(fd.Location.Branch, info.DefaultBranch)
	name := fixName(r)
	fp := fd.Location.File
	where := firstNonEmpty(fd.Location.Symbol, fp)
	msg := fmt.Sprintf("fix: %s in %s\n\n%s\n\n%s-Fix: %s v%d (finding %s)", name, where, fd.Risk, brand.DisplayName, fd.CheckID, fd.CheckVersion, fd.ID)
	public := !info.Private
	rec := func(branch, url string, number int) *Record {
		return &Record{FindingID: fd.ID, CheckID: fd.CheckID, Category: fd.Category, Repo: repo, Host: host, Number: number, URL: url,
			Branch: branch, Base: base, State: StateOpen, OpenedBy: r.Login, FixSource: firstNonEmpty(r.FixSource, "template"),
			Public: public, OpenedAt: time.Now().UTC()}
	}

	// One request per repository and base branch: add to the open one.
	for _, in := range r.OpenPRs {
		if in.Host != host || !strings.EqualFold(in.Repo, repo) || in.Base != base || in.Number == 0 || in.Branch == "" || in.State != StateOpen {
			continue
		}
		if st, err := f.RequestState(ctx, repo, in.Number); err != nil || st != "open" {
			continue
		}
		src, err := f.File(ctx, repo, in.Branch, fp)
		if err != nil {
			return nil, fmt.Errorf("%s is not on %s's branch %s any more: %w", fp, repo, in.Branch, err)
		}
		_, out, err := change(ctx, r, src, drafted)
		if err != nil {
			return nil, err
		}
		if err := f.Commit(ctx, repo, in.Branch, "", msg, map[string][]byte{fp: out}); err != nil {
			return nil, fmt.Errorf("adding the fix to %s %d: %w", word, in.Number, err)
		}
		line := fmt.Sprintf("\n- %s in `%s` (%s:%d)", name, where, fp, fd.Location.StartLine)
		if r.Link != "" {
			line += " · [details](" + r.Link + ")"
		}
		f.AddToDescription(ctx, repo, in.Number, line)
		out2 := rec(in.Branch, in.URL, in.Number)
		out2.AutoMerge, out2.Joined = in.AutoMerge, true
		out2.Note = fmt.Sprintf("added to %s %d", word, in.Number)
		return out2, nil
	}

	src, err := f.File(ctx, repo, base, fp)
	if err != nil {
		return nil, fmt.Errorf("%s is not on %s's branch %s any more: %w", fp, repo, base, err)
	}
	fresh, out, err := change(ctx, r, src, drafted)
	if err != nil {
		return nil, err
	}
	branch := Branch(fd.ID)
	if err := f.Commit(ctx, repo, branch, base, msg, map[string][]byte{fp: out}); err != nil {
		return nil, fmt.Errorf("committing the fix: %w", err)
	}
	title := fmt.Sprintf("%s: %s in %s", brand.DisplayName, name, firstNonEmpty(fd.Location.Symbol, path.Base(fp)))
	body := Body(r, fresh, public)
	if host == "gitlab" {
		body = strings.Replace(body, "(auto-merge)", "(merge when the pipeline succeeds)", 1)
	}
	u, n, err := f.OpenRequest(ctx, repo, branch, base, title, body)
	if err != nil {
		return nil, fmt.Errorf("opening the %s: %w", word, err)
	}
	out2 := rec(branch, u, n)
	out2.Note = f.AutoMerge(ctx, repo, n)
	out2.AutoMerge = out2.Note == ""
	if out2.AutoMerge {
		out2.Note = "it merges once the repository's pipeline passes"
	}
	return out2, nil
}
