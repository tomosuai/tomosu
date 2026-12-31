// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixpr

// Revert pull requests (fix safety): when
// Tomosu cloud judges that a merged fix made production worse, the engine
// prepares a pull request that takes exactly that fix's change out of the
// code as it is now. A person opens it with one click; with automatic revert
// on (fix_safety.auto_revert) the engine opens it by itself. Either way it
// waits for a person to merge it: the engine never turns on auto-merge and
// never pushes to a protected branch.

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// ErrRevertConflict means the code around the fix changed since it merged,
// so its change cannot be taken out exactly; the host's own Revert button
// (or git revert) is the way.
var ErrRevertConflict = errors.New("the code around this fix changed since it merged, so it cannot be taken out exactly: use the Revert button on the fix's pull request, or git revert its merge commit")

// RevertRequest is one revert pull request to open.
type RevertRequest struct {
	Fix   Record // the merged fix pull request
	Hosts ghapp.Hosts
	Token string // the person's (or, with automatic revert, the accepting person's) GitHub token
	// Why is the verdict in words, for the description. No runtime evidence
	// goes into a public repository's description.
	Why string
	// AutoMerge marks an automatic revert (fix_safety.auto_revert). It no
	// longer turns on auto-merge: the pull request waits for a person.
	AutoMerge bool
}

// RevertBranch is the branch a fix's revert goes on.
func RevertBranch(findingID string) string { return Branch(findingID) + "-revert" }

// OpenRevert opens the revert pull request on GitHub.
func OpenRevert(ctx context.Context, r RevertRequest) (*Record, error) {
	if r.Fix.Host != "" {
		return nil, fmt.Errorf("revert pull requests are opened on GitHub only; on %s use the Revert button on the merge request", r.Fix.Host)
	}
	if r.Fix.MergedAt == nil || r.Fix.Number == 0 {
		return nil, errors.New("the fix's pull request has not merged: close it instead")
	}
	repo := r.Fix.Repo
	cl := ghapp.NewClient(r.Hosts)
	var info repoInfo
	if err := cl.API(ctx, "GET", "/repos/"+repo, r.Token, nil, &info); err != nil {
		return nil, err
	}
	if !info.Permissions.Push {
		return nil, fmt.Errorf("you have no write access to %s on GitHub", repo)
	}
	var pr struct {
		Base struct {
			Ref string `json:"ref"`
			SHA string `json:"sha"`
		} `json:"base"`
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
		MergeCommitSHA string `json:"merge_commit_sha"`
	}
	if err := cl.API(ctx, "GET", fmt.Sprintf("/repos/%s/pulls/%d", repo, r.Fix.Number), r.Token, nil, &pr); err != nil {
		return nil, err
	}
	var files []struct {
		Filename string `json:"filename"`
		Status   string `json:"status"`
	}
	if err := cl.API(ctx, "GET", fmt.Sprintf("/repos/%s/pulls/%d/files?per_page=100", repo, r.Fix.Number), r.Token, nil, &files); err != nil {
		return nil, err
	}
	base := firstNonEmpty(r.Fix.Base, pr.Base.Ref, info.DefaultBranch)
	get := func(ref, p string) ([]byte, string, error) {
		var f struct {
			Content string `json:"content"`
			SHA     string `json:"sha"`
		}
		if err := cl.API(ctx, "GET", "/repos/"+repo+"/contents/"+ghapp.EscapePath(p)+"?ref="+url.QueryEscape(ref), r.Token, nil, &f); err != nil {
			return nil, "", err
		}
		b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
		return b, f.SHA, err
	}
	type change struct {
		path, sha string
		src       []byte
	}
	var changes []change
	for _, f := range files {
		if f.Status != "modified" {
			return nil, ErrRevertConflict
		}
		before, _, err := get(pr.Base.SHA, f.Filename)
		if err != nil {
			return nil, err
		}
		after, _, err := get(pr.Head.SHA, f.Filename)
		if err != nil {
			return nil, err
		}
		now, sha, err := get(base, f.Filename)
		if err != nil {
			return nil, err
		}
		out, err := ReverseApply(before, after, now)
		if err != nil {
			return nil, err
		}
		changes = append(changes, change{f.Filename, sha, out})
	}
	if len(changes) == 0 {
		return nil, errors.New("the fix's pull request changed no file")
	}
	branch := RevertBranch(r.Fix.FindingID)
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := cl.API(ctx, "GET", "/repos/"+repo+"/git/ref/heads/"+ghapp.EscapePath(base), r.Token, nil, &ref); err != nil {
		return nil, err
	}
	err := cl.API(ctx, "POST", "/repos/"+repo+"/git/refs", r.Token, map[string]string{"ref": "refs/heads/" + branch, "sha": ref.Object.SHA}, nil)
	if ghapp.IsStatus(err, 422) {
		err = cl.API(ctx, "PATCH", "/repos/"+repo+"/git/refs/heads/"+ghapp.EscapePath(branch), r.Token, map[string]any{"sha": ref.Object.SHA, "force": true}, nil)
	}
	if err != nil {
		return nil, fmt.Errorf("creating the branch %s: %w", branch, err)
	}
	for _, c := range changes {
		msg := fmt.Sprintf("revert: %s fix from #%d\n\n%s-Revert: %s (finding %s)", r.Fix.CheckID, r.Fix.Number, brand.DisplayName, r.Fix.CheckID, r.Fix.FindingID)
		if err := cl.API(ctx, "PUT", "/repos/"+repo+"/contents/"+ghapp.EscapePath(c.path), r.Token, map[string]string{
			"message": msg, "content": base64.StdEncoding.EncodeToString(c.src), "sha": c.sha, "branch": branch,
		}, nil); err != nil {
			return nil, fmt.Errorf("committing the revert: %w", err)
		}
	}
	public := !info.Private && info.Visibility != "internal"
	body := fmt.Sprintf("This takes out the change of #%d (%s).\n\n", r.Fix.Number, r.Fix.CheckID)
	if !public && r.Why != "" {
		body += r.Why + "\n\n"
	} else {
		body += "The service got worse after that fix was deployed.\n\n"
	}
	body += "Opened by " + brand.DisplayName + " fix safety. It merges only once this repository's own checks and reviews pass."
	var p pull
	if err := cl.API(ctx, "POST", "/repos/"+repo+"/pulls", r.Token, map[string]any{
		"title": fmt.Sprintf("%s: revert %s fix (#%d)", brand.DisplayName, r.Fix.CheckID, r.Fix.Number),
		"head":  branch, "base": base, "body": body, "maintainer_can_modify": true,
	}, &p); err != nil {
		return nil, fmt.Errorf("opening the revert pull request: %w", err)
	}
	rec := &Record{FindingID: r.Fix.FindingID, CheckID: r.Fix.CheckID, Repo: repo, Number: p.Number, URL: p.HTMLURL, Branch: branch,
		Base: base, State: StateOpen, Public: public, FixSource: "revert"}
	// Never auto-merged, even when opened automatically (security review S6).
	rec.Note = "the revert pull request waits for a person to merge it"
	return rec, nil
}

