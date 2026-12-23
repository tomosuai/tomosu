// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// Model assist for `scan`. One routing point
// decides what a model the customer chose is asked, case by case:
//
//  1. A rule matched and its template fix exists: the model validates the
//     finding and whether the fix suits the code. The verdict is a note and a
//     ranking change; the finding and its template fix never change. A fix
//     the model judges unsuitable goes on to case 2 for an alternative draft.
//  2. A rule matched with no template fix: the model gives a verdict and a
//     drafted fix in one request. The draft is verified like a template fix;
//     a draft that fails is sent back with the reason, a bounded number of
//     times. If none passes, the written guidance stays.
//  3. Code no rule matched: functions are chosen by risk from index facts, the
//     model must name a category from the loaded rules and exact lines, and
//     each claim is grounded against the index before it is kept. Kept claims
//     are labeled AI-suggested and get a draft like case 2. When the rules
//     found nothing they are shown; next to rule findings they stay in
//     shadow (counted, not shown) unless llm.show_suggested is on.
//
// One budget covers a run: requests (llm.max_calls), functions reviewed
// (llm.max_functions), estimated tokens (llm.max_run_tokens) and time
// (llm.max_run_time). The model works on a copy of the findings; if it fails,
// is slow or runs out of time, the findings are returned exactly as the rules
// produced them. An opening notice says what is sent where, and a closing
// summary line counts what the model did.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/agentbudget"
	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/archmap"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/correlate"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixes"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/internal/safepath"
	"github.com/tomosuai/tomosu/engine/models"
	"github.com/tomosuai/tomosu/engine/report"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Bounds on what a review sends: tiny functions carry too little to review,
// and very long ones cost too much for one request.
const (
	minReviewLines = 3
	maxReviewLines = 300

	// A finding the agent found is weighted like the rules of the category
	// it names (their highest weight), so its severity says how serious
	// the problem is rather than who found it. Until a fix is drafted and
	// checked it sits one step lower (agentUnchecked); it stays under the
	// riskiest rules (agentCap), so Critical still needs production
	// evidence. agentDefault is for a category without weighted rules.
	agentDefault   = 0.6
	agentUnchecked = 0.1
	agentCap       = 0.9
	agentFloor     = 0.3
)

// agentSeverityWeight is the weight for the agent's own severity rating,
// matching how SeverityOf reads weights (0.9 Critical, 0.75+ High).
var agentSeverityWeight = map[string]float64{"critical": 0.9, "high": 0.85, "low": 0.55}

// categoryWeight is the highest weight among the rules of a category, or
// agentDefault when none carries one.
func (s *ruleSource) categoryWeight(id string) float64 {
	w := 0.0
	for _, c := range s.checks {
		if c.Category == id && c.Weight > w {
			w = c.Weight
		}
	}
	if w == 0 {
		return agentDefault
	}
	return w
}

// agentWeight weights a finding the agent found: the agent's own severity
// rating when it gave one, otherwise its category's weight; one step lower
// while no checked fix exists, within agentFloor..agentCap.
func (s *ruleSource) agentWeight(category string, checkedFix bool) float64 {
	return s.agentWeightRated(category, "", checkedFix)
}

func (s *ruleSource) agentWeightRated(category, severity string, checkedFix bool) float64 {
	w, ok := agentSeverityWeight[severity]
	if !ok {
		w = s.categoryWeight(category)
	}
	if !checkedFix {
		w -= agentUnchecked
	}
	// Critical needs the agent's own critical rating and a checked fix (or
	// production evidence, which SeverityOf adds); a category alone stops
	// at High.
	limit := agentCap
	if severity != "critical" {
		limit = 0.85
	}
	return math.Round(math.Max(agentFloor, math.Min(limit, w))*100) / 100
}

// llmStage holds what model assist needs from a scan.
type llmStage struct {
	cfg    *config.Config
	src    *ruleSource
	ev     *rules.Evaluator
	checks map[string]*rules.Check
	idx    *indexer.Index
	root   string // folder the index was built from; empty when scanning an index file
	errw   io.Writer
	now    func() time.Time
	// mem is the local agent memory (nil: none); mode is "scan" or "run".
	mem  *agentmem.Memory
	mode string
	// daily is the data folder's daily budget (nil: no daily cap), and
	// limits its caps as they are now (nil: from cfg), so a change in
	// Settings applies to the running engine at once.
	daily  *agentbudget.Budget
	limits func() agentbudget.Limits
	// arch, set for a branch scan, is the architecture the findings are
	// explained on; claims is what the model said and could back up.
	arch   *archmap.Map
	claims []archmap.Claim
	// dailyOut is set when the daily budget stopped a request.
	dailyOut bool
	// prodEvidence, by finding id, is the redacted production summary sent
	// with a draft request for a rule finding production points at.
	prodEvidence map[string]string

	// Set by apply.
	memIx  *agentmem.Index
	mc     models.Config
	sum    *report.ModelSummary
	calls  int // requests still allowed
	tokens int // estimated tokens still allowed
	// shadow holds AI-suggested findings that were kept but not shown.
	shadow []finding.Finding
	// examples holds, per AI-suggested finding, the code that becomes a
	// proposed rule's examples (kept in local memory only).
	examples map[string]*example
}

type example struct{ language, flagged, fixed string }

// Summary returns what the model did, or nil when it did not run.
func (s *llmStage) Summary() *report.ModelSummary { return s.sum }

// apply returns findings with the model's help added. matched is how many
// findings the rules produced before anything was hidden, so a user who
// rejected every finding does not trigger a visible review of code that did
// match.
func (s *llmStage) apply(ctx context.Context, matched int, findings []finding.Finding) []finding.Finding {
	// With model assist off nothing below runs: no client, no key, no request.
	if s.cfg == nil || !s.cfg.LLM.Enabled {
		return findings
	}
	if s.root == "" {
		fmt.Fprintln(s.errw, "warning: the model fallback needs the source files, so it was skipped for a scan of an index file")
		return findings
	}
	limit := s.begin()

	// The model works on its own copy of the stage and of the findings, so a
	// run that is cut short leaves nothing half-changed.
	runCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	gw := &gatedWriter{w: s.errw}
	w := *s
	w.errw = gw
	w.sum = &report.ModelSummary{Provider: s.sum.Provider, RequestBudget: s.sum.RequestBudget}
	work := append([]finding.Finding(nil), findings...)
	done := make(chan []finding.Finding, 1)
	go func() { done <- w.run(runCtx, matched, work) }()
	keep := func(out []finding.Finding) []finding.Finding {
		s.sum, s.shadow, s.examples, s.claims = w.sum, w.shadow, w.examples, w.claims
		s.remember(out)
		return out
	}
	select {
	case out := <-done:
		return keep(out)
	case <-runCtx.Done():
	}
	// Out of time. Every request honours the context, so the run returns at
	// once with what it had finished; wait a moment for that rather than
	// throwing the work away (and its request count with it).
	select {
	case out := <-done:
		m := w.sum
		m.Stopped = fmt.Sprintf("llm.max_run_time (%s) ran out; kept %d verdict(s), %d fix(es) drafted, %d new pattern(s)",
			limit, m.Confirmed+m.Doubted+m.FixUnsuitable, m.FixesDrafted, m.NewPatterns)
		fmt.Fprintf(s.errw, "warning: model assist took longer than llm.max_run_time (%s); the work finished by then is kept, the rest was skipped\n", limit)
		return keep(out)
	case <-time.After(runGrace):
	}
	gw.close()
	s.sum.Stopped = fmt.Sprintf("llm.max_run_time (%s) ran out", limit)
	fmt.Fprintf(s.errw, "warning: model assist took longer than llm.max_run_time (%s); the findings are shown as the rules found them\n", limit)
	s.remember(nil)
	return findings
}

