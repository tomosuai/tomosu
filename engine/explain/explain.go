// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package explain builds the deterministic reasoning trail behind a finding:
// what matched, the runtime evidence, how code and
// production were linked, why it matters, why this fix, the check's track
// record and how it was ranked. Every surface (CLI, local UI, API) renders
// the same trail. It never contains check logic: only the facts of the
// user's own code and production data.
package explain

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Step is one part of the trail.
type Step struct {
	Title string   `json:"title"`
	Lines []string `json:"lines"`
}

// Trail returns the reasoning trail. c may be nil (check not in the current
// rules).
func Trail(f finding.Finding, c *rules.Check) []Step {
	name := f.CheckID
	if c != nil && c.Name != "" {
		name = c.Name + " (" + f.CheckID + ")"
	}
	what := Step{Title: "What matched", Lines: []string{fmt.Sprintf("%s, category %s, version %d", name, f.Category, f.CheckVersion)}}
	if f.Location.File != "" {
		loc := fmt.Sprintf("%s:%d", f.Location.File, f.Location.StartLine)
		if f.Location.Symbol != "" {
			loc += " in " + f.Location.Symbol
		}
		if f.Location.Repo != "" {
			loc += " · " + f.Location.Repo
		}
		if f.Location.Commit != "" {
			loc += " @ " + short(f.Location.Commit)
		}
		what.Lines = append(what.Lines, loc)
	}
	what.Lines = append(what.Lines, f.Reasoning.WhatMatched...)

	evidence := Step{Title: "Runtime evidence"}
	link := Step{Title: "How code and production were linked"}
	if len(f.Evidence) == 0 {
		evidence.Lines = []string{"No paired production signal has fired on this code."}
		link.Lines = []string{"Not linked to production data: this finding comes from the code alone."}
	}
	for _, e := range f.Evidence {
		head := e.Summary
		if e.Status != "" {
			head += " · " + e.Status
		}
		evidence.Lines = append(evidence.Lines, head)
		where := strings.Trim(strings.Join([]string{e.Service, versionOf(e.Version), e.Window}, " · "), " ·")
		if where != "" {
			evidence.Lines = append(evidence.Lines, "  "+strings.ReplaceAll(where, " ·  · ", " · "))
		}
		if !e.FirstSeen.IsZero() {
			evidence.Lines = append(evidence.Lines, fmt.Sprintf("  first seen %s, last seen %s", e.FirstSeen.UTC().Format("2006-01-02 15:04 UTC"), e.LastSeen.UTC().Format("15:04 UTC")))
		}
		if rows := StatRows(e.Stats); len(rows) > 0 {
			parts := make([]string, len(rows))
			for i, r := range rows {
				parts[i] = r[0] + " " + r[1]
			}
			evidence.Lines = append(evidence.Lines, "  "+strings.Join(parts, " · "))
		}
		l := "not linked to code"
		if e.LinkMethod != "" {
			l = fmt.Sprintf("%s, confidence %.0f%%", e.LinkMethod, e.Confidence*100)
		}
		if e.LinkDetail != "" {
			l += ": " + e.LinkDetail
		}
		link.Lines = append(link.Lines, l)
	}
	if inv := f.Investigation; inv != nil {
		// How the runtime investigation reached this code.
		if inv.Cause != "" {
			link.Lines = append(link.Lines, "Runtime investigation: "+inv.Cause)
		}
		for i, s := range inv.Suspects {
			where := s.File
			if s.Line > 0 {
				where += fmt.Sprintf(":%d", s.Line)
			}
			if s.Symbol != "" {
				where += " " + s.Symbol
			}
			link.Lines = append(link.Lines, fmt.Sprintf("  suspect %d: %s (score %.0f%%): %s", i+1, where, s.Score*100, strings.Join(s.Why, "; ")))
		}
		if inv.Agent != "" {
			link.Lines = append(link.Lines, "  "+inv.Agent)
		}
		for _, a := range inv.AlsoHere {
			link.Lines = append(link.Lines, fmt.Sprintf("  also in this code, not the cause: %s at %s:%d %s", a.CheckID, a.File, a.Line, a.Symbol))
		}
		if inv.Changes != "" {
			link.Lines = append(link.Lines, "  "+inv.Changes)
		}
	}

	why := Step{Title: "Why it matters", Lines: nonEmpty(f.Risk, f.Reasoning.WhyItMatters)}

	fix := Step{Title: "Why this fix"}
	switch {
	case f.Fix.DropIn():
		fix.Lines = append(fix.Lines, "A drop-in change is ready (template fix).")
		fix.Lines = append(fix.Lines, nonEmpty(f.Fix.Guidance)...)
		if f.Fix.BehaviorNote != "" {
			fix.Lines = append(fix.Lines, "Behaviour change: "+f.Fix.BehaviorNote)
		}
		for _, s := range f.Fix.Safety {
			fix.Lines = append(fix.Lines, "✓ "+s)
		}
		if !f.Fix.Verified {
			fix.Lines = append(fix.Lines, "Unverified until your build and tests run with it.")
		}
	case f.Fix != nil:
		fix.Lines = append(fix.Lines, nonEmpty(f.Fix.Guidance, f.Reasoning.WhyThisFix)...)
		if f.Fix.NoDropIn != "" {
			fix.Lines = append(fix.Lines, "No drop-in change: "+f.Fix.NoDropIn+".")
		}
		if f.Fix.BehaviorNote != "" {
			fix.Lines = append(fix.Lines, "Behaviour change: "+f.Fix.BehaviorNote)
		}
	default:
		fix.Lines = nonEmpty(f.Reasoning.WhyThisFix)
	}
	if len(fix.Lines) == 0 {
		fix.Lines = []string{"No fix guidance for this signal yet."}
	}

	record := Step{Title: "Track record", Lines: []string{"No track record yet for this check (applied, kept and impact are collected once learning signals are on)."}}
	rank := Step{Title: "Ranking", Lines: []string{firstNonEmpty(f.Reasoning.Ranking, f.Origin.Label()), "Priority scores (PRI) are not enabled."}}
	steps := []Step{what, evidence, link, why, fix, record, rank}
	if m := f.Model; m != nil {
		ma := Step{Title: finding.Agent() + " (your own model)"}
		switch m.Verdict {
		case finding.VerdictConfirmed:
			ma.Lines = append(ma.Lines, "Verified: "+finding.Agent()+" agrees.")
		case finding.VerdictDoubtful:
			ma.Lines = append(ma.Lines, "Doubted ("+m.Reason+"): ranked lower; the finding stands.")
		case finding.VerdictFixUnsuitable:
			ma.Lines = append(ma.Lines, "The rule's fix may not suit this code ("+m.Reason+"); it is unchanged.")
		}
		for _, g := range m.Grounding {
			ma.Lines = append(ma.Lines, "Grounded: "+g)
		}
		for i, st := range m.Steps {
			ma.Lines = append(ma.Lines, fmt.Sprintf("Step %d: %s", i+1, AgentWords(st)))
		}
		if a := m.AlternativeFix; a != nil && a.Patch != "" {
			ma.Lines = append(ma.Lines, "An alternative fix drafted by "+finding.Agent()+" is offered next to the rule's fix.")
		}
		if m.Provider != "" {
			ma.Lines = append(ma.Lines, "Runs on: "+m.Provider)
		}
		steps = append(steps, ma)
	}
	for i := range steps {
		for j := range steps[i].Lines {
			steps[i].Lines[j] = AgentWords(steps[i].Lines[j])
		}
	}
	return steps
}

