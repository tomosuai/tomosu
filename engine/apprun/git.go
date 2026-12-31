// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package apprun

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/premerge"
)

// Git is the run's checkout, as app run uses it: commits it may lack,
// fetches, temporary worktrees and diffs. It never changes the checkout's
// own files or its HEAD.
type Git struct {
	// Root is the checkout.
	Root string
	// Auth is extra environment that lets a fetch authenticate (FetchAuth);
	// nil fetches without.
	Auth []string
}

// Run runs git in dir with extra environment and returns its trimmed
// output. A failure carries git's own message.
func (g Git) Run(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0"), env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return strings.TrimSpace(out.String()), nil
}

// FetchAuth lets git fetch from serverURL (default https://github.com)
// with token, through the environment: never the command line, where other
// processes could read it.
func FetchAuth(serverURL, token string) []string {
	server := strings.TrimRight(firstNonEmpty(serverURL, "https://github.com"), "/")
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	return []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http." + server + "/.extraheader", "GIT_CONFIG_VALUE_0=AUTHORIZATION: basic " + basic}
}

// EnsureCommit fetches sha from origin (through ref first, then by its
// own name) when the checkout lacks it.
func (g Git) EnsureCommit(ctx context.Context, sha, ref string) error {
	has := func() bool { _, err := g.Run(ctx, g.Root, nil, "cat-file", "-e", sha+"^{commit}"); return err == nil }
	if has() {
		return nil
	}
	var last error
	for _, what := range []string{ref, sha} {
		if what == "" || what == "refs/heads/" {
			continue
		}
		if _, last = g.Run(ctx, g.Root, g.Auth, "fetch", "--no-tags", "--quiet", "origin", what); last == nil && has() {
			return nil
		}
	}
	if last == nil {
		last = errors.New("not found")
	}
	return fmt.Errorf("commit %s is not in the checkout and could not be fetched: %v", short(sha), last)
}

// CheckoutAt is a folder with commit sha checked out: the checkout itself
// when it is at sha, else a temporary worktree that done removes.
func (g Git) CheckoutAt(ctx context.Context, sha, ref string) (dir string, done func(), err error) {
	if cur, err := g.Run(ctx, g.Root, nil, "rev-parse", "HEAD"); err == nil && cur == sha {
		return g.Root, func() {}, nil
	}
	if err := g.EnsureCommit(ctx, sha, ref); err != nil {
		return "", nil, err
	}
	dir, err = os.MkdirTemp("", brand.ProductName+"-worktree-")
	if err != nil {
		return "", nil, err
	}
	if _, err := g.Run(ctx, g.Root, nil, "worktree", "add", "--detach", "--force", dir, sha); err != nil {
		os.RemoveAll(dir)
		return "", nil, err
	}
	return dir, func() {
		_, _ = g.Run(ctx, g.Root, nil, "worktree", "remove", "--force", dir)
		os.RemoveAll(dir)
		_, _ = g.Run(ctx, g.Root, nil, "worktree", "prune")
	}, nil
}

// MergeBase is the best common ancestor of a and b.
func (g Git) MergeBase(ctx context.Context, a, b string) (string, error) {
	return g.Run(ctx, g.Root, nil, "merge-base", a, b)
}

// Changed is the lines head adds or changes against base.
func (g Git) Changed(ctx context.Context, base, head string) (premerge.Changes, error) {
	out, err := g.Run(ctx, g.Root, nil, "diff", "--no-color", "--no-ext-diff", "--unified=0", "--diff-filter=AMR", base, head)
	if err != nil {
		return premerge.Changes{}, err
	}
	return premerge.ParseUnifiedDiff(out), nil
}

// Tree is commit sha's tree.
func (g Git) Tree(ctx context.Context, sha string) (string, error) {
	return g.Run(ctx, g.Root, nil, "rev-parse", sha+"^{tree}")
}

// short is a commit's first 7 characters.
func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
