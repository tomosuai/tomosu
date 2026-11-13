package main

// The optional model fallback for `scan` (CLAUDE.md §6.4b).
//
// When the config turns it on, a model the customer chose is asked for help
// in two situations, and only these:
//
//   - the rules found nothing: the model reviews some functions of the code
//     and may report reliability risks the implemented checks do not detect;
//   - a rule matched but its finding has no drop-in fix: the model drafts a
//     fix for that function.
//
// Many functions go to the model in one request. Functions are packed in order
// into batches of at most llm.max_batch_tokens estimated tokens; when the next
// function would not fit, a new request is started. Findings in the same
// function are sent once, with all their problems listed.
//
// Everything a model returns is a suggestion. It is labeled AI-suggested and
// unverified, a drafted fix is verified like a template fix and shown as a
// patch, and nothing is ever written to the checkout. A model that is off,
// missing, slow or wrong never changes what the rules found: this stage fails
// open, and the scan's exit code does not depend on it.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixes"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/models"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Bounds on what a review sends: tiny functions carry too little to review,
// and very long ones cost too much for one request.
const (
	minReviewLines = 3
	maxReviewLines = 300

	// aiWeight ranks AI-suggested findings below the rules' own, which are
	// weighted 0.4 to 0.9.
	aiWeight = 0.3
)

// llmStage holds what the fallback needs from a scan.
type llmStage struct {
	cfg    *config.Config
	src    *ruleSource
	ev     *rules.Evaluator
	checks map[string]*rules.Check
	idx    *indexer.Index
	root   string // folder the index was built from; empty when scanning an index file
	errw   io.Writer
	now    func() time.Time
}

// apply returns findings with the model's help added. matched is how many
// findings the rules produced before anything was hidden, so a user who
// rejected every finding does not trigger a review of code that did match.
func (s *llmStage) apply(ctx context.Context, matched int, findings []finding.Finding) []finding.Finding {
	// With the fallback off nothing below runs: no client, no key, no request.
	if s.cfg == nil || !s.cfg.LLM.Enabled {
		return findings
	}
	if s.root == "" {
		fmt.Fprintln(s.errw, "warning: the model fallback needs the source files, so it was skipped for a scan of an index file")
		return findings
	}
	if s.now == nil {
		s.now = time.Now
	}
	calls := s.cfg.LLM.MaxCalls // requests still allowed
	if matched == 0 {
		return append(findings, s.review(ctx, &calls)...)
	}
	s.draft(ctx, findings, &calls)
	return findings
}

// notify tells the user what is about to leave the machine: how many
// requests, how many functions in them, and that secrets are hidden. It
// prints counts only, never code.
func (s *llmStage) notify(requests, functions int) {
	fmt.Fprintf(s.errw, "note: model fallback is on (%s). Making %d request(s) with %d function(s) in total (at most about %d tokens each); likely secrets are redacted first.\n",
		s.cfg.ModelsConfig().Describe(), requests, functions, s.cfg.LLM.MaxBatchTokens)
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
	file *indexer.File
	site *indexer.Site
}

func (t target) lines() int { return t.site.EndLine - t.site.Line + 1 }

// reviewTargets picks the functions to review: the longest first (the most
// code per request), ties broken by path and line so the same code always
// gives the same choice.
func reviewTargets(idx *indexer.Index, limit int) []target {
	var all []target
	for i := range idx.Files {
		f := &idx.Files[i]
		for j := range f.Sites {
			t := target{f, &f.Sites[j]}
			if t.site.Kind != indexer.SiteFunction || t.lines() < minReviewLines || t.lines() > maxReviewLines {
				continue
			}
			all = append(all, t)
		}
	}
	sort.SliceStable(all, func(a, b int) bool {
		x, y := all[a], all[b]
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

// reviewItem is one function ready to go in a review request.
type reviewItem struct {
	fn     models.ReviewFunction
	t      target
	region fixes.Region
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
			b, err := os.ReadFile(filepath.Join(s.root, filepath.FromSlash(t.file.Path)))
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
			t: t, region: region, lines: strings.Split(string(src), "\n"),
		})
	}
	return items
}

