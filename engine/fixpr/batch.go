// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixpr

// One pull request for a repository's accepted fixes.
//
// Accepting findings one at a time opens one pull request each, which for a
// file with forty findings of the same kind is forty reviews of the same
// change. A batch puts every accepted fix that still applies on one branch,
// one commit per finding so the history still says which fix is which, and
// opens a single pull request. Each finding keeps its own record pointing
// at that pull request, so every surface that knew how to show a finding's
// pull request still does.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// BatchResult is what a batch did: one pull request, the findings that are
// in it, and the ones that are not, each with its reason.
type BatchResult struct {
	Records []Record
	// Skipped maps a finding id to why it was left out.
	Skipped map[string]string
	// PR is the pull request every record points at.
	PR Record
}

// BatchBranch is the branch a set of findings goes on. It is derived from
// the findings themselves, so asking twice for the same set finds the same
// branch and the pull request already open on it.
func BatchBranch(ids []string) string {
	s := append([]string(nil), ids...)
	sort.Strings(s)
	sum := sha256.Sum256([]byte(strings.Join(s, ",")))
	return brand.BinaryName + "/fixes-" + hex.EncodeToString(sum[:5])
}

// OpenBatch opens one pull request for several findings in one repository.
// Every request must be for the same repository and the same base branch.
// A finding whose fix no longer applies is left out with a reason rather
// than failing the whole batch: the point is to land what can be landed.
func OpenBatch(ctx context.Context, rs []Request) (*BatchResult, error) {
	if len(rs) == 0 {
		return nil, fmt.Errorf("no findings to open a pull request for")
	}
	repo := ghapp.NormalizeRepo(rs[0].Finding.Location.Repo, rs[0].Hosts.Web)
	if repo == "" {
		return nil, fmt.Errorf("%w: %q", ErrNotGitHub, rs[0].Finding.Location.Repo)
	}
	cl := ghapp.NewClient(rs[0].Hosts)
	var info repoInfo
	if err := cl.API(ctx, "GET", "/repos/"+repo, rs[0].Token, nil, &info); err != nil {
		if ghapp.IsStatus(err, 404) {
			return nil, fmt.Errorf("%s is not reachable with your GitHub sign-in: is the app installed on it?", repo)
		}
		return nil, err
	}
	if !info.Permissions.Push {
		return nil, fmt.Errorf("you have no write access to %s on GitHub", repo)
	}
	base := firstNonEmpty(rs[0].Finding.Location.Branch, info.DefaultBranch)

	out := &BatchResult{Skipped: map[string]string{}}
	var ids []string
	for _, r := range rs {
		ids = append(ids, r.Finding.ID)
	}
	branch := BatchBranch(ids)
	owner := strings.SplitN(repo, "/", 2)[0]

	// Already open for exactly this set: hand it back rather than making
	// another.
	var open []pull
	q := url.Values{"head": {owner + ":" + branch}, "state": {"open"}}
	if err := cl.API(ctx, "GET", "/repos/"+repo+"/pulls?"+q.Encode(), rs[0].Token, nil, &open); err == nil && len(open) > 0 {
		p := open[0]
		for _, r := range rs {
			rec := newRecord(r, repo, branch, info, p)
			rec.Existing = true
			out.Records = append(out.Records, *rec)
		}
		if len(out.Records) > 0 {
			out.PR = out.Records[0]
			out.PR.Note = "a pull request for these fixes is already open"
		}
		return out, nil
	}

	// Branch from the base's head.
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := cl.API(ctx, "GET", "/repos/"+repo+"/git/ref/heads/"+ghapp.EscapePath(base), rs[0].Token, nil, &ref); err != nil {
		return nil, err
	}
	err := cl.API(ctx, "POST", "/repos/"+repo+"/git/refs", rs[0].Token, map[string]string{"ref": "refs/heads/" + branch, "sha": ref.Object.SHA}, nil)
	if ghapp.IsStatus(err, 422) {
		err = cl.API(ctx, "PATCH", "/repos/"+repo+"/git/refs/heads/"+ghapp.EscapePath(branch), rs[0].Token, map[string]any{"sha": ref.Object.SHA, "force": true}, nil)
	}
	if err != nil {
		return nil, fmt.Errorf("creating the branch %s: %w", branch, err)
	}

	// One commit per finding, each read from the branch as it now stands so
	// two fixes in one file do not overwrite each other.
	var landed []Request
	var lines []string
	for _, r := range draftsFirst(rs) {
		f := r.Finding
		if f.Location.File == "" || (f.Origin == finding.OriginRuntime && !f.Fix.HasChange()) {
			out.Skipped[f.ID] = ErrNoCode.Error()
			continue
		}
		drafted := f.Fix != nil && f.Fix.Kind == finding.FixAIDraft && f.Fix.Patch != ""
		if r.Check == nil && !drafted {
			out.Skipped[f.ID] = fmt.Sprintf("the check %s is not loaded in this engine", f.CheckID)
			continue
		}
		var file struct {
			Content  string `json:"content"`
			Encoding string `json:"encoding"`
			SHA      string `json:"sha"`
		}
		fp := f.Location.File
		if err := cl.API(ctx, "GET", "/repos/"+repo+"/contents/"+ghapp.EscapePath(fp)+"?ref="+url.QueryEscape(branch), r.Token, nil, &file); err != nil {
			out.Skipped[f.ID] = fmt.Sprintf("%s is not on %s any more", fp, branch)
			continue
		}
		src, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(file.Content, "\n", ""))
		if err != nil {
			out.Skipped[f.ID] = "reading " + fp + " from GitHub: " + err.Error()
			continue
		}
		_, newSrc, err := change(ctx, r, src, drafted)
		if err != nil {
			out.Skipped[f.ID] = err.Error()
			continue
		}
		name := fixName(r)
		msg := fmt.Sprintf("fix: %s in %s\n\n%s\n\n%s-Fix: %s v%d (finding %s)",
			name, firstNonEmpty(f.Location.Symbol, fp), f.Risk, brand.DisplayName, f.CheckID, f.CheckVersion, f.ID)
		if err := cl.API(ctx, "PUT", "/repos/"+repo+"/contents/"+ghapp.EscapePath(fp), r.Token, map[string]string{
			"message": msg, "content": base64.StdEncoding.EncodeToString(newSrc), "sha": file.SHA, "branch": branch,
		}, nil); err != nil {
			out.Skipped[f.ID] = "committing the fix: " + err.Error()
			continue
		}
		landed = append(landed, r)
		lines = append(lines, fmt.Sprintf("- **%s** — `%s:%d`%s", name, fp, f.Location.StartLine, originSuffix(f.Origin.Label())))
	}
	if len(landed) == 0 {
		return out, fmt.Errorf("none of the %d fix(es) applied to %s: see the reasons on each finding", len(rs), repo)
	}

	public := !info.Private && info.Visibility != "internal"
	title := fmt.Sprintf("%s: %d reliability fixes in %s", brand.DisplayName, len(landed), repo)
	if len(landed) == 1 {
		// A finding the agent raised has no rule loaded (Check is nil); fixName
		// reads the rule's name when there is one, else the finding's title.
		title = fmt.Sprintf("%s: %s", brand.DisplayName, fixName(landed[0]))
	}
	var p pull
	if err := cl.API(ctx, "POST", "/repos/"+repo+"/pulls", rs[0].Token, map[string]any{
		"title": title, "head": branch, "base": base,
		"body": batchBody(landed, lines, out.Skipped, public), "maintainer_can_modify": true,
	}, &p); err != nil {
		return nil, fmt.Errorf("opening the pull request: %w", err)
	}
	for _, r := range landed {
		out.Records = append(out.Records, *newRecord(r, repo, branch, info, p))
	}
	out.PR = out.Records[0]
	out.PR.Note = waitsForReview
	return out, nil
}

