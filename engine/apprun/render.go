// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package apprun

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/tomosuai/tomosu/engine/appcontract"
	"github.com/tomosuai/tomosu/engine/finding"
)

// Marker starts the one pull request comment app run keeps updated.
func Marker(product string) string { return "<!-- " + product + "-app -->" }

// FixAllAction is the check run button the app service answers.
var FixAllAction = CheckAction{Label: appcontract.ActionFixAllLabel, Description: appcontract.ActionFixAllDescription, Identifier: appcontract.ActionFixAll}

// PRIChange is "PRI if merged": the base's score (nil when unknown) and the
// head's.
type PRIChange struct {
	Base *int
	Head int
}

func (p *PRIChange) String() string {
	if p.Base == nil {
		return strconv.Itoa(p.Head)
	}
	return fmt.Sprintf("%d → %d", *p.Base, p.Head)
}

// Plural is n with the word that fits it: "1 fix", "2 fixes".
func Plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// Headline is the first line of the comment and the check run's title:
// "Tomosu: 2 new problems, 1 fixed · PRI if merged: 71 → 69".
func Headline(display string, added, fixed int, p *PRIChange) string {
	s := fmt.Sprintf("%s: %s, %d fixed", display, Plural(added, "new problem", "new problems"), fixed)
	if p != nil {
		s += " · PRI if merged: " + p.String()
	}
	return s
}

// DefaultLimit is how many findings a comment lists.
const DefaultLimit = 20

// Report is a pull request's result, rendered as the comment, the check
// run's summary and the job summary.
type Report struct {
	Display string // product display name
	Command string // the comment command, "/" + product name
	New     []finding.Finding
	Fixed   int
	PRI     *PRIChange
	// Name gives a check's name ("" when unknown).
	Name func(checkID string) string
	// FixAll: the check run has the Fix all button.
	FixAll bool
	// Fork: fixes cannot be pushed to the pull request's repository.
	Fork bool
	// CheckURL is the check run's page, "" when there is none.
	CheckURL string
	// Plain says why the run is in plain mode, "" in app mode.
	Plain string
	// DocsURL is where the app's documentation is ("" to leave it out).
	DocsURL string
	Limit   int
}

func (r Report) name(id string) string {
	if r.Name != nil {
		if n := r.Name(id); n != "" {
			return n
		}
	}
	return id
}

// Markdown renders the report (without the comment marker).
func (r Report) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s**\n", Headline(r.Display, len(r.New), r.Fixed, r.PRI))
	limit := r.Limit
	if limit <= 0 {
		limit = DefaultLimit
	}
	writeTable(&b, r.New, r.name, limit, r.CheckURL)
	if r.Plain != "" {
		fmt.Fprintf(&b, "\n_Plain mode: %s. Findings are shown here and as annotations; nothing was posted to the pull request._\n", r.Plain)
		return b.String()
	}
	if len(r.New) > 0 {
		b.WriteString("\n**How to fix.** ")
		switch {
		case r.Fork:
			b.WriteString("This pull request comes from a fork, so fixes cannot be pushed to it. ")
		case r.FixAll:
			check := "the check run"
			if r.CheckURL != "" {
				check = "[the check run](" + r.CheckURL + ")"
			}
			fmt.Fprintf(&b, "**Fix all** on %s opens a pull request with every drop-in fix above. ", check)
		}
		if !r.Fork {
			fmt.Fprintf(&b, "Comment `%[1]s %[2]s <finding>` for one fix (`%[1]s %[2]s %[3]s` for every one), ", r.Command, appcontract.CommandFix, appcontract.FindingAll)
		} else {
			b.WriteString("Comment ")
		}
		fmt.Fprintf(&b, "`%[1]s %[2]s <finding>` for the reasoning, `%[1]s %[3]s` to scan again.", r.Command, appcontract.CommandExplain, appcontract.CommandRescan)
		if !r.Fork {
			b.WriteString(" Fixes arrive as a separate pull request into this branch: nothing is merged and this branch is never pushed to.")
		}
		b.WriteString("\n")
	}
	if r.DocsURL != "" {
		fmt.Fprintf(&b, "\n<sub>[How this works](%s)</sub>\n", r.DocsURL)
	}
	return b.String()
}

