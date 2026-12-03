// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package fixpr turns an accepted finding into a fix pull request on GitHub.
// It runs as the person who accepted, with their own
// GitHub sign-in, so the branch, commit and pull request are theirs and
// GitHub's own permissions and branch protection apply.
//
// The change is computed again from the file as it is on the repository's
// default branch now, by the same check and fix template, so a pull request
// never carries a change made for an older version of the file. If the
// problem is gone, nothing is opened; if the fix no longer applies cleanly,
// that is reported instead of forced.
//
// The pull request never contains runtime evidence when the repository is
// public, never pushes to the default branch, and turns on GitHub
// auto-merge so it merges only once the repository's own required checks
// and reviews pass. Where auto-merge is not allowed it stays open.
package fixpr

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixes"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/premerge"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Request is everything needed to open one fix pull request.
type Request struct {
	Finding finding.Finding
	// Check is the finding's check (its fix template and words).
	Check *rules.Check
	Eval  *rules.Evaluator
	// RulesVersion is recorded on the recomputed finding.
	RulesVersion string
	Hosts        ghapp.Hosts
	// Token is the accepting person's GitHub user token.
	Token string
	// Login is the accepting person's GitHub login, for the description.
	Login string
	// Link is where the finding can be read in the console, if reachable.
	Link string
	// FixSource is "template" or "ai-drafted".
	FixSource string
	// OpenPRs are the fix pull requests this engine has open, newest
	// first. When one is for the same repository and base branch, the fix
	// is added to it as one more commit instead of opening another (if it
	// is still open on GitHub).
	OpenPRs []Record
}

// Problems Open reports in words a person can act on.
var (
	ErrNotGitHub = errors.New("this finding's repository is not a GitHub repository name (owner/name)")
	ErrNoCode    = errors.New("this is a production signal with no code change attached; follow the guidance instead")
	ErrGone      = errors.New("the problem is no longer in the code on the default branch; nothing to change")
	ErrNoDropIn  = errors.New("there is no drop-in change for this finding on the current code; follow the guidance, or draft one with your own model")
)

// repoInfo is the part of GET /repos/{repo} used here.
type repoInfo struct {
	DefaultBranch    string `json:"default_branch"`
	Private          bool   `json:"private"`
	Visibility       string `json:"visibility"`
	AllowAutoMerge   bool   `json:"allow_auto_merge"`
	AllowMergeCommit bool   `json:"allow_merge_commit"`
	AllowSquashMerge bool   `json:"allow_squash_merge"`
	AllowRebaseMerge bool   `json:"allow_rebase_merge"`
	Permissions      struct {
		Push bool `json:"push"`
	} `json:"permissions"`
}

type pull struct {
	Number   int        `json:"number"`
	HTMLURL  string     `json:"html_url"`
	NodeID   string     `json:"node_id"`
	State    string     `json:"state"`
	Merged   bool       `json:"merged"`
	MergedAt *time.Time `json:"merged_at"`
	ClosedAt *time.Time `json:"closed_at"`
	Head     struct {
		Ref string `json:"ref"`
	} `json:"head"`
	AutoMerge any `json:"auto_merge"`
}

// Branch is the branch a finding's fix goes on.
func Branch(findingID string) string {
	id := regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(findingID, "-")
	if len(id) > 40 {
		id = id[:40]
	}
	return brand.BinaryName + "/fix-" + strings.Trim(id, "-.")
}