// runGrace is how long a run that is out of time is given to hand back the
// work it had finished.
const runGrace = 15 * time.Second

// begin sets up a model run: client, budget, memory, and the opening notice
// saying what is sent where. It returns the run's time limit.
func (s *llmStage) begin() time.Duration {
	if s.now == nil {
		s.now = time.Now
	}
	s.mc = s.cfg.ModelsConfig()
	s.sum = &report.ModelSummary{Provider: s.mc.Name(), RequestBudget: s.cfg.LLM.MaxCalls}
	s.calls, s.tokens = s.cfg.LLM.MaxCalls, s.cfg.LLM.MaxRunTokens
	if s.tokens <= 0 {
		s.tokens = s.cfg.LLM.MaxCalls * s.cfg.LLM.MaxBatchTokens
	}
	if s.mem != nil {
		es, err := s.mem.Load()
		if err != nil {
			fmt.Fprintf(s.errw, "warning: agent memory unreadable, carrying on without it: %v\n", err)
		}
		s.memIx = agentmem.NewIndex(es)
	}
	limit := s.cfg.LLM.MaxRunTime
	if limit <= 0 {
		limit = config.DefaultMaxRunTime
	}
	fmt.Fprintf(s.errw, "note: model assist is %s. Code of the functions involved is sent to it after likely secrets are redacted; never other files and never any check's detection logic. Budget: %d request(s), about %d tokens, %s.\n",
		s.mc.Describe(), s.calls, s.tokens, limit)
	if l := s.dailyLimits(); s.daily != nil && (l.Calls > 0 || l.Tokens > 0) {
		if st := s.daily.Status(l); st.Exhausted {
			fmt.Fprintf(s.errw, "note: %s\n", s.dailyNote())
		}
	}
	return limit
}

// remember writes what the model did to local memory. Failures only warn.
func (s *llmStage) remember(fs []finding.Finding) {
	if s.mem == nil {
		return
	}
	now := s.now()
	var es []agentmem.Entry
	add := func(f finding.Finding, shadow bool) {
		if f.Model == nil {
			return
		}
		e := agentmem.Entry{Kind: agentmem.KindFinding, At: now, Mode: s.mode, Repo: f.Location.Repo, FindingID: f.ID, CheckID: f.CheckID,
			Category: f.Category, File: f.Location.File, Line: f.Location.StartLine, Verdict: f.Model.Verdict, Reason: f.Model.Reason, Steps: f.Model.Steps}
		switch {
		case f.Model.AlternativeFix != nil:
			e.FixSource, e.DraftOK = "alternative", true
		case f.Fix != nil && f.Fix.Kind == finding.FixAIDraft:
			e.FixSource, e.DraftOK = finding.FixAIDraft, true
		case f.Model.DraftAttempts > 0:
			e.FixSource = finding.FixAIDraft
		}
		if f.AISuggested() {
			e.Kind, e.Shadow = agentmem.KindSuggestion, shadow
			e.Pattern = agentmem.PatternKey(f.Category, f.Title)
			e.Title, e.Risk = f.Title, f.Risk
			e.Recommendation = f.Reasoning.WhyThisFix
			if f.Fix != nil {
				e.Code = f.Fix.Before
			}
			if ex := s.examples[f.ID]; ex != nil {
				e.Example, e.Fixed, e.Language = ex.flagged, ex.fixed, ex.language
			}
		}
		es = append(es, e)
	}
	for _, f := range fs {
		add(f, false)
	}
	for _, f := range s.shadow {
		add(f, true)
	}
	m := s.sum
	es = append(es, agentmem.Entry{Kind: agentmem.KindRun, At: now, Mode: s.mode, Repo: s.idx.Repo, Run: &agentmem.RunCounts{
		Provider: m.Provider, Confirmed: m.Confirmed, Doubted: m.Doubted, FixUnsuitable: m.FixUnsuitable, FixesDrafted: m.FixesDrafted,
		DraftsFailed: m.DraftsFailed, NewPatterns: m.NewPatterns, Shadow: m.Shadow, Ungrounded: m.Ungrounded, Reused: m.Reused,
		Requests: m.Requests, Tokens: m.TokensEstimate, Stopped: m.Stopped,
	}})
	if err := s.mem.Append(es...); err != nil {
		fmt.Fprintf(s.errw, "warning: could not write agent memory: %v\n", err)
	}
}

// run routes the findings to the three cases.
func (s *llmStage) run(ctx context.Context, matched int, fs []finding.Finding) []finding.Finding {
	l := s.cfg.LLM
	var alt []int
	if config.On(l.Validate) && !s.stopped() {
		alt = s.validate(ctx, fs)
	}
	if config.On(l.Draft) && !s.stopped() {
		s.draft(ctx, fs, alt)
	}
	if config.On(l.Review) && !s.stopped() {
		visible := matched == 0 || config.On(l.ShowSuggested)
		sugg := s.review(ctx, fs, visible)
		if visible {
			fs = append(fs, sugg...)
		} else {
			s.shadow = append(s.shadow, sugg...)
			s.sum.Shadow += len(sugg)
		}
	}
	if l.HideDoubted {
		kept := fs[:0:0]
		for _, f := range fs {
			if f.Model != nil && f.Model.Verdict == finding.VerdictDoubtful {
				s.sum.HiddenDoubted++
				continue
			}
			kept = append(kept, f)
		}
		fs = kept
	}
	if s.arch != nil && len(fs) > 0 && !s.stopped() {
		s.explain(ctx, fs)
	}
	return fs
}

func (s *llmStage) stopped() bool { return s.sum.Stopped != "" }

// stop records why model work ended and says so once.
func (s *llmStage) stop(err error) {
	if s.sum.Stopped == "" {
		s.sum.Stopped = err.Error()
		fmt.Fprintf(s.errw, "warning: model fallback stopped: %v (the findings are unchanged)\n", err)
	}
}

// note returns the finding's model note, creating it.
func (s *llmStage) note(f *finding.Finding) *finding.ModelNote {
	if f.Model == nil {
		f.Model = &finding.ModelNote{Provider: s.mc.Name()}
	} else {
		// Findings are copied by value; give this copy its own note.
		n := *f.Model
		n.Steps = append([]string(nil), n.Steps...)
		f.Model = &n
	}
	return f.Model
}

// gatedWriter passes writes through until it is closed, so a model run cut
// short cannot print after the scan has moved on.
type gatedWriter struct {
	mu     sync.Mutex
	w      io.Writer
	closed bool
}

func (g *gatedWriter) Write(p []byte) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return len(p), nil
	}
	return g.w.Write(p)
}

func (g *gatedWriter) close() {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
}