// batchBody is the pull request's description: what is in it, who accepted
// it, and what was left out.
func batchBody(landed []Request, lines []string, skipped map[string]string, public bool) string {
	var b strings.Builder
	who := firstNonEmpty(landed[0].Login, "someone")
	fmt.Fprintf(&b, "%s found these and **%s** accepted them in the %s console.\n\n", brand.DisplayName, who, brand.DisplayName)
	fmt.Fprintf(&b, "**%d fix(es) in this pull request**\n\n%s\n\n", len(landed), strings.Join(lines, "\n"))
	b.WriteString("Each fix is its own commit, so one can be dropped without losing the rest. ")
	b.WriteString("They only add code and keep every signature; added code can still change behaviour, so review them. They are unverified until this repository's own checks run.\n\n")
	if !public {
		b.WriteString("Production evidence for each finding is in the console.\n\n")
	} else {
		b.WriteString("Production evidence is not posted on public repositories.\n\n")
	}
	if len(skipped) > 0 {
		fmt.Fprintf(&b, "%d accepted fix(es) were left out because they no longer applied; each says why in the console.\n\n", len(skipped))
	}
	b.WriteString("_Generated from accepted findings. Nothing was merged automatically; this waits for this repository's checks and reviews._\n")
	return b.String()
}

func originSuffix(label string) string {
	if label == "" {
		return ""
	}
	return " · " + label
}

// draftsFirst puts fixes that are fixed diffs (a model's draft, a corrected
// fix) before the template fixes, keeping the order otherwise. A template fix
// is worked out again on the file as it stands, so it still fits after
// another fix changed the lines near it; a fixed diff only fits the file it
// was made against, so it goes first, while the file is as it was. The
// caller's slice is not changed.
func draftsFirst(rs []Request) []Request {
	out := make([]Request, 0, len(rs))
	for _, r := range rs {
		if isFixedDiff(r.Finding) {
			out = append(out, r)
		}
	}
	for _, r := range rs {
		if !isFixedDiff(r.Finding) {
			out = append(out, r)
		}
	}
	return out
}

func isFixedDiff(f finding.Finding) bool {
	return f.Fix != nil && f.Fix.Kind == finding.FixAIDraft && f.Fix.Patch != ""
}