// Open opens (or finds the already open) fix pull request for r.
func Open(ctx context.Context, r Request) (*Record, error) {
	f := r.Finding
	if f.Location.File == "" || (f.Origin == finding.OriginRuntime && !f.Fix.HasChange()) {
		return nil, ErrNoCode
	}
	repo := ghapp.NormalizeRepo(f.Location.Repo, r.Hosts.Web)
	if repo == "" {
		return nil, fmt.Errorf("%w: %q", ErrNotGitHub, f.Location.Repo)
	}
	drafted := f.Fix != nil && f.Fix.Kind == finding.FixAIDraft && f.Fix.Patch != ""
	if r.Check == nil && !drafted {
		return nil, fmt.Errorf("the check %s is not loaded in this engine", f.CheckID)
	}
	cl := ghapp.NewClient(r.Hosts)
	var info repoInfo
	if err := cl.API(ctx, "GET", "/repos/"+repo, r.Token, nil, &info); err != nil {
		if ghapp.IsStatus(err, 404) {
			return nil, fmt.Errorf("%s is not reachable with your GitHub sign-in: is the app installed on it?", repo)
		}
		return nil, err
	}
	if !info.Permissions.Push {
		return nil, fmt.Errorf("you have no write access to %s on GitHub", repo)
	}
	branch := Branch(f.ID)
	// A finding from a branch scan is fixed on that branch; others on the
	// default branch.
	base := firstNonEmpty(f.Location.Branch, info.DefaultBranch)
	owner := strings.SplitN(repo, "/", 2)[0]

	// One pull request per repository and branch: add to the open one.
	for _, in := range r.OpenPRs {
		if !strings.EqualFold(in.Repo, repo) || in.Base != base || in.Number == 0 || in.Branch == "" || in.State != StateOpen {
			continue
		}
		var cur pull
		if err := cl.API(ctx, "GET", fmt.Sprintf("/repos/%s/pulls/%d", repo, in.Number), r.Token, nil, &cur); err == nil && cur.State == "open" && !cur.Merged {
			return addTo(ctx, cl, r, repo, base, info, in, cur, drafted)
		}
	}

	// Already opened for this finding and still open: return it.
	var open []pull
	q := url.Values{"head": {owner + ":" + branch}, "state": {"open"}}
	if err := cl.API(ctx, "GET", "/repos/"+repo+"/pulls?"+q.Encode(), r.Token, nil, &open); err == nil && len(open) > 0 {
		p := open[0]
		rec := newRecord(r, repo, branch, info, p)
		rec.Existing = true
		rec.Note = "a pull request for this fix is already open"
		return rec, nil
	}

	// The file as it is on the default branch now.
	var file struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
		SHA      string `json:"sha"`
	}
	fp := f.Location.File
	if err := cl.API(ctx, "GET", "/repos/"+repo+"/contents/"+escapePath(fp)+"?ref="+url.QueryEscape(base), r.Token, nil, &file); err != nil {
		if ghapp.IsStatus(err, 404) {
			return nil, fmt.Errorf("%s is not on %s's branch %s any more", fp, repo, base)
		}
		return nil, err
	}
	src, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(file.Content, "\n", ""))
	if err != nil {
		return nil, fmt.Errorf("reading %s from GitHub: %w", fp, err)
	}
	fresh, newSrc, err := change(ctx, r, src, drafted)
	if err != nil {
		return nil, err
	}

	// Branch from the default branch's head, commit, open the pull request.
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := cl.API(ctx, "GET", "/repos/"+repo+"/git/ref/heads/"+escapePath(base), r.Token, nil, &ref); err != nil {
		return nil, err
	}
	err = cl.API(ctx, "POST", "/repos/"+repo+"/git/refs", r.Token, map[string]string{"ref": "refs/heads/" + branch, "sha": ref.Object.SHA}, nil)
	if ghapp.IsStatus(err, 422) {
		// Left over from an earlier, closed attempt: start it again from
		// the default branch. This branch is only ever tomosu's own.
		err = cl.API(ctx, "PATCH", "/repos/"+repo+"/git/refs/heads/"+escapePath(branch), r.Token, map[string]any{"sha": ref.Object.SHA, "force": true}, nil)
	}
	if err != nil {
		return nil, fmt.Errorf("creating the branch %s: %w", branch, err)
	}
	name := fixName(r)
	msg := fmt.Sprintf("fix: %s in %s\n\n%s\n\n%s-Fix: %s v%d (finding %s)", name, firstNonEmpty(f.Location.Symbol, fp), f.Risk, brand.DisplayName, f.CheckID, f.CheckVersion, f.ID)
	if err := cl.API(ctx, "PUT", "/repos/"+repo+"/contents/"+escapePath(fp), r.Token, map[string]string{
		"message": msg, "content": base64.StdEncoding.EncodeToString(newSrc), "sha": file.SHA, "branch": branch,
	}, nil); err != nil {
		return nil, fmt.Errorf("committing the fix: %w", err)
	}
	public := !info.Private && info.Visibility != "internal"
	var p pull
	if err := cl.API(ctx, "POST", "/repos/"+repo+"/pulls", r.Token, map[string]any{
		"title": fmt.Sprintf("%s: %s in %s", brand.DisplayName, name, firstNonEmpty(f.Location.Symbol, path.Base(fp))),
		"head":  branch, "base": base, "body": Body(r, fresh, public), "maintainer_can_modify": true,
	}, &p); err != nil {
		return nil, fmt.Errorf("opening the pull request: %w", err)
	}
	rec := newRecord(r, repo, branch, info, p)
	rec.Base = base
	rec.Note = enableAutoMerge(ctx, cl, r.Token, info, p)
	rec.AutoMerge = rec.Note == ""
	if rec.AutoMerge {
		rec.Note = "auto-merge is on: it merges once the repository's required checks and reviews pass"
	}
	return rec, nil
}