// notify tells the user what is about to leave the machine for one kind of
// work: how many requests, how many functions in them, and that secrets are
// hidden. It prints counts only, never code.
func (s *llmStage) notify(what string, requests, functions int) {
	fmt.Fprintf(s.errw, "note: model assist, %s. Making %d request(s) with %d function(s) in total (at most about %d tokens each); likely secrets are redacted first.\n",
		what, requests, functions, s.cfg.LLM.MaxBatchTokens)
}

// limitBatches keeps the first n batches and reports how many items were in
// the rest.
func limitBatches[T any](batches [][]T, n int) (kept [][]T, dropped int) {
	if n < 0 {
		n = 0
	}
	if len(batches) <= n {
		return batches, 0
	}
	for _, b := range batches[n:] {
		dropped += len(b)
	}
	return batches[:n], dropped
}

// budgeted keeps the batches the run's budget still allows (requests and
// estimated tokens), takes them from the budget and reports how many items
// were left out.
func budgeted[T any](s *llmStage, batches [][]T, cost func(T) int, overhead int) (kept [][]T, leftOut int, byTokens bool) {
	for i, b := range batches {
		est := overhead
		for _, it := range b {
			est += cost(it)
		}
		if s.calls <= 0 || est > s.tokens {
			byTokens = s.calls > 0
			for _, r := range batches[i:] {
				leftOut += len(r)
			}
			return kept, leftOut, byTokens
		}
		// The daily budget is taken last, so a request the run's own
		// budget refuses never counts against the day.
		if !s.daily.Take(est, s.dailyLimits()) {
			s.dailyOut = true
			for _, r := range batches[i:] {
				leftOut += len(r)
			}
			return kept, leftOut, false
		}
		s.calls--
		s.tokens -= est
		s.sum.Requests++
		s.sum.TokensEstimate += est
		kept = append(kept, b)
	}
	return kept, 0, false
}

// reportSkipped says, once, which functions did not go to the model and why.
func (s *llmStage) reportSkipped(tooBig, leftOut, overhead int) {
	switch {
	case tooBig > 0 && overhead >= s.cfg.LLM.MaxBatchTokens:
		fmt.Fprintf(s.errw, "note: llm.max_batch_tokens (%d) is smaller than the fixed instructions every request carries (about %d), so nothing could be sent; raise it (the default is %d)\n",
			s.cfg.LLM.MaxBatchTokens, overhead, config.DefaultMaxBatchTokens)
	case tooBig > 0:
		fmt.Fprintf(s.errw, "note: %d function(s) are too large for llm.max_batch_tokens (%d, of which the fixed instructions take about %d) and were not sent; raise it to include them\n",
			tooBig, s.cfg.LLM.MaxBatchTokens, overhead)
	}
	if leftOut > 0 {
		fmt.Fprintf(s.errw, "note: llm.max_calls (%d) was reached, so %d function(s) were not sent\n", s.cfg.LLM.MaxCalls, leftOut)
	}
}

// dailyLimits are the daily caps as they are now.
func (s *llmStage) dailyLimits() agentbudget.Limits {
	if s.limits != nil {
		return s.limits()
	}
	if s.cfg == nil {
		return agentbudget.Limits{}
	}
	return agentbudget.Limits{Calls: s.cfg.LLM.DailyCalls(), Tokens: s.cfg.LLM.MaxDailyTokens}
}

// dailyNote says the daily budget is used up, and when it starts again.
func (s *llmStage) dailyNote() string {
	l := s.dailyLimits()
	st := s.daily.Status(l)
	cap := fmt.Sprintf("llm.max_daily_calls (%d)", l.Calls)
	if l.Tokens > 0 && st.Tokens >= l.Tokens {
		cap = fmt.Sprintf("llm.max_daily_tokens (%d)", l.Tokens)
	}
	return fmt.Sprintf("%s is used up for today; model work starts again at %s", cap, st.ResumeAt.Format("15:04"))
}

// pack batches items, applies the budget and reports what was skipped.
func pack[T any](s *llmStage, items []T, cost func(T) int, overhead int) [][]T {
	batches, tooBig := models.Pack(items, cost, overhead, s.cfg.LLM.MaxBatchTokens)
	batches, leftOut, byTokens := budgeted(s, batches, cost, overhead)
	if s.dailyOut && leftOut > 0 {
		fmt.Fprintf(s.errw, "note: %s; %d function(s) were not sent\n", s.dailyNote(), leftOut)
		if s.sum != nil && s.sum.Stopped == "" {
			s.sum.Stopped = s.dailyNote()
		}
		leftOut = 0
	}
	if byTokens {
		fmt.Fprintf(s.errw, "note: llm.max_run_tokens (%d) was reached, so %d function(s) were not sent\n", s.cfg.LLM.MaxRunTokens, leftOut)
		leftOut = 0
	}
	s.reportSkipped(len(tooBig), leftOut, overhead)
	return batches
}

func countItems[T any](batches [][]T) int {
	n := 0
	for _, b := range batches {
		n += len(b)
	}
	return n
}

// --- case 1: validate rule findings that have a template fix ---------------

// planGroup is the rule findings in one function, with what is needed to
// send the function once and check answers per finding.
type planGroup struct {
	plans []*draftPlan
	idxs  []int  // each plan's finding, as a position in the findings slice
	alt   []bool // the draft is an alternative to a template fix
	vfn   models.ValidateFunction
	fn    models.DraftFunction
	done  []bool // the finding has a verified draft, or needs no more work
}

// groupPlans groups findings by enclosing function, in file and line order.
// Findings whose function cannot be located are noted and skipped.
func (s *llmStage) groupPlans(ctx context.Context, fs []finding.Finding, idxs []int, alt map[int]bool) []*planGroup {
	groups := map[string]*planGroup{}
	var order []*planGroup
	for _, i := range idxs {
		f := &fs[i]
		c := s.checks[f.CheckID]
		p, err := prepareDraft(ctx, draftArgs{
			cfg: s.mc, ev: s.ev, check: c, category: s.src.category(c.Category), idx: s.idx, root: s.root, fd: f,
		})
		if err != nil {
			fmt.Fprintf(s.errw, "note: no model draft for %s: %s\n", f.ID, message(err))
			continue
		}
		if ev := s.prodEvidence[f.ID]; ev != "" {
			p.input.Guidance = strings.TrimSpace(p.input.Guidance + "\n\nSeen in production (redacted):\n" + ev)
		}
		key := fmt.Sprintf("%s|%d|%d", p.path, p.region.StartLine, p.region.EndLine)
		g := groups[key]
		if g == nil {
			g = &planGroup{}
			groups[key] = g
			order = append(order, g)
		}
		g.plans = append(g.plans, p)
		g.idxs = append(g.idxs, i)
		g.alt = append(g.alt, alt[i])
		g.done = append(g.done, false)
	}
	sort.SliceStable(order, func(a, b int) bool {
		x, y := order[a].plans[0], order[b].plans[0]
		if x.path != y.path {
			return x.path < y.path
		}
		return x.region.StartLine < y.region.StartLine
	})
	return order
}

