// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package apprun

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixes"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/internal/safepath"
)

// FixFile is one file of a fix commit.
type FixFile struct {
	Path    string
	Mode    string // git's file mode, 100644 or 100755
	Content []byte
}

// FixPlan is what a fix commit changes, and what it leaves out and why.
type FixPlan struct {
	Files   []FixFile
	Applied []finding.Finding
	// Refused are the findings left out: "`<id>`: <why>".
	Refused []string
}

// PlanFixes applies the drop-in fixes of fs to the files at dir (commit sha
// of g's repository), with the same edits as `fix accept`
// (fixes.ApplyText), never writing them: the new contents become the fix
// commit. Edits under .github/workflows are refused, as are links, other
// files that are not regular, and anything outside dir.
func PlanFixes(ctx context.Context, g Git, dir, sha string, fs []finding.Finding) FixPlan {
	var p FixPlan
	byFile := map[string][]finding.Finding{}
	var order []string
	for _, f := range fs {
		switch {
		case !f.Fix.DropIn():
			p.Refused = append(p.Refused, fmt.Sprintf("`%s`: no drop-in fix", f.ID))
		case Protected(f.Location.File):
			p.Refused = append(p.Refused, fmt.Sprintf("`%s`: %s never changes files under .github/workflows", f.ID, brand.DisplayName))
		default:
			if byFile[f.Location.File] == nil {
				order = append(order, f.Location.File)
			}
			byFile[f.Location.File] = append(byFile[f.Location.File], f)
		}
	}
	for _, file := range order {
		group := byFile[file]
		refuse := func(why string) {
			for _, f := range group {
				p.Refused = append(p.Refused, fmt.Sprintf("`%s`: %s", f.ID, why))
			}
		}
		mode := "100644"
		if ls, err := g.Run(ctx, dir, nil, "ls-tree", sha, "--", file); err == nil && ls != "" {
			mode = strings.Fields(ls)[0]
		}
		if mode != "100644" && mode != "100755" {
			refuse("not a regular file")
			continue
		}
		path, err := safepath.Join(dir, file)
		if err != nil {
			refuse("outside the repository")
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			refuse("could not be read")
			continue
		}
		var edits []finding.TextEdit
		for _, f := range group {
			edits = append(edits, f.Fix.Edits...)
		}
		out, err := fixes.ApplyText(src, edits)
		if err != nil {
			refuse("the fix no longer fits the file")
			continue
		}
		p.Files = append(p.Files, FixFile{Path: file, Mode: mode, Content: out})
		p.Applied = append(p.Applied, group...)
	}
	return p
}

// FixText is a fix pull request's title and body: each applied finding and
// its fix, what was left out, who asked, and that nothing is merged. name
// gives a check's name ("" when unknown).
func FixText(display string, pr *Pull, d Dispatch, plan FixPlan, name func(checkID string) string) (title, body string) {
	checkName := func(id string) string {
		if name != nil {
			return firstNonEmpty(name(id), id)
		}
		return id
	}
	title = fmt.Sprintf("%s fixes for #%d", display, pr.Number)
	if len(plan.Applied) == 1 {
		f := plan.Applied[0]
		title = fmt.Sprintf("%s fix: %s in %s", display, checkName(f.CheckID), f.Location.File)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Drop-in fixes from %s's rules for problems in #%d.\n\n", display, pr.Number)
	for _, f := range plan.Applied {
		fmt.Fprintf(&b, "- `%s` **%s** at `%s:%d`: %s", f.ID, checkName(f.CheckID), f.Location.File,
			f.Location.StartLine, strings.TrimSpace(f.Risk))
		if f.Fix.Guidance != "" {
			fmt.Fprintf(&b, " Fix: %s", strings.TrimSpace(f.Fix.Guidance))
		}
		b.WriteString("\n")
	}
	if len(plan.Refused) > 0 {
		fmt.Fprintf(&b, "\nLeft out: %s.\n", strings.Join(plan.Refused, "; "))
	}
	b.WriteString("\n")
	if d.RequestedBy != "" {
		fmt.Fprintf(&b, "Requested by @%s on #%d. ", d.RequestedBy, pr.Number)
	} else {
		fmt.Fprintf(&b, "Requested on #%d. ", pr.Number)
	}
	fmt.Fprintf(&b, "Review before merging; %s never merges. The fixes are unverified until your tests pass.\n", display)
	return title, b.String()
}