// enableAutoMerge turns on GitHub auto-merge, or says why it could not.
func enableAutoMerge(ctx context.Context, cl *ghapp.Client, token string, info repoInfo, p pull) string {
	if !info.AllowAutoMerge {
		return "auto-merge is off in this repository's settings, so the pull request stays open for review"
	}
	method := "MERGE"
	switch {
	case info.AllowMergeCommit:
	case info.AllowSquashMerge:
		method = "SQUASH"
	case info.AllowRebaseMerge:
		method = "REBASE"
	}
	err := cl.GraphQL(ctx, token, `mutation($id: ID!, $m: PullRequestMergeMethod!) { enablePullRequestAutoMerge(input: {pullRequestId: $id, mergeMethod: $m}) { clientMutationId } }`,
		map[string]any{"id": p.NodeID, "m": method}, nil)
	if err != nil {
		// Typically: no branch protection with required checks, so there is
		// nothing to wait for. Never merge without checks: leave it open.
		return "auto-merge could not be turned on (" + err.Error() + "), so the pull request stays open for review"
	}
	return ""
}

// Recompute runs the finding's check on src (the file as it is now) and
// returns the same finding with a fix made for this content.
func Recompute(ctx context.Context, r Request, src []byte) (*finding.Finding, error) {
	f := r.Finding
	dir, err := os.MkdirTemp("", "fixpr-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, filepath.FromSlash(f.Location.File))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(p, src, 0o600); err != nil {
		return nil, err
	}
	idx, err := premerge.IndexRepo(ctx, dir, premerge.IndexOptions{Repo: f.Location.Repo, Commit: "head"})
	if err != nil {
		return nil, err
	}
	res, err := premerge.Evaluate(ctx, r.Eval, []*rules.Check{r.Check}, idx, premerge.Options{IncludeTests: true, RulesVersion: r.RulesVersion, SourceRoot: dir})
	if err != nil {
		return nil, err
	}
	var same []finding.Finding
	for _, g := range res.Findings {
		if g.CheckID == f.CheckID && g.Location.File == f.Location.File {
			same = append(same, g)
		}
	}
	var pick *finding.Finding
	for i := range same {
		if same[i].Location.Symbol == f.Location.Symbol {
			if pick == nil || abs(same[i].Location.StartLine-f.Location.StartLine) < abs(pick.Location.StartLine-f.Location.StartLine) {
				pick = &same[i]
			}
		}
	}
	if pick == nil {
		return nil, ErrGone
	}
	if !pick.Fix.DropIn() {
		return nil, ErrNoDropIn
	}
	return pick, nil
}

// Body is the pull request description.
func Body(r Request, fresh *finding.Finding, public bool) string {
	f, c := r.Finding, r.Check
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** · `%s` v%d · %s\n\n", fixName(r), f.CheckID, f.CheckVersion, f.Origin)
	fmt.Fprintf(&b, "**Risk:** %s\n\n", f.Risk)
	if c != nil && c.Prevents != "" {
		fmt.Fprintf(&b, "**Prevents:** %s\n\n", c.Prevents)
	}
	fmt.Fprintf(&b, "**Where:** `%s` in `%s`\n\n", fresh.Location.File, fresh.Location.Symbol)
	b.WriteString("### The change\n\n```diff\n" + strings.TrimRight(fresh.Fix.Patch, "\n") + "\n```\n\n")
	if fresh.Fix.BehaviorNote != "" {
		fmt.Fprintf(&b, "**Behavior note:** %s\n\n", fresh.Fix.BehaviorNote)
	}
	if len(fresh.Fix.Safety) > 0 {
		b.WriteString("**Checked automatically:** " + strings.Join(fresh.Fix.Safety, "; ") + "\n\n")
	}
	b.WriteString("**Unverified** until this repository's own checks pass. It merges only after they do (auto-merge), never directly.\n\n")
	if !public && len(f.Evidence) > 0 {
		b.WriteString("### Seen in production\n\n")
		for i, e := range f.Evidence {
			if i == 3 {
				break
			}
			fmt.Fprintf(&b, "- %s (%s)\n", e.Summary, e.Service)
		}
		b.WriteString("\n")
	}
	if public && len(f.Evidence) > 0 {
		b.WriteString("Production evidence is not posted on public repositories.\n\n")
	}
	who := "the " + brand.DisplayName + " console"
	if r.Login != "" {
		who = "@" + r.Login + " in " + who
	}
	fmt.Fprintf(&b, "Accepted by %s. Finding `%s`", who, f.ID)
	if r.Link != "" {
		fmt.Fprintf(&b, " · [full reasoning](%s)", r.Link)
	}
	b.WriteString(".\n")
	return b.String()
}