// validate asks for a verdict on every rule finding that has a template fix
// (case 1). It returns the findings whose fix the model judged unsuitable,
// for an alternative draft.
func (s *llmStage) validate(ctx context.Context, fs []finding.Finding) []int {
	var idxs, alt []int
	for i := range fs {
		f := &fs[i]
		if f.AISuggested() || !f.Fix.DropIn() || s.checks[f.CheckID] == nil {
			continue
		}
		// A verdict this finding already got is reused, not asked again.
		if e, ok := s.memIx.LastVerdict(f.ID); ok {
			nt := s.note(f)
			nt.Verdict, nt.Reason = e.Verdict, e.Reason
			nt.Steps = append(nt.Steps, fmt.Sprintf("validate: verdict %s reused from local memory (%s); no request made", e.Verdict, e.At.Format("2006-01-02")))
			s.sum.Reused++
			switch e.Verdict {
			case finding.VerdictConfirmed:
				s.sum.Confirmed++
			case finding.VerdictDoubtful:
				s.sum.Doubted++
			case finding.VerdictFixUnsuitable:
				s.sum.FixUnsuitable++
				alt = append(alt, i)
			}
			continue
		}
		idxs = append(idxs, i)
	}
	if len(idxs) == 0 {
		return alt
	}
	groups := s.groupPlans(ctx, fs, idxs, nil)
	for n, g := range groups {
		p := g.plans[0]
		g.vfn = models.ValidateFunction{ID: n + 1, Language: p.file.Language, Imports: p.input.Imports, Function: p.region.Text}
		for k, q := range g.plans {
			f := &fs[g.idxs[k]]
			g.vfn.Problems = append(g.vfn.Problems, models.ValidateProblem{
				Problem: q.problem(), Line: f.Location.StartLine - p.region.StartLine + 1, Patch: f.Fix.Patch,
				History: s.memIx.CheckHistory(f.CheckID, 3),
			})
		}
	}
	cost := func(g *planGroup) int { return models.ValidateFunctionCost(g.vfn) }
	batches := pack(s, groups, cost, models.ValidateOverhead())
	if len(batches) == 0 {
		return alt
	}
	s.notify("checking rule findings and their fixes", len(batches), countItems(batches))
	answers := fetchAll(ctx, s, batches, func(ctx context.Context, b []*planGroup) (map[models.ValidateKey]models.Verdict, error) {
		in := models.ValidateBatchInput{}
		for _, g := range b {
			in.Functions = append(in.Functions, g.vfn)
		}
		return models.ValidateBatch(ctx, s.mc, in, nil)
	})
	for bi, b := range batches {
		verdicts, err := answers[bi].res, answers[bi].err
		if err != nil {
			s.stop(err)
			return alt
		}
		for _, g := range b {
			for k := range g.plans {
				i := g.idxs[k]
				nt := s.note(&fs[i])
				v, ok := verdicts[models.ValidateKey{Function: g.vfn.ID, Problem: k + 1}]
				if !ok {
					nt.Steps = append(nt.Steps, "validate: the model gave no usable verdict; the finding stands as the rule found it")
					continue
				}
				nt.Verdict, nt.Reason = v.Verdict, v.Reason
				switch v.Verdict {
				case models.Confirmed:
					s.sum.Confirmed++
					nt.Steps = append(nt.Steps, "validate: the model confirmed the finding and that the template fix suits the code")
				case models.Doubtful:
					s.sum.Doubted++
					nt.Steps = append(nt.Steps, "validate: the model doubts the finding ("+v.Reason+"); it is ranked lower, not hidden")
				case models.FixUnsuitable:
					s.sum.FixUnsuitable++
					nt.Steps = append(nt.Steps, "validate: the model judged the template fix unsuitable ("+v.Reason+"); an alternative draft was requested, the template fix is unchanged")
					alt = append(alt, i)
				}
			}
		}
	}
	return alt
}

// --- case 2: draft fixes, verify, repair -------------------------------------

// draft asks for fixes for rule findings with no drop-in fix, and for an
// alternative to the template fixes in alt. Findings in the same function are
// sent together; every finding is verified on its own; a draft that fails
// verification is sent back with the reason up to llm.repair_attempts times.
// A finding with no passing draft keeps its written guidance.
func (s *llmStage) draft(ctx context.Context, fs []finding.Finding, alt []int) {
	isAlt := map[int]bool{}
	for _, i := range alt {
		isAlt[i] = true
	}
	var idxs []int
	for i := range fs {
		f := &fs[i]
		if f.AISuggested() || s.checks[f.CheckID] == nil {
			continue
		}
		if !f.Fix.DropIn() || isAlt[i] {
			idxs = append(idxs, i)
		}
	}
	if len(idxs) == 0 {
		return
	}
	groups := s.groupPlans(ctx, fs, idxs, isAlt)
	for _, g := range groups {
		p := g.plans[0]
		g.fn = models.DraftFunction{Language: p.file.Language, Imports: p.input.Imports, Function: p.region.Text}
		for _, q := range g.plans {
			g.fn.Problems = append(g.fn.Problems, q.problem())
		}
	}
	jobs := make([]*draftJob, 0, len(groups))
	for _, g := range groups {
		g := g
		job := &draftJob{fn: g.fn, src: g.plans[0].src, file: g.plans[0].file, region: g.plans[0].region, where: fmt.Sprintf("%s:%d", g.plans[0].path, g.plans[0].region.StartLine)}
		for k, p := range g.plans {
			p, i := p, g.idxs[k]
			job.members = append(job.members, draftMember{
				idx: i, alt: g.alt[k], verdict: !g.alt[k] && config.On(s.cfg.LLM.Validate),
				verify: func(ctx context.Context, newSrc []byte) (*draftResult, error) { return p.verifySpliced(ctx, newSrc) },
			})
		}
		jobs = append(jobs, job)
	}
	s.runDrafts(ctx, fs, jobs, "drafting fixes")
}

// draftJob is one function to draft a fix for, and the findings in it.
type draftJob struct {
	fn      models.DraftFunction
	src     []byte
	file    *indexer.File // for narrowing a function too large to send whole
	region  fixes.Region
	where   string // file:line, for notes
	members []draftMember
}

type draftMember struct {
	idx     int
	alt     bool // attach as an alternative to the template fix
	verdict bool // ask for a verdict too (case 2 rule findings)
	verify  func(ctx context.Context, newSrc []byte) (*draftResult, error)
	done    bool
}

