// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package report

// Renderers for code hosts: the pull/merge request comment (same content as
// the GitHub Action's), GitLab's Code Quality report and Bitbucket's Code
// Insights annotations. For a public repository the comment carries no
// runtime evidence: origin labels that say a finding was seen in production
// are shown as pre-merge, and no production numbers are included.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/tomosuai/tomosu/engine/finding"
)

// CommentMarker identifies the comment so it is updated in place.
const CommentMarker = "<!-- reliability-scan-summary -->"

const maxComment = 20

// Markdown renders the PR/MR comment.
func Markdown(r *Report, name string, public bool) string {
	var b strings.Builder
	b.WriteString(CommentMarker + "\n")
	fs := r.Findings
	if len(fs) == 0 {
		fmt.Fprintf(&b, "### %s: no reliability findings on the changed lines\n", name)
	} else {
		fmt.Fprintf(&b, "### %s: %s on the changed lines\n\n", name, plural(len(fs), "reliability finding"))
	}
	for i, f := range fs {
		if i == maxComment {
			fmt.Fprintf(&b, "…and %d more in the code scanning results.\n", len(fs)-maxComment)
			break
		}
		label := f.Origin.Label()
		sf := f
		if public {
			label = finding.OriginPreMerge.Label()
			sf.Origin = finding.OriginPreMerge // severity must not reveal production either
		}
		where := fmt.Sprintf("`%s:%d`", f.Location.File, f.Location.StartLine)
		if f.Location.Symbol != "" {
			where += " in `" + f.Location.Symbol + "`"
		}
		fmt.Fprintf(&b, "<details><summary><b>%s</b> · <b>%s</b> · %s · %s</summary>\n\n", finding.SeverityOf(sf), f.CheckID, where, label)
		if f.AISuggested() {
			b.WriteString("_" + finding.RouteName[finding.RouteModelFound] + " (your own model): no existing rule matched; check it before acting._\n\n")
		}
		fmt.Fprintf(&b, "**Risk.** %s\n\n", f.Risk)
		if m := f.Model; m != nil {
			switch m.Verdict {
			case finding.VerdictDoubtful:
				fmt.Fprintf(&b, "_%s doubts it, ranked lower: %s_\n\n", finding.Agent(), m.Reason)
			case finding.VerdictFixUnsuitable:
				fmt.Fprintf(&b, "_%s: the rule's fix may not suit this code: %s_\n\n", finding.Agent(), m.Reason)
			}
		}
		switch {
		case f.Fix.DropIn():
			b.WriteString("**Fix** (drop-in; unverified until your tests pass):\n\n```diff\n" + strings.TrimRight(f.Fix.Patch, "\n") + "\n```\n")
			if f.Fix.BehaviorNote != "" {
				fmt.Fprintf(&b, "\n_%s_\n", f.Fix.BehaviorNote)
			}
		case f.Fix != nil && f.Fix.Kind == finding.FixAIDraft && f.Fix.Patch != "":
			b.WriteString("**" + finding.RouteName[finding.RouteModelFix] + "**: the fix was drafted by " + finding.Agent() + " (passed the same checks as a rule's fix; run your tests):\n\n```diff\n" + strings.TrimRight(f.Fix.Patch, "\n") + "\n```\n")
		case f.Fix != nil && f.Fix.Guidance != "":
			fmt.Fprintf(&b, "**How to fix.** %s\n", f.Fix.Guidance)
		}
		if m := f.Model; m != nil && m.AlternativeFix != nil && m.AlternativeFix.Patch != "" {
			b.WriteString("\n**Alternative fix by " + finding.Agent() + "** (the rule's fix above is unchanged):\n\n```diff\n" + strings.TrimRight(m.AlternativeFix.Patch, "\n") + "\n```\n")
		}
		if m := f.Model; m != nil && len(m.Steps) > 0 {
			b.WriteString("\n<details><summary>Why (agent steps)</summary>\n\n")
			for _, s := range m.Steps {
				fmt.Fprintf(&b, "- %s\n", s)
			}
			b.WriteString("</details>\n")
		}
		b.WriteString("\n</details>\n\n")
	}
	if r.Model != nil {
		fmt.Fprintf(&b, "<sub>%s</sub>\n", r.Model.Line())
	}
	return b.String()
}

func fingerprint(f finding.Finding) string {
	h := sha256.Sum256([]byte(f.ID + "|" + f.CheckID))
	return hex.EncodeToString(h[:16])
}

// severityOf maps a finding's severity (Critical, High, Low) to a host's
// severity scale.
func severityOf(f finding.Finding) string {
	switch finding.SeverityOf(f) {
	case finding.SeverityCritical:
		return "critical"
	case finding.SeverityHigh:
		return "major"
	}
	return "minor"
}

// GitLabCodeQuality writes GitLab's Code Quality report (a CI artifact shown
// in the merge request).
func GitLabCodeQuality(w io.Writer, r *Report) error {
	type lines struct {
		Begin int `json:"begin"`
	}
	type loc struct {
		Path  string `json:"path"`
		Lines lines  `json:"lines"`
	}
	type issue struct {
		Description string `json:"description"`
		CheckName   string `json:"check_name"`
		Fingerprint string `json:"fingerprint"`
		Severity    string `json:"severity"`
		Location    loc    `json:"location"`
	}
	out := make([]issue, 0, len(r.Findings))
	for _, f := range r.Findings {
		name := f.Title
		if c := r.Checks[f.CheckID]; name == "" && c != nil {
			name = c.Name
		}
		desc := strings.TrimSpace(name + ": " + f.Risk)
		if f.AISuggested() {
			desc += " (found by " + finding.Agent() + ")"
		}
		out = append(out, issue{Description: desc, CheckName: f.CheckID, Fingerprint: fingerprint(f), Severity: severityOf(f),
			Location: loc{Path: f.Location.File, Lines: lines{Begin: max(f.Location.StartLine, 1)}}})
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// InsightsAnnotation is one Bitbucket Code Insights annotation.
type InsightsAnnotation struct {
	ExternalID, Summary, Details, Path, Severity string
	Line                                         int
}

// BitbucketInsights returns the report's summary figures and annotations.
func BitbucketInsights(r *Report) (result string, details string, anns []InsightsAnnotation) {
	result = "PASSED"
	if len(r.Findings) > 0 {
		result = "FAILED"
	}
	details = plural(len(r.Findings), "reliability finding")
	if r.Model != nil {
		details += ". " + r.Model.Line()
	}
	sev := map[string]string{"critical": "CRITICAL", "major": "HIGH", "minor": "MEDIUM", "info": "LOW"}
	for _, f := range r.Findings {
		sum := f.CheckID + ": " + f.Risk
		if len(sum) > 450 {
			sum = sum[:450] + "…"
		}
		det := ""
		if f.Fix != nil {
			det = f.Fix.Guidance
		}
		anns = append(anns, InsightsAnnotation{ExternalID: f.ID, Summary: sum, Details: det, Path: f.Location.File, Line: max(f.Location.StartLine, 1), Severity: sev[severityOf(f)]})
	}
	return
}
