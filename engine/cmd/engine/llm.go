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
	budget := s.cfg.LLM.MaxCalls
	if matched == 0 {
		return append(findings, s.review(ctx, &budget)...)
	}
	s.draft(ctx, findings, &budget)
	return findings
}

// notify tells the user, once, what is about to leave the machine.
func (s *llmStage) notify(n int, what string) {
	fmt.Fprintf(s.errw, "note: model fallback is on (%s). Sending %d %s from your code to that provider; likely secrets are redacted first.\n",
		s.cfg.ModelsConfig().Describe(), n, what)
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

// review asks the model about functions of the code when the rules found
// nothing. It stops at the first failure: a bad key or an unreachable
// provider would fail every request, so asking again only costs time.
func (s *llmStage) review(ctx context.Context, budget *int) []finding.Finding {
	cats := reviewCategories(s.src)
	if len(cats) == 0 {
		fmt.Fprintln(s.errw, "warning: the loaded rules have no categories to file a review under, so the model fallback was skipped")
		return nil
	}
	targets := reviewTargets(s.idx, min(s.cfg.LLM.MaxFunctions, *budget))
	if len(targets) == 0 {
		return nil
	}
	s.notify(len(targets), "function(s)")
	mc := s.cfg.ModelsConfig()
	var out []finding.Finding
	srcs := map[string][]byte{}
	for _, t := range targets {
		src, ok := srcs[t.file.Path]
		if !ok {
			b, err := os.ReadFile(filepath.Join(s.root, filepath.FromSlash(t.file.Path)))
			if err == nil && t.file.SHA256 != "" && t.file.SHA256 != indexer.Sum(b) {
				err = fmt.Errorf("%s changed while scanning", t.file.Path)
			}
			if err != nil {
				fmt.Fprintf(s.errw, "warning: model fallback skipped %s: %v\n", t.file.Path, err)
				srcs[t.file.Path] = nil
				continue
			}
			src = b
			srcs[t.file.Path] = b
		}
		if src == nil {
			continue
		}
		region, ok := fixes.FunctionRegion(t.file, src, t.site)
		if !ok {
			continue
		}
		*budget--
		sugg, err := models.Review(ctx, mc, models.ReviewInput{
			Language: t.file.Language, Path: t.file.Path, Imports: fixes.ImportLines(src),
			Function: region.Text, Categories: cats,
		}, nil)
		if err != nil {
			fmt.Fprintf(s.errw, "warning: model fallback stopped: %v (the findings above are unchanged)\n", err)
			break
		}
		lines := strings.Split(string(src), "\n")
		for _, g := range sugg {
			out = append(out, s.suggestion(t, region, lines, g))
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

// draft asks the model for a fix for each finding that has no drop-in fix,
// and attaches verified drafts to those findings in place. A draft that fails
// verification leaves the finding's written guidance as it was.
func (s *llmStage) draft(ctx context.Context, findings []finding.Finding, budget *int) {
	var todo []int
	for i := range findings {
		f := &findings[i]
		if !f.AISuggested() && !f.Fix.DropIn() && s.checks[f.CheckID] != nil {
			todo = append(todo, i)
		}
	}
	if len(todo) > *budget {
		todo = todo[:*budget]
	}
	if len(todo) == 0 {
		return
	}
	s.notify(len(todo), "function(s)")
	mc := s.cfg.ModelsConfig()
	for _, i := range todo {
		f := &findings[i]
		c := s.checks[f.CheckID]
		*budget--
		d, err := draftForFinding(ctx, draftArgs{
			cfg: mc, ev: s.ev, check: c, category: s.src.category(c.Category), idx: s.idx, root: s.root, fd: f,
		}, nil)
		if err != nil {
			if isProviderFailure(err) {
				fmt.Fprintf(s.errw, "warning: model fallback stopped: %s\n", message(err))
				return
			}
			fmt.Fprintf(s.errw, "note: no model draft for %s: %s\n", f.ID, message(err))
			continue
		}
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

// isProviderFailure reports whether err came from the model provider (no
// answer, a refusal, a timeout) rather than from this one finding, in which
// case asking again is pointless.
func isProviderFailure(err error) bool {
	var me modelError
	return errors.As(err, &me)
}