// review asks the model about functions of the code when the rules found
// nothing. Functions are packed into requests of at most llm.max_batch_tokens
// estimated tokens. It stops at the first failure: a bad key or an
// unreachable provider would fail every request, so asking again only costs
// time.
func (s *llmStage) review(ctx context.Context, calls *int) []finding.Finding {
	cats := reviewCategories(s.src)
	if len(cats) == 0 {
		fmt.Fprintln(s.errw, "warning: the loaded rules have no categories to file a review under, so the model fallback was skipped")
		return nil
	}
	items := s.reviewItems(reviewTargets(s.idx, s.cfg.LLM.MaxFunctions))
	overhead := models.ReviewOverhead(cats)
	batches, tooBig := models.Pack(items, func(it reviewItem) int { return models.ReviewFunctionCost(it.fn) },
		overhead, s.cfg.LLM.MaxBatchTokens)
	batches, leftOut := limitBatches(batches, *calls)
	s.reportSkipped(len(tooBig), leftOut, overhead)
	if len(batches) == 0 {
		return nil
	}
	sent := 0
	for _, b := range batches {
		sent += len(b)
	}
	s.notify(len(batches), sent)
	mc := s.cfg.ModelsConfig()
	var out []finding.Finding
	for _, b := range batches {
		*calls--
		in := models.ReviewBatchInput{Categories: cats}
		byID := map[int]reviewItem{}
		for _, it := range b {
			in.Functions = append(in.Functions, it.fn)
			byID[it.fn.ID] = it
		}
		sugg, err := models.ReviewBatch(ctx, mc, in, nil)
		if err != nil {
			fmt.Fprintf(s.errw, "warning: model fallback stopped: %v (the findings above are unchanged)\n", err)
			break
		}
		for _, g := range sugg {
			it := byID[g.Function]
			out = append(out, s.suggestion(it.t, it.region, it.lines, g.Suggestion))
		}
	}
	return dedupe(out)
}