// runDrafts sends jobs, verifies each answer per finding and repairs failed
// drafts within the budget.
func (s *llmStage) runDrafts(ctx context.Context, fs []finding.Finding, jobs []*draftJob, what string) {
	pending := s.narrowJobs(fs, jobs)
	for attempt := 0; attempt <= s.cfg.LLM.RepairAttempts && len(pending) > 0 && !s.stopped(); attempt++ {
		for n, j := range pending {
			j.fn.ID = n + 1
		}
		label := what
		if attempt > 0 {
			label = fmt.Sprintf("repairing %d draft(s) that failed verification (attempt %d of %d)", len(pending), attempt, s.cfg.LLM.RepairAttempts)
			s.sum.Repairs += len(pending)
		}
		cost := func(j *draftJob) int { return models.DraftFunctionCost(j.fn) }
		batches := pack(s, pending, cost, models.DraftOverhead())
		if len(batches) == 0 {
			break
		}
		s.notify(label, len(batches), countItems(batches))
		var next []*draftJob
		type draftAnswer struct {
			drafts   map[int]string
			verdicts map[models.ValidateKey]models.Verdict
		}
		answers := fetchAll(ctx, s, batches, func(ctx context.Context, b []*draftJob) (draftAnswer, error) {
			in := models.DraftBatchInput{}
			withVerdicts := false
			for _, j := range b {
				in.Functions = append(in.Functions, j.fn)
				for _, m := range j.members {
					withVerdicts = withVerdicts || (attempt == 0 && m.verdict)
				}
			}
			var a draftAnswer
			var err error
			if withVerdicts {
				a.drafts, a.verdicts, err = models.DraftBatchVerdicts(ctx, s.mc, in, nil)
			} else {
				a.drafts, err = models.DraftBatch(ctx, s.mc, in, nil)
			}
			return a, err
		})
		for bi, b := range batches {
			drafts, verdicts, err := answers[bi].res.drafts, answers[bi].res.verdicts, answers[bi].err
			if err != nil {
				s.stop(err)
				return
			}
			for _, j := range b {
				s.recordVerdicts(fs, j, verdicts)
				code, ok := drafts[j.fn.ID]
				if !ok {
					fmt.Fprintf(s.errw, "note: the model returned no usable fix for the function in %s\n", j.where)
					for _, m := range j.members {
						if !m.done {
							nt := s.note(&fs[m.idx])
							nt.Steps = append(nt.Steps, fmt.Sprintf("draft attempt %d: the model returned no usable fix; the written guidance stands", attempt+1))
							s.sum.DraftsFailed++
						}
					}
					continue
				}
				newSrc := fixes.Splice(j.src, j.region, code)
				var failed []string
				for k := range j.members {
					m := &j.members[k]
					if m.done {
						continue
					}
					f := &fs[m.idx]
					nt := s.note(f)
					nt.DraftAttempts++
					d, err := m.verify(ctx, newSrc)
					if err != nil {
						reason := strings.TrimSuffix(strings.TrimPrefix(message(err), "the draft was rejected: "), " (nothing was changed)")
						nt.Steps = append(nt.Steps, fmt.Sprintf("draft attempt %d: rejected by verification: %s", attempt+1, reason))
						failed = append(failed, reason)
						if attempt == s.cfg.LLM.RepairAttempts {
							fmt.Fprintf(s.errw, "note: no model draft for %s: %s\n", f.ID, message(err))
							s.sum.DraftsFailed++
						}
						continue
					}
					m.done = true
					if ex := s.examples[f.ID]; ex != nil {
						ex.fixed = joinExample(j.fn.Imports, strings.TrimRight(code, "\n"))
					}
					nt.Steps = append(nt.Steps, fmt.Sprintf("draft attempt %d: verified (%s)", attempt+1, strings.Join(d.Safety, "; ")))
					s.sum.FixesDrafted++
					if m.alt {
						nt.AlternativeFix = aiDraftFix(nil, d)
					} else {
						attachAIDraft(f, d)
					}
				}
				if len(failed) > 0 && attempt < s.cfg.LLM.RepairAttempts {
					j.fn.Previous, j.fn.Feedback = code, strings.Join(uniq(failed), "; ")
					next = append(next, j)
				}
			}
		}
		pending = next
	}
}

// narrowJobs makes every job small enough to send, so a large function never
// costs its findings a code fix and nobody has to raise llm.max_batch_tokens.
// A job that fits is kept as it is. A larger one sends only the part of the
// function around its findings (an inner callback, a test's `it` block, or a
// balanced window of lines), with room left for a repair round; when its
// findings are too far apart for one part, each finding gets its own job. A
// finding that still cannot be sent says so in its steps.
func (s *llmStage) narrowJobs(fs []finding.Finding, jobs []*draftJob) []*draftJob {
	overhead, budget := models.DraftOverhead(), s.cfg.LLM.MaxBatchTokens
	// fits leaves room for the repair prompt, which repeats the earlier draft.
	fits := func(j *draftJob, text string) bool {
		fn := j.fn
		fn.Function, fn.Previous = text, text
		if j.fn.Excerpt == "" {
			fn.Excerpt = "lines 00000-00000 of a larger function"
		}
		return overhead+models.DraftFunctionCost(fn)+draftFeedbackRoom <= budget
	}
	span := func(ms []draftMember) (lo, hi int) {
		for k, m := range ms {
			l := fs[m.idx].Location
			a, b := l.StartLine, max(l.EndLine, l.StartLine)
			if k == 0 || a < lo {
				lo = a
			}
			if b > hi {
				hi = b
			}
		}
		return lo, hi
	}
	// narrow sends only the part of j around members ms; probs are their
	// problems, in the same order (a problem's number is its member's).
	narrow := func(j *draftJob, ms []draftMember, probs []models.Problem) (*draftJob, bool) {
		lo, hi := span(ms)
		r, ok := fixes.NarrowRegion(j.file, j.src, j.region, lo, hi, func(r fixes.Region) bool { return fits(j, r.Text) })
		if !ok {
			return nil, false
		}
		n := *j
		n.members = ms
		n.fn.Problems = probs
		n.region = r
		n.fn.Function = r.Text
		n.fn.Excerpt = fmt.Sprintf("lines %d-%d of a larger function (lines %d-%d)", r.StartLine, r.EndLine, j.region.StartLine, j.region.EndLine)
		n.where = fmt.Sprintf("%s:%d", strings.SplitN(j.where, ":", 2)[0], r.StartLine)
		for _, m := range ms {
			nt := s.note(&fs[m.idx])
			nt.Steps = append(nt.Steps, fmt.Sprintf(
				"draft: the enclosing function (lines %d-%d) is too large to send whole, so only lines %d-%d around the finding were sent",
				j.region.StartLine, j.region.EndLine, r.StartLine, r.EndLine))
		}
		return &n, true
	}
	var out []*draftJob
	for _, j := range jobs {
		if j.file == nil || overhead+models.DraftFunctionCost(j.fn) <= budget {
			out = append(out, j)
			continue
		}
		if n, ok := narrow(j, j.members, j.fn.Problems); ok {
			out = append(out, n)
			continue
		}
		for k, m := range j.members {
			if len(j.members) > 1 && k < len(j.fn.Problems) {
				if n, ok := narrow(j, []draftMember{m}, []models.Problem{j.fn.Problems[k]}); ok {
					out = append(out, n)
					continue
				}
			}
			s.sum.DraftsFailed++
			nt := s.note(&fs[m.idx])
			nt.Steps = append(nt.Steps, fmt.Sprintf(
				"no code fix drafted: the enclosing function (lines %d-%d) is too large to send, and no self-contained part around the finding is small enough; the written guidance stands",
				j.region.StartLine, j.region.EndLine))
		}
	}
	return out
}

// draftFeedbackRoom is room kept in a narrowed request for the verification
// message a repair round adds.
const draftFeedbackRoom = 200