// agentWords rewrites how stored explanations name model assist ("AI-
// suggested", "a model reviewing ...") into how the console names it
// (Tomosu Agent), so findings saved before the change read the same.
var agentWords = []string{
	"no rule matched (AI-suggested)", "no rule matched",
	"AI-suggested, unverified", "found by the agent, no checked fix yet",
	"AI-suggested", "found by " + "\x00",
	"AI-drafted", "drafted by " + "\x00",
	"a model reviewing", "\x00 reviewing",
	"the model named", "\x00 named",
	"your model", "\x00",
	"found by the agent", "found by \x00",
	"judged by the model", "judged by \x00",
	"judged by the agent", "judged by \x00",
}

// AgentWords applies agentWords to one line.
func AgentWords(s string) string {
	agent := finding.Agent()
	for i := 0; i+1 < len(agentWords); i += 2 {
		s = strings.ReplaceAll(s, agentWords[i], strings.ReplaceAll(agentWords[i+1], "\x00", agent))
	}
	return s
}

func versionOf(v string) string {
	if v == "" {
		return ""
	}
	return "version " + v
}

func short(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	return c
}

func nonEmpty(v ...string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range v {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// Text writes the trail for the terminal.
func Text(w io.Writer, f finding.Finding, c *rules.Check) {
	fmt.Fprintf(w, "%s  [%s]\n\n", f.ID, f.Origin.Label())
	for i, s := range Trail(f, c) {
		fmt.Fprintf(w, "%d. %s\n", i+1, s.Title)
		for _, l := range s.Lines {
			fmt.Fprintf(w, "   %s\n", l)
		}
		fmt.Fprintln(w)
	}
	if f.Fix.DropIn() {
		fmt.Fprintln(w, "Change:")
		fmt.Fprint(w, f.Fix.Patch)
	}
}

// --- evidence numbers ---

// StatRows renders evidence stats in a stable, readable order.
func StatRows(m map[string]any) [][2]string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([][2]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, [2]string{StatLabel(k), StatValue(k, m[k])})
	}
	return out
}