// ReverseApply takes out of now the change that turned before into after:
// each changed block of after, with the lines around it, must appear exactly
// once in now and is put back to what before had. Otherwise the code changed
// too much around the fix and ErrRevertConflict says so.
func ReverseApply(before, after, now []byte) ([]byte, error) {
	b, a := splitLines(string(before)), splitLines(string(after))
	cur := string(now)
	for _, h := range hunks(b, a, 2) {
		from := strings.Join(a[h.a0:h.a1], "")
		to := strings.Join(b[h.b0:h.b1], "")
		if from == "" || strings.Count(cur, from) != 1 {
			return nil, ErrRevertConflict
		}
		cur = strings.Replace(cur, from, to, 1)
	}
	return []byte(cur), nil
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	out := strings.SplitAfter(s, "\n")
	if out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

// hunk is a changed block with ctx lines of context on each side, as ranges
// of before (b0:b1) and after (a0:a1).
type hunk struct{ b0, b1, a0, a1 int }

// hunks diffs before and after line by line (longest common subsequence;
// fixes are small) and returns the changed blocks with context.
func hunks(b, a []string, ctx int) []hunk {
	n, m := len(b), len(a)
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if b[i] == a[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out []hunk
	i, j := 0, 0
	for i < n || j < m {
		if i < n && j < m && b[i] == a[j] {
			i, j = i+1, j+1
			continue
		}
		bi, aj := i, j
		for (i < n || j < m) && !(i < n && j < m && b[i] == a[j]) {
			if j < m && (i == n || lcs[i][j+1] >= lcs[i+1][j]) {
				j++
			} else {
				i++
			}
		}
		h := hunk{max(bi-ctx, 0), min(i+ctx, n), max(aj-ctx, 0), min(j+ctx, m)}
		// Merge with the previous hunk when the contexts overlap.
		if k := len(out) - 1; k >= 0 && out[k].a1 >= h.a0 {
			out[k].b1, out[k].a1 = h.b1, h.a1
			continue
		}
		out = append(out, h)
	}
	return out
}