// recordVerdicts stores the verdicts a draft answer carried (case 2).
func (s *llmStage) recordVerdicts(fs []finding.Finding, j *draftJob, verdicts map[models.ValidateKey]models.Verdict) {
	for k, m := range j.members {
		if !m.verdict {
			continue
		}
		v, ok := verdicts[models.ValidateKey{Function: j.fn.ID, Problem: k + 1}]
		if !ok {
			continue
		}
		nt := s.note(&fs[m.idx])
		if nt.Verdict != "" {
			continue
		}
		nt.Verdict, nt.Reason = v.Verdict, v.Reason
		switch v.Verdict {
		case models.Confirmed:
			s.sum.Confirmed++
			nt.Steps = append(nt.Steps, "validate: the model confirmed the finding")
		default:
			nt.Verdict = finding.VerdictDoubtful
			s.sum.Doubted++
			nt.Steps = append(nt.Steps, "validate: the model doubts the finding ("+v.Reason+"); it is ranked lower, not hidden")
		}
	}
}

func uniq(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// aiDraftFix builds the fix for a verified model draft, keeping the written
// guidance of prev and flagging a draft that rewrites existing lines.
func aiDraftFix(prev *finding.Fix, d *draftResult) *finding.Fix {
	fx := &finding.Fix{Kind: finding.FixAIDraft, Patch: d.Patch, Safety: d.Safety}
	if prev != nil {
		fx.Guidance, fx.Before, fx.BehaviorNote = prev.Guidance, prev.Before, prev.BehaviorNote
	}
	if !d.AddsOnly {
		fx.BehaviorNote = strings.TrimSpace(fx.BehaviorNote + " The draft rewrites existing lines, not only adds code; review the behavior change.")
	}
	return fx
}

// attachAIDraft puts a verified model draft on a finding, keeping its
// written guidance and flagging a draft that rewrites existing lines.
func attachAIDraft(f *finding.Finding, d *draftResult) { f.Fix = aiDraftFix(f.Fix, d) }

// --- case 3: review code no rule matched ------------------------------------

// reviewCategories lists the categories a review may use: those of the
// loaded rules that have at least one pre-merge check and are not agentic.
func reviewCategories(src *ruleSource) []models.Category {
	has := map[string]bool{}
	for _, c := range src.checks {
		if c.Kind == rules.KindPreMerge {
			has[c.Category] = true
		}
	}
	var out []models.Category
	for _, c := range src.categories {
		if has[c.ID] && !c.Agentic {
			out = append(out, models.Category{ID: c.ID, Name: c.Name, Prevents: c.Prevents})
		}
	}
	return out
}

// target is one function to review.
type target struct {
	file  *indexer.File
	site  *indexer.Site
	risk  int
	facts funcFacts
}

func (t target) lines() int { return t.site.EndLine - t.site.Line + 1 }

// funcFacts summarises the index facts inside one function, for choosing
// functions by risk and for grounding what a model says about them.
type funcFacts struct {
	deps     map[string]string // dependency kind -> an example callee
	calls    int
	excepts  int
	loops    int
	sql      bool
	agentic  bool
	parallel bool
}

func factsOf(f *indexer.File, fn *indexer.Site) funcFacts {
	ff := funcFacts{deps: map[string]string{}}
	for i := range f.Sites {
		st := &f.Sites[i]
		if st == fn || st.Line < fn.Line || st.Line > fn.EndLine {
			continue
		}
		switch st.Kind {
		case indexer.SiteCall:
			ff.calls++
			callee := fmt.Sprint(st.Facts["callee"])
			if k := correlate.CalleeKind(callee); k != "" {
				if _, seen := ff.deps[k]; !seen {
					ff.deps[k] = callee
				}
			}
		case indexer.SiteExcept:
			ff.excepts++
		case indexer.SiteLoop:
			ff.loops++
		case indexer.SiteSQL:
			ff.sql = true
		case indexer.SiteModelCall, indexer.SiteToolDef:
			ff.agentic = true
		case indexer.SiteSpawn, indexer.SiteSharedWrite:
			ff.parallel = true
		}
	}
	return ff
}

// riskScore ranks a function by what can fail in production: outbound
// dependencies first, then error handling, loops and concurrency.
func (ff funcFacts) riskScore() int {
	n := 3*len(ff.deps) + 2*ff.excepts + ff.loops + ff.calls/5
	if ff.sql {
		n += 2
	}
	if ff.agentic {
		n += 3
	}
	if ff.parallel {
		n += 2
	}
	return n
}

// reviewTargets picks the functions to review: the riskiest first by index
// facts, then the longest (the most code per request), ties broken by path
// and line so the same code always gives the same choice. Functions holding
// a finding in skip are left out: the rules already looked there.
func reviewTargets(idx *indexer.Index, limit int, skip map[string][]int) []target {
	var all []target
	for i := range idx.Files {
		f := &idx.Files[i]
		for j := range f.Sites {
			t := target{file: f, site: &f.Sites[j]}
			if t.site.Kind != indexer.SiteFunction || t.lines() < minReviewLines || t.lines() > maxReviewLines {
				continue
			}
			if covers(t, skip[f.Path]) {
				continue
			}
			t.facts = factsOf(f, t.site)
			t.risk = t.facts.riskScore()
			all = append(all, t)
		}
	}
	sort.SliceStable(all, func(a, b int) bool {
		x, y := all[a], all[b]
		if x.risk != y.risk {
			return x.risk > y.risk
		}
		if x.lines() != y.lines() {
			return x.lines() > y.lines()
		}
		if x.file.Path != y.file.Path {
			return x.file.Path < y.file.Path
		}
		return x.site.Line < y.site.Line
	})
	if len(all) > limit {
		all = all[:limit]
	}
	return all
}

func covers(t target, lines []int) bool {
	for _, l := range lines {
		if l >= t.site.Line && l <= t.site.EndLine {
			return true
		}
	}
	return false
}

// reviewItem is one function ready to go in a review request.
type reviewItem struct {
	fn     models.ReviewFunction
	t      target
	region fixes.Region
	src    []byte
	lines  []string // the file's lines, to show the flagged one
}

// reviewItems reads the chosen functions' code. A file that cannot be read or
// has changed since it was indexed is skipped with a warning, so the model
// never sees code that differs from what the scan analyzed.
func (s *llmStage) reviewItems(targets []target) []reviewItem {
	var items []reviewItem
	srcs := map[string][]byte{}
	for _, t := range targets {
		src, seen := srcs[t.file.Path]
		if !seen {
			b, err := safepath.ReadFile(s.root, t.file.Path)
			if err == nil && t.file.SHA256 != "" && t.file.SHA256 != indexer.Sum(b) {
				err = fmt.Errorf("%s changed while scanning", t.file.Path)
			}
			if err != nil {
				fmt.Fprintf(s.errw, "warning: model fallback skipped %s: %v\n", t.file.Path, err)
				b = nil
			}
			srcs[t.file.Path] = b
			src = b
		}
		if src == nil {
			continue
		}
		region, ok := fixes.FunctionRegion(t.file, src, t.site)
		if !ok {
			continue
		}
		items = append(items, reviewItem{
			fn: models.ReviewFunction{
				ID: len(items) + 1, Language: t.file.Language, Path: t.file.Path,
				Imports: fixes.ImportLines(src), Function: region.Text,
			},
			t: t, region: region, src: src, lines: strings.Split(string(src), "\n"),
		})
	}
	return items
}

// review asks the model about functions no rule finding is in (case 3).
// Functions are packed into requests of at most llm.max_batch_tokens
// estimated tokens. Every claim is grounded against the index before it is
// kept; kept claims get a draft when llm.draft is on and visible is true.
func (s *llmStage) review(ctx context.Context, fs []finding.Finding, visible bool) []finding.Finding {
	cats := reviewCategories(s.src)
	if len(cats) == 0 {
		fmt.Fprintln(s.errw, "warning: the loaded rules have no categories to file a review under, so the model fallback was skipped")
		return nil
	}
	skip := map[string][]int{}
	for _, f := range fs {
		skip[f.Location.File] = append(skip[f.Location.File], f.Location.StartLine)
	}
	targets := reviewTargets(s.idx, s.cfg.LLM.MaxFunctions, skip)
	items := s.reviewItems(targets)
	overhead := models.ReviewOverhead(cats)
	batches := pack(s, items, func(it reviewItem) int { return models.ReviewFunctionCost(it.fn) }, overhead)
	if len(batches) == 0 {
		return nil
	}
	what := "reviewing functions no rule matched"
	if !visible {
		what += " (results kept in shadow, not shown)"
	}
	s.notify(what, len(batches), countItems(batches))
	var out []finding.Finding
	var origin = map[string]reviewItem{}
	rated := map[string]string{} // the agent's severity rating, by finding id
	answers := fetchAll(ctx, s, batches, func(ctx context.Context, b []reviewItem) ([]models.BatchSuggestion, error) {
		in := models.ReviewBatchInput{Categories: cats}
		for _, it := range b {
			in.Functions = append(in.Functions, it.fn)
		}
		return models.ReviewBatch(ctx, s.mc, in, nil)
	})
	for bi, b := range batches {
		byID := map[int]reviewItem{}
		for _, it := range b {
			byID[it.fn.ID] = it
		}
		sugg, err := answers[bi].res, answers[bi].err
		if err != nil {
			s.stop(err)
			break
		}
		for _, g := range sugg {
			it := byID[g.Function]
			grounds, ok := ground(it, g.Suggestion)
			if !ok {
				s.sum.Ungrounded++
				continue
			}
			f := s.suggestion(it.t, it.region, it.lines, g.Suggestion)
			nt := s.note(&f)
			nt.Grounding = grounds
			nt.Steps = append(nt.Steps,
				fmt.Sprintf("review: chosen among the riskiest functions by index facts (risk score %d)", it.t.risk),
				"review: the model named category "+g.Category+" and lines "+lineRange(f.Location),
				"grounding: "+strings.Join(grounds, "; "))
			if !visible {
				nt.Steps = append(nt.Steps, "kept in shadow: llm.show_suggested is off, so AI-suggested findings next to rule findings are counted but not shown")
			}
			out = append(out, f)
			origin[f.ID] = it
			rated[f.ID] = g.Severity
			s.setExample(f, it)
		}
	}
	out = dedupe(out)
	s.sum.NewPatterns += len(out)
	if visible && config.On(s.cfg.LLM.Draft) && len(out) > 0 && !s.stopped() {
		s.draftSuggestions(ctx, out, origin)
	}
	// A fix that was drafted and passed the checks makes the finding as
	// credible as a rule's: its category's full weight.
	for i := range out {
		if f := &out[i]; f.Fix != nil && f.Fix.Kind == finding.FixAIDraft && len(f.Fix.Safety) > 0 {
			sev := rated[f.ID]
			f.Weight = s.src.agentWeightRated(f.Category, sev, true)
			f.Reasoning.Ranking = agentRanking(f.Origin, f.Weight, f.Category, sev, true)
		}
	}
	return out
}

func lineRange(l finding.Location) string {
	if l.EndLine > l.StartLine {
		return fmt.Sprintf("%d–%d", l.StartLine, l.EndLine)
	}
	return fmt.Sprint(l.StartLine)
}

// categoryNeeds lists the categories whose claims need a dependency in the
// function: a claim about caching in a function that touches no cache is
// contradicted by the index.
var categoryNeeds = map[string][]string{
	"12": {correlate.KindMessaging},
	"13": {correlate.KindDB, "sql"},
	"24": {correlate.KindCache},
}

var lineNumberPrefix = regexp.MustCompile(`(?m)^\s*\d+:\s?`)

func squash(s string) string { return strings.Join(strings.Fields(s), " ") }

// ground checks a model's claim against what the index knows about the
// function. It returns the facts that support the claim, or false when the
// index contradicts it: the quoted code is not on the lines named, or the
// category needs a dependency the function does not use.
func ground(it reviewItem, g models.Suggestion) ([]string, bool) {
	fnLines := strings.Split(strings.TrimRight(models.Redact(it.region.Text), "\n"), "\n")
	if g.Line < 1 || g.EndLine > len(fnLines) || g.EndLine < g.Line {
		return nil, false
	}
	at := strings.Join(fnLines[g.Line-1:g.EndLine], "\n")
	if strings.TrimSpace(at) == "" {
		return nil, false
	}
	start := it.region.StartLine + g.Line - 1
	var out []string
	if q := squash(lineNumberPrefix.ReplaceAllString(g.Quote, "")); q != "" {
		if !strings.Contains(squash(at), q) {
			return nil, false
		}
		out = append(out, fmt.Sprintf("the quoted code is on line(s) %d–%d", start, start+g.EndLine-g.Line))
	} else {
		out = append(out, fmt.Sprintf("line %d holds code", start))
	}
	cat := g.Category
	if need, ok := categoryNeeds[cat]; ok {
		found := ""
		for _, k := range need {
			if k == "sql" && it.t.facts.sql {
				found = "the function holds SQL"
			} else if c, ok := it.t.facts.deps[k]; ok {
				found = fmt.Sprintf("the function calls a %s dependency (%s)", k, c)
			}
		}
		if found == "" {
			return nil, false
		}
		out = append(out, found)
	} else if strings.HasPrefix(strings.ToUpper(cat), "A") && !it.t.facts.agentic {
		return nil, false
	}
	for k, c := range it.t.facts.deps {
		if _, listed := categoryNeeds[cat]; !listed {
			out = append(out, fmt.Sprintf("the function calls a %s dependency (%s)", k, c))
			break
		}
	}
	return out, true
}

// setExample records the flagged function, with its imports and the flagged
// lines marked, for `rules propose`.
func (s *llmStage) setExample(f finding.Finding, it reviewItem) {
	if s.examples == nil {
		s.examples = map[string]*example{}
	}
	lines := strings.Split(strings.TrimRight(it.region.Text, "\n"), "\n")
	for l := f.Location.StartLine; l <= max(f.Location.EndLine, f.Location.StartLine); l++ {
		if i := l - it.region.StartLine; i >= 0 && i < len(lines) && strings.TrimSpace(lines[i]) != "" {
			lines[i] += "  " + commentFor(it.t.file.Language) + " expect-finding"
		}
	}
	s.examples[f.ID] = &example{language: it.t.file.Language, flagged: joinExample(it.fn.Imports, strings.Join(lines, "\n"))}
}

func joinExample(imports, fn string) string {
	if strings.TrimSpace(imports) == "" {
		return fn + "\n"
	}
	return imports + "\n\n\n" + fn + "\n"
}

func commentFor(lang string) string {
	if lang == "python" {
		return "#"
	}
	return "//"
}

// draftSuggestions drafts fixes for AI-suggested findings, verified like any
// draft (there is no rule to re-run, which the safety list says).
func (s *llmStage) draftSuggestions(ctx context.Context, fs []finding.Finding, origin map[string]reviewItem) {
	byFunc := map[string]*draftJob{}
	var jobs []*draftJob
	for i := range fs {
		f := &fs[i]
		it, ok := origin[f.ID]
		if !ok {
			continue
		}
		key := fmt.Sprintf("%s|%d", it.t.file.Path, it.region.StartLine)
		j := byFunc[key]
		if j == nil {
			j = &draftJob{
				fn:  models.DraftFunction{Language: it.t.file.Language, Imports: it.fn.Imports, Function: it.region.Text},
				src: it.src, file: it.t.file, region: it.region, where: fmt.Sprintf("%s:%d", it.t.file.Path, it.region.StartLine),
			}
			byFunc[key] = j
			jobs = append(jobs, j)
		}
		cat := s.src.category(f.Category)
		p := models.Problem{CheckName: f.Title, Risk: f.Risk, Guidance: f.Reasoning.WhyThisFix}
		if cat != nil {
			p.Category, p.CategoryNote = cat.ID+" "+cat.Name, cat.Prevents
		}
		j.fn.Problems = append(j.fn.Problems, p)
		file, site := it.t.file, it.t.site
		j.members = append(j.members, draftMember{idx: i, verify: func(ctx context.Context, newSrc []byte) (*draftResult, error) {
			dc, err := fixes.CheckDraft(ctx, s.ev, nil, file, it.src, newSrc, site)
			if err != nil {
				return nil, codeError{code: exitScanError, msg: "the draft was rejected: " + err.Error() + " (nothing was changed)"}
			}
			path, err := safepath.Join(s.root, file.Path)
			if err != nil {
				return nil, codeError{code: exitScanError, msg: "the draft was rejected: " + err.Error() + " (nothing was changed)"}
			}
			return &draftResult{Patch: fixes.LineDiff(file.Path, it.src, newSrc), Safety: dc.Safety, AddsOnly: dc.AddsOnly,
				Path: path, Source: it.src, NewSource: newSrc}, nil
		}})
	}
	s.runDrafts(ctx, fs, jobs, "drafting fixes for AI-suggested findings")
}

// suggestion turns one validated model suggestion into a finding.
func (s *llmStage) suggestion(t target, region fixes.Region, lines []string, g models.Suggestion) finding.Finding {
	line := region.StartLine + g.Line - 1
	end := line
	if g.EndLine > g.Line {
		end = region.StartLine + g.EndLine - 1
	}
	h := sha256.Sum256([]byte(fmt.Sprintf("%s|ai|%s|%d|%s|%s", s.idx.Repo, t.file.Path, line, g.Category, strings.ToLower(g.Title))))
	fx := &finding.Fix{Kind: finding.FixGuidance, Guidance: g.Recommendation}
	if line-1 < len(lines) {
		fx.Before = strings.Join(lines[line-1:min(end, len(lines))], "\n")
	}
	return finding.Finding{
		ID: "f-" + hex.EncodeToString(h[:6]), CheckID: finding.AICheckPrefix + g.Category, Title: g.Title,
		Category: g.Category, Origin: finding.OriginPreMerge, Risk: g.Risk,
		Location: finding.Location{Repo: s.idx.Repo, Commit: s.idx.Commit, File: t.file.Path, StartLine: line, EndLine: end, Symbol: t.site.Symbol},
		Fix:      fx, Weight: s.src.agentWeightRated(g.Category, g.Severity, false),
		Reasoning: finding.Reasoning{
			WhatMatched:  []string{fmt.Sprintf("a model reviewing %s reported this; no rule matched (AI-suggested)", describeFunc(t))},
			WhyItMatters: g.Risk,
			WhyThisFix:   g.Recommendation,
			Ranking:      agentRanking(finding.OriginPreMerge, s.src.agentWeightRated(g.Category, g.Severity, false), g.Category, g.Severity, false),
		},
		RulesVersion: s.src.version, CreatedAt: s.now(),
	}
}

func describeFunc(t target) string {
	if t.site.Symbol != "" {
		return "function " + t.site.Symbol
	}
	return "a function"
}

// dedupe drops findings that share an id (overlapping functions can report
// the same line twice).
func dedupe(in []finding.Finding) []finding.Finding {
	seen := map[string]bool{}
	var out []finding.Finding
	for _, f := range in {
		if !seen[f.ID] {
			seen[f.ID] = true
			out = append(out, f)
		}
	}
	return out
}

// message is the text to show a user for err, without the "exit N:" prefix a
// codeError adds when it is printed as an error value.
func message(err error) string {
	var ce codeError
	if errors.As(err, &ce) && ce.msg != "" {
		return ce.msg
	}
	return err.Error()
}

// legacyAgentWeight is the fixed weight agent findings were saved with
// before they were weighted by category.
const legacyAgentWeight = 0.3

// reweighAgent gives agent findings saved with the old fixed weight their
// category's weight, as new scans do, so their severity is right without
// scanning again.
func reweighAgent(fs []finding.Finding, live *liveRules) []finding.Finding {
	checks, _ := live.Current()
	src := &ruleSource{checks: checks}
	for i := range fs {
		f := &fs[i]
		if !f.AISuggested() || f.Weight != legacyAgentWeight {
			continue
		}
		checked := f.Fix != nil && f.Fix.Kind == finding.FixAIDraft && len(f.Fix.Safety) > 0
		f.Weight = src.agentWeight(f.Category, checked)
		f.Reasoning.Ranking = agentRanking(f.Origin, f.Weight, f.Category, "", checked)
	}
	return fs
}

// agentRanking explains an agent finding's weight on its Why page.
func agentRanking(o finding.Origin, w float64, category, severity string, checked bool) string {
	basis := "category " + category
	if severity != "" {
		basis = "rated " + severity + " by the agent"
	}
	fix := "no checked fix yet"
	if checked {
		fix = "fix drafted and checked"
	}
	return fmt.Sprintf("%s · weight %.2f (%s) · found by the agent, %s", o.Label(), w, basis, fix)
}

// fetched is one request's answer, in the order the request was made.
type fetched[R any] struct {
	res R
	err error
}

// fetchAll sends one request per batch with at most llm.concurrency in flight
// and returns the answers in batch order. Only the requests run in parallel:
// the caller reads the answers one by one, so verification, notes and counts
// are exactly what a sequential run would produce. Once ctx is done the rest
// fail at once with its error.
func fetchAll[B, R any](ctx context.Context, s *llmStage, batches []B, call func(context.Context, B) (R, error)) []fetched[R] {
	out := make([]fetched[R], len(batches))
	// The first failure stops requests that have not been sent yet: a
	// provider that is down is not asked again for every remaining batch.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	workers := s.cfg.LLM.Concurrency
	if workers < 1 {
		workers = 1
	}
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i, b := range batches {
		i, b := i, b
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			out[i].err = ctx.Err()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if ctx.Err() != nil {
				out[i].err = ctx.Err()
				return
			}
			out[i].res, out[i].err = call(ctx, b)
			if out[i].err != nil {
				cancel()
			}
		}()
	}
	wg.Wait()
	return out
}
