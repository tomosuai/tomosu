// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package correlate joins pre-merge findings with runtime findings and
// assigns every recommendation exactly one origin label:
//
//   - Pre-merge + Runtime: a pre-merge check matched code where its paired
//     runtime signal fired;
//   - Runtime: a runtime signal fired and was traced to code no pre-merge
//     check matched;
//   - Pre-merge review: a pre-merge check matched and no paired signal fired.
//
// A pre-merge finding and a runtime finding are joined when both hold:
//
//  1. the checks are paired in the rules matrix: either one lists the other
//     in pairs_with, or they are the two halves of one error-code row
//     (E18.x.pre-merge and E18.x.runtime);
//  2. they point at the same code: the same file and function in the same
//     repository. When both sides know the kind of dependency involved (HTTP,
//     database, cache, AI provider…), it must agree too; when one side does
//     not, the join is made at function level with lower confidence.
//
// Pairings are data in the rules, so changing them never needs a code change.
package correlate

import (
	"fmt"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/rules"
)

// FunctionLevel scales link confidence when the join could only be made by
// function, not by the kind of call.
const FunctionLevel = 0.8

// Paired reports whether a pre-merge check and a runtime signal are paired.
func Paired(pre, rt string, checks map[string]*rules.Check) bool {
	if c := checks[pre]; c != nil && contains(c.PairsWith, rt) {
		return true
	}
	if c := checks[rt]; c != nil && contains(c.PairsWith, pre) {
		return true
	}
	ps, ok1 := strings.CutSuffix(pre, ".pre-merge")
	rs, ok2 := strings.CutSuffix(rt, ".runtime")
	return ok1 && ok2 && ps == rs
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// Join returns pre-merge findings (upgraded to Pre-merge + Runtime where a
// paired signal fired on the same code) and the runtime findings no
// pre-merge finding absorbed, ranked. Only runtime findings with a code
// location take part; the rest pass through as Runtime.
func Join(pre, rt []finding.Finding, checks map[string]*rules.Check) []finding.Finding {
	type key struct{ file, symbol string }
	byCode := map[key][]int{}
	for i, r := range rt {
		if r.Location.File != "" {
			k := key{r.Location.File, r.Location.Symbol}
			byCode[k] = append(byCode[k], i)
		}
	}
	used := make([]bool, len(rt))
	out := make([]finding.Finding, 0, len(pre)+len(rt))
	for _, p := range pre {
		p.Origin = finding.OriginPreMerge
		var evs []finding.Evidence
		var what []string
		for _, i := range byCode[key{p.Location.File, p.Location.Symbol}] {
			r := rt[i]
			if !sameRepo(p.Location.Repo, r.Location.Repo) || !Paired(p.CheckID, r.CheckID, checks) {
				continue
			}
			for _, e := range r.Evidence {
				precise, ok := kindsAgree(p.Dependencies, e.Dependency)
				if !ok {
					continue
				}
				e.LinkDetail = joinDetail(e.LinkDetail, precise, p.Location.Commit, r.Location.Commit)
				if !precise {
					e.Confidence *= FunctionLevel
				}
				evs = append(evs, e)
				what = append(what, fmt.Sprintf("paired production signal %s fired on %s", r.CheckID, e.Subject))
				used[i] = true
			}
		}
		if len(evs) > 0 {
			p.Origin = finding.OriginBoth
			p.Evidence = append(append([]finding.Evidence{}, p.Evidence...), evs...)
			p.Reasoning.WhatMatched = append(append([]string{}, p.Reasoning.WhatMatched...), what...)
		}
		p.Reasoning.Ranking = Ranking(p)
		out = append(out, p)
	}
	for i, r := range rt {
		if used[i] {
			continue
		}
		r.Origin = finding.OriginRuntime
		r.Reasoning.Ranking = Ranking(r)
		out = append(out, r)
	}
	Sort(out)
	return out
}

func sameRepo(a, b string) bool {
	return a == "" || b == "" || strings.EqualFold(strings.TrimSuffix(a, ".git"), strings.TrimSuffix(b, ".git"))
}

// kindsAgree says whether the dependency kinds allow a join, and whether
// they make it precise (both known and equal).
func kindsAgree(code []string, runtime string) (precise, ok bool) {
	if runtime == "" || len(code) == 0 {
		return false, true
	}
	if contains(code, runtime) {
		return true, true
	}
	// AI provider SDKs make HTTP calls underneath, so the HTTP-level view of
	// the same calls belongs to the same code, at function-level confidence.
	if runtime == KindHTTP && contains(code, KindGenAI) {
		return false, true
	}
	return false, false
}

func joinDetail(detail string, precise bool, codeCommit, runCommit string) string {
	how := "matched to this code by function"
	if precise {
		how = "matched to this code by function and kind of call"
	}
	if codeCommit != "" && runCommit != "" && !strings.HasPrefix(codeCommit, runCommit) && !strings.HasPrefix(runCommit, codeCommit) {
		how += fmt.Sprintf("; seen in production on the deployed version (%s)", short(runCommit))
	}
	if detail == "" {
		return how
	}
	return detail + "; " + how
}

func short(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	return c
}

// Ranking states, in words, how a finding was ranked.
func Ranking(f finding.Finding) string {
	return fmt.Sprintf("%s · weight %.2f%s", f.Origin.Label(), f.Weight, strength(f))
}

func strength(f finding.Finding) string {
	if len(f.Evidence) == 0 {
		return ""
	}
	best := 0.0
	for _, e := range f.Evidence {
		best = max(best, e.Confidence)
	}
	return fmt.Sprintf(" · strongest code link %.0f%%", best*100)
}

// Sort orders findings: seen in production (Pre-merge + Runtime) first, then
// Runtime, then Pre-merge review; within each, by weight, then by how sure
// the code link is, then by location.
func Sort(fs []finding.Finding) {
	conf := func(f finding.Finding) float64 {
		best := 0.0
		for _, e := range f.Evidence {
			best = max(best, e.Confidence)
		}
		return best
	}
	sort.SliceStable(fs, func(i, j int) bool {
		a, b := fs[i], fs[j]
		if a.Origin.Rank() != b.Origin.Rank() {
			return a.Origin.Rank() < b.Origin.Rank()
		}
		if wa, wb := a.RankWeight(), b.RankWeight(); wa != wb {
			return wa > wb
		}
		if ca, cb := conf(a), conf(b); ca != cb {
			return ca > cb
		}
		if a.Location.File != b.Location.File {
			return a.Location.File < b.Location.File
		}
		if a.Location.StartLine != b.Location.StartLine {
			return a.Location.StartLine < b.Location.StartLine
		}
		return a.CheckID < b.CheckID
	})
}
