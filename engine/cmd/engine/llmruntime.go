// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/models"
)

// maxRuntimeSuspects is how many of an investigation's suspects Tomosu Agent
// reads. It names every cause it finds in them: there is no limit on causes,
// since a limit lets the first function read use it all and hides the one
// the error came from.
const (
	maxRuntimeSuspects = 3
	// minSuspectShare is how strong a suspect must be, against the best one,
	// to be read too: the agent reads the function production points at, not
	// every function around it. Suspect scores are scaled so the best is 1.
	minSuspectShare = 0.6
)

// applyRuntime asks Tomosu Agent about a runtime signal no rule finding
// explains. It reads the
// investigation's top suspects with a redacted summary of the production
// evidence, names the cause under a rule category, and, with llm.draft on,
// drafts a fix verified like any draft. It returns the grounded findings
// (origin Runtime, found by Tomosu Agent), or nil.
func (s *llmStage) applyRuntime(ctx context.Context, r finding.Finding) []finding.Finding {
	if s.cfg == nil || !s.cfg.LLM.Enabled || !config.On(s.cfg.LLM.Review) || s.root == "" || s.idx == nil ||
		r.Investigation == nil || len(r.Investigation.Suspects) == 0 {
		return nil
	}
	limit := s.begin()
	runCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	out := s.runtimeCause(runCtx, r)
	s.remember(out)
	return out
}

func (s *llmStage) runtimeCause(ctx context.Context, r finding.Finding) []finding.Finding {
	cats := reviewCategories(s.src)
	if len(cats) == 0 {
		return nil
	}
	var targets []target
	seen := map[*indexer.Site]bool{}
	for _, sp := range r.Investigation.Suspects {
		if len(targets) == maxRuntimeSuspects {
			break
		}
		if !worthReading(len(targets), sp) {
			continue
		}
		t, ok := suspectTarget(s.idx, sp)
		if !ok || seen[t.site] {
			continue
		}
		seen[t.site] = true
		targets = append(targets, t)
	}
	items := s.reviewItems(targets)
	if len(items) == 0 {
		return nil
	}
	evidence := s.evidenceSummary(r)
	overhead := models.ReviewOverhead(cats) + models.EstimateTokens(evidence)
	batches := pack(s, items, func(it reviewItem) int { return models.ReviewFunctionCost(it.fn) }, overhead)
	if len(batches) == 0 {
		return nil
	}
	s.notify("investigating production signal "+r.CheckID+", which no rule explains", len(batches), countItems(batches))
	subject := r.CheckID
	if len(r.Evidence) > 0 && r.Evidence[0].Subject != "" {
		subject += " on " + r.Evidence[0].Subject
	}
	var out []finding.Finding
	origin := map[string]reviewItem{}
	rated := map[string]string{}
	perFunction := map[int]int{}
	for _, b := range batches {
		in := models.ReviewBatchInput{Categories: cats, Evidence: evidence}
		byID := map[int]reviewItem{}
		for _, it := range b {
			in.Functions = append(in.Functions, it.fn)
			byID[it.fn.ID] = it
		}
		sugg, err := models.ReviewBatch(ctx, s.mc, in, nil)
		if err != nil {
			s.stop(err)
			break
		}
		// The line production reports the error from is never left out.
		sugg = append(sugg, loggedLineCauses(b, r.Investigation.Clues, sugg, cats)...)
		for _, g := range sugg {
			it, known := byID[g.Function]
			if !known {
				continue
			}
			grounds, ok := ground(it, g.Suggestion)
			if !ok {
				s.sum.Ungrounded++
				fmt.Fprintf(s.errw, "note: runtime investigation of %s: the model named a cause in %s (category %s, lines %d-%d) but the quoted code is not there, so it was dropped\n",
					r.CheckID, describeFunc(it.t), g.Category, g.Line, g.EndLine)
				continue
			}
			perFunction[g.Function]++
			f := s.suggestion(it.t, it.region, it.lines, g.Suggestion)
			f.Origin = finding.OriginRuntime
			for _, e := range r.Evidence {
				e.LinkDetail = finding.Agent() + " named this code as the cause after reading the likely causes with the production evidence"
				f.Evidence = append(f.Evidence, e)
			}
			inv := *r.Investigation
			inv.Signals = []string{r.CheckID}
			read := "the most likely function"
			if len(items) > 1 {
				read = fmt.Sprintf("the %d most likely functions", len(items))
			}
			inv.Cause = fmt.Sprintf("%s read %s with the production evidence for %s and named this as the cause. No rule matched there.",
				finding.Agent(), read, subject)
			f.Investigation = &inv
			f.Reasoning.WhatMatched = []string{
				fmt.Sprintf("production signal %s fired; the runtime investigation found %d suspect function(s) and no rule matched them", subject, len(r.Investigation.Suspects)),
				fmt.Sprintf("%s reviewed %s with the production evidence and named this as the cause (found by %s)", finding.Agent(), describeFunc(it.t), finding.Agent()),
			}
			nt := s.note(&f)
			nt.Grounding = grounds
			nt.Steps = append(nt.Steps,
				"runtime: the investigation ranked "+describeFunc(it.t)+" among the likely causes of "+subject,
				"review: the model named category "+g.Category+" and lines "+lineRange(f.Location),
				"grounding: "+strings.Join(grounds, "; "))
			out = append(out, f)
			origin[f.ID] = it
			rated[f.ID] = g.Severity
			s.setExample(f, it)
		}
	}
	for _, b := range batches {
		for _, it := range b {
			if perFunction[it.fn.ID] == 0 {
				fmt.Fprintf(s.errw, "note: runtime investigation of %s: read %s and the model named no cause in it\n", r.CheckID, describeFunc(it.t))
			}
		}
	}
	out = dedupe(out)
	s.sum.NewPatterns += len(out)
	if config.On(s.cfg.LLM.Draft) && len(out) > 0 && !s.stopped() {
		s.draftSuggestions(ctx, out, origin)
	}
	for i := range out {
		f := &out[i]
		checked := f.Fix != nil && f.Fix.Kind == finding.FixAIDraft && len(f.Fix.Safety) > 0
		sev := rated[f.ID]
		f.Weight = s.src.agentWeightRated(f.Category, sev, checked)
		f.Reasoning.Ranking = agentRanking(f.Origin, f.Weight, f.Category, sev, checked)
	}
	return out
}