var statLabels = map[string]string{
	"count": "requests", "requests": "requests", "calls": "calls", "rate_per_min": "per minute", "base_rate_per_min": "per minute before",
	"error_rate": "errors", "base_error_rate": "errors before", "p50_ms": "p50", "p95_ms": "p95", "p99_ms": "p99", "base_p99_ms": "p99 before",
	"slow_share_1000": "slower than 1 s", "share_5xx": "5xx responses", "share_429": "429 responses", "err_avg_ms": "avg failed",
	"ok_avg_ms": "avg succeeded", "calls_per_request": "calls per request", "repeat_share": "requests that repeated the call",
	"fast_retries": "retries under 1 s after a failure", "timeout_share": "timed out", "refused": "refused or reset", "dns_failures": "DNS failures",
	"second_mode_share": "share in the slow group", "second_mode_slower_x": "slow group is slower by", "severity": "level",
	"per_min": "per minute", "base_per_min": "per minute before", "peak_per_min": "peak per minute", "trace_share": "with trace id",
	"logs": "log lines", "base_logs": "log lines before", "error_log_share": "error lines", "base_error_log_share": "error lines before",
	"first": "first", "last": "last", "max": "max", "avg": "average", "growth": "growth", "rising_share": "minutes rising", "minutes": "minutes",
}

// StatLabel is the readable name of a stat.
func StatLabel(k string) string {
	if l, ok := statLabels[k]; ok {
		return l
	}
	return k
}

var severities = map[int]string{1: "trace", 5: "debug", 9: "info", 13: "warning", 17: "error", 21: "fatal"}

// StatValue formats a stat value.
func StatValue(k string, v any) string {
	f, isNum := toFloat(v)
	if !isNum {
		return fmt.Sprint(v)
	}
	switch {
	case strings.HasSuffix(k, "_ms"):
		if f >= 1000 {
			return fmt.Sprintf("%.1f s", f/1000)
		}
		return fmt.Sprintf("%.0f ms", f)
	case k == "error_rate" || k == "base_error_rate" || k == "repeat_share" || k == "timeout_share" || k == "trace_share" || k == "growth" ||
		k == "rising_share" || k == "error_log_share" || k == "base_error_log_share" || k == "second_mode_share" ||
		strings.HasPrefix(k, "share_") || strings.HasPrefix(k, "slow_share_"):
		return fmt.Sprintf("%.1f%%", f*100)
	case k == "second_mode_slower_x":
		return fmt.Sprintf("%.0f×", f)
	case k == "severity":
		n := int(f)
		best := ""
		for lvl, name := range severities {
			if n >= lvl && (best == "" || lvl > levelOf(best)) {
				best = name
			}
		}
		return best
	}
	if f == float64(int64(f)) {
		return fmt.Sprintf("%d", int64(f))
	}
	return fmt.Sprintf("%.2f", f)
}

func levelOf(name string) int {
	for l, n := range severities {
		if n == name {
			return l
		}
	}
	return 0
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	}
	return 0, false
}