// fixName is what a fix is called in commits and pull requests: its rule's
// name, or for a finding with no rule loaded (one Tomosu Agent found), the
// finding's title, else its check id.
func fixName(r Request) string {
	if r.Check != nil && r.Check.Name != "" {
		return r.Check.Name
	}
	return firstNonEmpty(r.Finding.Title, r.Finding.CheckID)
}

func newRecord(r Request, repo, branch string, info repoInfo, p pull) *Record {
	return &Record{FindingID: r.Finding.ID, CheckID: r.Finding.CheckID, Category: r.Finding.Category, Repo: repo, Number: p.Number,
		URL: p.HTMLURL, Branch: branch, State: StateOpen, AutoMerge: p.AutoMerge != nil, OpenedBy: r.Login,
		FixSource: firstNonEmpty(r.FixSource, "template"), Public: !info.Private && info.Visibility != "internal", OpenedAt: time.Now().UTC()}
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// change is the file with the fix applied: a rule's fix is recomputed on
// the current code; a fix the agent drafted is its saved change, applied
// where that code is now.
func change(ctx context.Context, r Request, src []byte, drafted bool) (*finding.Finding, []byte, error) {
	f := r.Finding
	if drafted {
		out, err := fixes.ApplyPatch(src, f.Fix.Patch)
		if err != nil {
			return nil, nil, fmt.Errorf("the fix does not apply to the current %s: %w", f.Location.File, err)
		}
		return &f, out, nil
	}
	fresh, err := Recompute(ctx, r, src)
	if err != nil {
		return nil, nil, err
	}
	out, err := fixes.ApplyText(src, fresh.Fix.Edits)
	if err != nil {
		return nil, nil, fmt.Errorf("the fix does not apply cleanly to the current %s: %w", f.Location.File, err)
	}
	return fresh, out, nil
}

// addTo commits one more fix to an open fix pull request's branch and
// lists it in the description.
func addTo(ctx context.Context, cl *ghapp.Client, r Request, repo, base string, info repoInfo, in Record, p pull, drafted bool) (*Record, error) {
	f := r.Finding
	fp := f.Location.File
	var file struct {
		Content string `json:"content"`
		SHA     string `json:"sha"`
	}
	// The file as it is on the pull request's branch, so fixes to the same
	// file build on each other.
	if err := cl.API(ctx, "GET", "/repos/"+repo+"/contents/"+escapePath(fp)+"?ref="+url.QueryEscape(in.Branch), r.Token, nil, &file); err != nil {
		if ghapp.IsStatus(err, 404) {
			return nil, fmt.Errorf("%s is not on %s's branch %s any more", fp, repo, in.Branch)
		}
		return nil, err
	}
	src, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(file.Content, "\n", ""))
	if err != nil {
		return nil, fmt.Errorf("reading %s from GitHub: %w", fp, err)
	}
	_, newSrc, err := change(ctx, r, src, drafted)
	if err != nil {
		return nil, err
	}
	name := fixName(r)
	where := firstNonEmpty(f.Location.Symbol, fp)
	msg := fmt.Sprintf("fix: %s in %s\n\n%s\n\n%s-Fix: %s (finding %s)", name, where, f.Risk, brand.DisplayName, f.CheckID, f.ID)
	if err := cl.API(ctx, "PUT", "/repos/"+repo+"/contents/"+escapePath(fp), r.Token, map[string]string{
		"message": msg, "content": base64.StdEncoding.EncodeToString(newSrc), "sha": file.SHA, "branch": in.Branch,
	}, nil); err != nil {
		return nil, fmt.Errorf("adding the fix to pull request #%d: %w", in.Number, err)
	}
	// List it in the description too (best effort).
	var cur struct {
		Body string `json:"body"`
	}
	if cl.API(ctx, "GET", fmt.Sprintf("/repos/%s/pulls/%d", repo, in.Number), r.Token, nil, &cur) == nil {
		line := fmt.Sprintf("\n- %s in `%s` (%s:%d)", name, where, fp, f.Location.StartLine)
		if r.Link != "" {
			line += " · [details](" + r.Link + ")"
		}
		_ = cl.API(ctx, "PATCH", fmt.Sprintf("/repos/%s/pulls/%d", repo, in.Number), r.Token, map[string]string{"body": cur.Body + line}, nil)
	}
	rec := newRecord(r, repo, in.Branch, info, p)
	rec.Base, rec.AutoMerge, rec.Joined = base, in.AutoMerge, true
	rec.Note = fmt.Sprintf("added to pull request #%d", in.Number)
	return rec, nil
}