// writeTable lists findings as a Markdown table, at most limit rows.
func writeTable(b *strings.Builder, fs []finding.Finding, name func(string) string, limit int, checkURL string) {
	if len(fs) == 0 {
		return
	}
	b.WriteString("\n| Severity | Finding | Rule | Where | Risk |\n|---|---|---|---|---|\n")
	for i, f := range fs {
		if i == limit {
			break
		}
		id := "`" + cell(f.ID) + "`"
		if f.Fix.DropIn() {
			id += " (fix ready)"
		}
		fmt.Fprintf(b, "| %s | %s | %s | `%s:%d` | %s |\n", firstNonEmpty(f.Severity, finding.SeverityOf(f)), id,
			cell(name(f.CheckID)), cell(f.Location.File), f.Location.StartLine, cell(oneLine(f.Risk, 140)))
	}
	if len(fs) > limit {
		more := "and " + strconv.Itoa(len(fs)-limit) + " more"
		if checkURL != "" {
			more = "[" + more + "](" + checkURL + ") in the check run"
		}
		fmt.Fprintf(b, "\n%s.\n", more)
	}
}

// Overview is a full scan's result (a push to the default branch): how many
// findings, the first ones, and why the run is in plain mode if it is.
func Overview(display, commit string, fs []finding.Finding, name func(string) string, plain string) string {
	var b strings.Builder
	if len(commit) > 7 {
		commit = commit[:7]
	}
	fmt.Fprintf(&b, "**%s: %s at %s**\n", display, Plural(len(fs), "problem", "problems"), commit)
	if name == nil {
		name = func(id string) string { return id }
	}
	writeTable(&b, fs, func(id string) string { return firstNonEmpty(name(id), id) }, DefaultLimit, "")
	b.WriteString("\nThis is the baseline pull requests are compared with: they show only the problems they add or fix.\n")
	if plain != "" {
		fmt.Fprintf(&b, "\n_Plain mode: %s._\n", plain)
	}
	return b.String()
}

// cell keeps text inside one Markdown table cell.
func cell(s string) string {
	s = strings.NewReplacer("|", `\|`, "\r", " ", "\n", " ", "`", "'").Replace(s)
	return strings.TrimSpace(s)
}

// oneLine is the first line of s, cut to max runes.
func oneLine(s string, max int) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}

// ── Annotations ──────────────────────────────────────────────────────────────

// MaxAnnotations bounds a run's annotations (and so its API calls).
const MaxAnnotations = 500

// Annotations are the findings as warnings at their lines, keep deciding
// which (nil keeps all), at most max.
func Annotations(fs []finding.Finding, keep func(finding.Finding) bool, name func(string) string, max int) []Annotation {
	var out []Annotation
	for _, f := range fs {
		if len(out) == max {
			break
		}
		if keep != nil && !keep(f) {
			continue
		}
		line := max1(f.Location.StartLine)
		end := line
		if f.Location.EndLine > line {
			end = f.Location.EndLine
		}
		title := f.CheckID
		if name != nil && name(f.CheckID) != "" {
			title = name(f.CheckID)
		}
		msg := oneLine(firstNonEmpty(f.Risk, title), 400) + " (" + f.ID + ")"
		if f.Fix.DropIn() {
			msg += " A drop-in fix is ready."
		}
		out = append(out, Annotation{Path: f.Location.File, StartLine: line, EndLine: end, Level: "warning",
			Title: firstNonEmpty(f.Severity, finding.SeverityOf(f)) + ": " + title, Message: msg})
	}
	return out
}

func max1(n int) int {
	if n < 1 {
		return 1
	}
	return n
}

// WorkflowCommands writes annotations as GitHub Actions workflow commands
// (::warning file=…,line=…::message), which need no token.
func WorkflowCommands(w io.Writer, anns []Annotation) {
	for _, a := range anns {
		fmt.Fprintf(w, "::warning file=%s,line=%d,endLine=%d,title=%s::%s\n", escapeProperty(a.Path), a.StartLine, a.EndLine,
			escapeProperty(a.Title), escapeData(a.Message))
	}
}

// escapeData and escapeProperty are the workflow commands' own escaping.
func escapeData(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(s)
}

func escapeProperty(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A", ":", "%3A", ",", "%2C").Replace(s)
}

// AppendSummary adds Markdown to the job summary file ("" does nothing).
func AppendSummary(path, md string) error {
	if path == "" {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(f, md+"\n"); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Fence wraps text in a Markdown code block that the text cannot close.
func Fence(text string) string {
	fence := "```"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	return fence + "text\n" + strings.TrimRight(text, "\n") + "\n" + fence + "\n"
}