// applyRuntimeDrafts drafts fixes, first and with the redacted production
// summary, for rule findings production points at that have no drop-in fix:
// the runtime investigation named them
// as a signal's cause, so a fix for them is a fix for what production shows.
// It returns the findings with the drafts that passed verification attached.
func (s *llmStage) applyRuntimeDrafts(ctx context.Context, fs []finding.Finding) []finding.Finding {
	if s.cfg == nil || !s.cfg.LLM.Enabled || !config.On(s.cfg.LLM.Draft) || s.root == "" || s.idx == nil || len(fs) == 0 {
		return fs
	}
	limit := s.begin()
	runCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	work := append([]finding.Finding(nil), fs...)
	s.prodEvidence = map[string]string{}
	for _, f := range work {
		if sum := s.findingEvidence(f); sum != "" {
			s.prodEvidence[f.ID] = sum
		}
	}
	s.notify("drafting fixes for code production points at", 1, len(work))
	s.draft(runCtx, work, nil)
	s.remember(work)
	return work
}

// findingEvidence is the production summary of the signals routed to a rule
// finding.
func (s *llmStage) findingEvidence(f finding.Finding) string {
	var parts []string
	seen := map[string]bool{}
	for _, e := range f.Evidence {
		if e.SignalID == "" || seen[e.SignalID] {
			continue
		}
		seen[e.SignalID] = true
		r := finding.Finding{CheckID: e.SignalID, Evidence: []finding.Evidence{e}}
		if c := s.checks[e.SignalID]; c != nil {
			r.Risk = firstNonEmpty(c.Prevents, c.Risk)
		}
		parts = append(parts, s.evidenceSummary(r))
		if len(parts) == 2 {
			break
		}
	}
	return strings.Join(parts, "\n")
}