// suggestion turns one validated model suggestion into a finding.
func (s *llmStage) suggestion(t target, region fixes.Region, lines []string, g models.Suggestion) finding.Finding {
	line := region.StartLine + g.Line - 1
	h := sha256.Sum256([]byte(fmt.Sprintf("%s|ai|%s|%d|%s|%s", s.idx.Repo, t.file.Path, line, g.Category, strings.ToLower(g.Title))))
	fx := &finding.Fix{Kind: finding.FixGuidance, Guidance: g.Recommendation}
	if line-1 < len(lines) {
		fx.Before = lines[line-1]
	}
	return finding.Finding{
		ID: "f-" + hex.EncodeToString(h[:6]), CheckID: finding.AICheckPrefix + g.Category, Title: g.Title,
		Category: g.Category, Origin: finding.OriginPreMerge, Risk: g.Risk,
		Location: finding.Location{Repo: s.idx.Repo, Commit: s.idx.Commit, File: t.file.Path, StartLine: line, EndLine: line, Symbol: t.site.Symbol},
		Fix:      fx, Weight: aiWeight,
		Reasoning: finding.Reasoning{
			WhatMatched:  []string{fmt.Sprintf("a model reviewing %s reported this; no rule matched (AI-suggested)", describeFunc(t))},
			WhyItMatters: g.Risk,
			WhyThisFix:   g.Recommendation,
			Ranking:      fmt.Sprintf("%s · weight %.2f · AI-suggested, unverified", finding.OriginPreMerge.Label(), aiWeight),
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

// draftGroup is the findings in one function. The function is sent once,
// with every problem found in it.
type draftGroup struct {
	plans []*draftPlan
	idxs  []int // each plan's finding, as a position in the findings slice
	fn    models.DraftFunction
}

// draft asks the model for fixes for the findings that have no drop-in fix,
// and attaches verified drafts to those findings in place. Findings in the
// same function are sent together, functions are packed into requests of at
// most llm.max_batch_tokens estimated tokens, and every finding is verified
// on its own. A draft that fails verification, or a function the model did not
// answer for, leaves the finding's written guidance as it was.
func (s *llmStage) draft(ctx context.Context, findings []finding.Finding, calls *int) {
	mc := s.cfg.ModelsConfig()
	groups := map[string]*draftGroup{}
	var order []*draftGroup
	for i := range findings {
		f := &findings[i]
		c := s.checks[f.CheckID]
		if f.AISuggested() || f.Fix.DropIn() || c == nil {
			continue
		}
		p, err := prepareDraft(ctx, draftArgs{
			cfg: mc, ev: s.ev, check: c, category: s.src.category(c.Category), idx: s.idx, root: s.root, fd: f,
		})
		if err != nil {
			fmt.Fprintf(s.errw, "note: no model draft for %s: %s\n", f.ID, message(err))
			continue
		}
		key := fmt.Sprintf("%s|%d|%d", p.path, p.region.StartLine, p.region.EndLine)
		g := groups[key]
		if g == nil {
			g = &draftGroup{}
			groups[key] = g
			order = append(order, g)
		}
		g.plans = append(g.plans, p)
		g.idxs = append(g.idxs, i)
	}
	sort.SliceStable(order, func(a, b int) bool {
		x, y := order[a].plans[0], order[b].plans[0]
		if x.path != y.path {
			return x.path < y.path
		}
		return x.region.StartLine < y.region.StartLine
	})
	for n, g := range order {
		p := g.plans[0]
		g.fn = models.DraftFunction{ID: n + 1, Language: p.file.Language, Imports: p.input.Imports, Function: p.region.Text}
		for _, q := range g.plans {
			g.fn.Problems = append(g.fn.Problems, q.problem())
		}
	}
	overhead := models.DraftOverhead()
	batches, tooBig := models.Pack(order, func(g *draftGroup) int { return models.DraftFunctionCost(g.fn) },
		overhead, s.cfg.LLM.MaxBatchTokens)
	batches, leftOut := limitBatches(batches, *calls)
	s.reportSkipped(len(tooBig), leftOut, overhead)
	if len(batches) == 0 {
		return
	}
	sent := 0
	for _, b := range batches {
		sent += len(b)
	}
	s.notify(len(batches), sent)
	for _, b := range batches {
		*calls--
		in := models.DraftBatchInput{}
		for _, g := range b {
			in.Functions = append(in.Functions, g.fn)
		}
		drafts, err := models.DraftBatch(ctx, mc, in, nil)
		if err != nil {
			fmt.Fprintf(s.errw, "warning: model fallback stopped: %v (the findings are unchanged)\n", err)
			return
		}
		for _, g := range b {
			code, ok := drafts[g.fn.ID]
			if !ok {
				fmt.Fprintf(s.errw, "note: the model returned no usable fix for the function in %s:%d\n", g.plans[0].path, g.plans[0].region.StartLine)
				continue
			}
			newSrc := fixes.Splice(g.plans[0].src, g.plans[0].region, code)
			for k, p := range g.plans {
				f := &findings[g.idxs[k]]
				d, err := p.verifySpliced(ctx, newSrc)
				if err != nil {
					fmt.Fprintf(s.errw, "note: no model draft for %s: %s\n", f.ID, message(err))
					continue
				}
				attachAIDraft(f, d)
			}
		}
	}
}

// attachAIDraft puts a verified model draft on a finding, keeping its
// written guidance and flagging a draft that rewrites existing lines.
func attachAIDraft(f *finding.Finding, d *draftResult) {
	prev := f.Fix
	fx := &finding.Fix{Kind: finding.FixAIDraft, Patch: d.Patch, Safety: d.Safety}
	if prev != nil {
		fx.Guidance, fx.Before, fx.BehaviorNote = prev.Guidance, prev.Before, prev.BehaviorNote
	}
	if !d.AddsOnly {
		fx.BehaviorNote = strings.TrimSpace(fx.BehaviorNote + " The draft rewrites existing lines, not only adds code; review the behavior change.")
	}
	f.Fix = fx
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