// worthReading says whether the agent should read a suspect, given how many
// it has taken already. The best suspect always; any other only when it is
// nearly as strong, or when production saw an exception raised in it: the
// function that logs or reports an error (an error handler) often outranks
// the function the error came from, and that one must not be left unread.
func worthReading(taken int, sp finding.Suspect) bool {
	if taken == 0 || sp.Score >= minSuspectShare {
		return true
	}
	for _, why := range sp.Why {
		// An exception raised there, or an error logged there (the clue's own
		// wording; a warning is not enough).
		if strings.HasPrefix(why, "raised ") || strings.HasPrefix(why, "logged error ") {
			return true
		}
	}
	return false
}

// suspectTarget finds a suspect's function in the index.
func suspectTarget(idx *indexer.Index, sp finding.Suspect) (target, bool) {
	for i := range idx.Files {
		f := &idx.Files[i]
		if f.Path != sp.File {
			continue
		}
		var best *indexer.Site
		for j := range f.Sites {
			st := &f.Sites[j]
			if st.Kind != indexer.SiteFunction {
				continue
			}
			q, _ := st.Facts["qualname"].(string)
			if sp.Symbol != "" && (st.Symbol == sp.Symbol || q == sp.Symbol) {
				best = st
				break
			}
			if sp.Line >= st.Line && sp.Line <= st.EndLine && (best == nil || st.EndLine-st.Line < best.EndLine-best.Line) {
				best = st
			}
		}
		if best == nil {
			return target{}, false
		}
		t := target{file: f, site: best, facts: factsOf(f, best)}
		t.risk = t.facts.riskScore()
		return t, true
	}
	return target{}, false
}

// evidenceSummary is what production shows, in words, for the model: the
// signal, where it fired, the measured values and the evidence that pointed
// at code. Every value is already redacted at ingest; the prompt redacts the
// text again.
func (s *llmStage) evidenceSummary(r finding.Finding) string {
	var b strings.Builder
	name := r.CheckID
	if c := s.checks[r.CheckID]; c != nil && c.Name != "" {
		name = c.Name + " (" + r.CheckID + ")"
	}
	fmt.Fprintf(&b, "Signal: %s\n", name)
	if r.Risk != "" {
		fmt.Fprintf(&b, "What it means: %s\n", r.Risk)
	}
	if len(r.Evidence) > 0 {
		e := r.Evidence[0]
		fmt.Fprintf(&b, "Where: %s in service %s", e.Subject, e.Service)
		if e.Window != "" {
			fmt.Fprintf(&b, " (%s)", e.Window)
		}
		b.WriteString("\n")
		var keys []string
		for k, v := range e.Stats {
			switch v.(type) {
			case float64, int, int64:
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		if len(keys) > 8 {
			keys = keys[:8]
		}
		for _, k := range keys {
			fmt.Fprintf(&b, "- %s: %v\n", k, e.Stats[k])
		}
	}
	if inv := r.Investigation; inv != nil {
		if len(inv.Errors) > 0 {
			// What was raised, with values removed: "Unrecognized pipeline
			// stage name: <str>" tells the model what kind of mistake to look
			// for in the code it is given.
			b.WriteString("Errors raised in production (values removed):\n")
			for i, e := range inv.Errors {
				if i == 3 {
					break
				}
				fmt.Fprintf(&b, "- %s\n", e)
			}
		}
		if len(inv.Clues) > 0 {
			b.WriteString("Evidence pointing at code:\n")
			for i, c := range inv.Clues {
				if i == 6 {
					break
				}
				fmt.Fprintf(&b, "- %s (%s:%d)\n", c.Detail, c.File, c.Line)
			}
		}
		if inv.Changes != "" {
			fmt.Fprintf(&b, "Changes: %s\n", inv.Changes)
		}
		if len(inv.Errors) > 0 || len(inv.Clues) > 0 {
			// Without this the model reviews a function like any other and
			// lists whatever is weakest in it, often code that cannot run.
			b.WriteString("Priority: first name the code that produces the errors and error logs above (where it throws, logs or fails). " +
				"Report any other weakness only after that, and never in code that cannot run (after a return or throw).\n")
		}
	}
	return b.String()
}
