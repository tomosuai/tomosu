// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package premerge runs pre-merge checks against indexed code and produces
// findings labeled "Pre-merge review".
package premerge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/correlate"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixes"
	"github.com/tomosuai/tomosu/engine/fixspec"
	"github.com/tomosuai/tomosu/engine/indexer"
	_ "github.com/tomosuai/tomosu/engine/indexer/golang"     // registers the Go indexer
	_ "github.com/tomosuai/tomosu/engine/indexer/javascript" // registers the JavaScript and TypeScript indexers
	_ "github.com/tomosuai/tomosu/engine/indexer/python"     // registers the Python indexer
	_ "github.com/tomosuai/tomosu/engine/indexer/rust"       // registers the Rust indexer
	_ "github.com/tomosuai/tomosu/engine/indexer/sqlfile"    // registers the SQL indexer
	"github.com/tomosuai/tomosu/engine/internal/safepath"
	"github.com/tomosuai/tomosu/engine/manifest"
	"github.com/tomosuai/tomosu/engine/rules"
)

// DefaultExcludes are directory names never scanned.
var DefaultExcludes = []string{".git", ".hg", ".svn", "node_modules", "__pycache__", ".venv", "venv", "env",
	".tox", ".nox", ".mypy_cache", ".pytest_cache", "site-packages", "dist", "build", ".eggs"}

// IndexOptions configure IndexRepo.
type IndexOptions struct {
	Repo, Commit string
	// Files restricts indexing to these slash-separated paths (relative to root).
	Files    []string
	Excludes []string
	Workers  int
	// SkipTests leaves test files out of the index entirely (they are not
	// reported by default, so there is no point parsing them).
	SkipTests bool
}

// IndexRepo indexes every supported file under root.
func IndexRepo(ctx context.Context, root string, o IndexOptions) (*indexer.Index, error) {
	files := o.Files
	if files == nil {
		var err error
		if files, err = listFiles(root, append(DefaultExcludes, o.Excludes...)); err != nil {
			return nil, err
		}
	}
	type job struct{ rel, lang string }
	var jobs []job
	idx := &indexer.Index{SchemaVersion: indexer.SchemaVersion, Repo: o.Repo, Commit: o.Commit}
	for _, rel := range files {
		lang, ok := langFor(path.Ext(rel))
		if !ok || (o.SkipTests && indexer.IsTestPath(rel)) {
			continue
		}
		jobs = append(jobs, job{rel, lang})
	}
	workers := o.Workers
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	if workers > len(jobs) {
		workers = len(jobs)
	}
	results := make([]*indexer.File, len(jobs))
	skips := make([]*indexer.Skip, len(jobs))
	var wg sync.WaitGroup
	next := make(chan int)
	var firstErr error
	var errOnce sync.Once
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ixs := map[string]indexer.Language{}
			defer func() {
				for _, ix := range ixs {
					ix.Close()
				}
			}()
			for i := range next {
				j := jobs[i]
				ix, ok := ixs[j.lang]
				if !ok {
					var err error
					if ix, err = indexer.New(j.lang); err != nil {
						errOnce.Do(func() { firstErr = err })
						continue
					}
					ixs[j.lang] = ix
				}
				src, err := safepath.ReadFile(root, j.rel) // never through a link out of the repository
				if err != nil {
					skips[i] = &indexer.Skip{Path: j.rel, Reason: err.Error()}
					continue
				}
				f, err := ix.Index(j.rel, src)
				if err != nil {
					skips[i] = &indexer.Skip{Path: j.rel, Reason: err.Error()}
					continue
				}
				f.FixMarkers = indexer.FixMarkers(src)
				if tp := indexer.Classify(j.rel, src); tp != "" {
					if f.Facts == nil {
						f.Facts = map[string]any{}
					}
					f.Facts["third_party"] = tp
				}
				results[i] = &f
			}
		}()
	}
	for i := range jobs {
		if ctx.Err() != nil {
			break
		}
		next <- i
	}
	close(next)
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var indexed []string
	for i := range jobs {
		if results[i] != nil {
			idx.Files = append(idx.Files, *results[i])
			indexed = append(indexed, jobs[i].rel)
		}
		if skips[i] != nil {
			idx.Skipped = append(idx.Skipped, *skips[i])
		}
	}
	idx.Projects = manifest.Discover(root, indexed)
	indexer.LinkCalls(idx)
	return idx, nil
}

var (
	extMu    sync.Mutex
	extCache = map[string]struct {
		lang string
		ok   bool
	}{}
)

// langFor caches indexer.ForExtension, which builds a parser to ask.
func langFor(ext string) (string, bool) {
	extMu.Lock()
	defer extMu.Unlock()
	if v, ok := extCache[ext]; ok {
		return v.lang, v.ok
	}
	l, ok := indexer.ForExtension(ext)
	extCache[ext] = struct {
		lang string
		ok   bool
	}{l, ok}
	return l, ok
}

// toolDirs are hidden folders that hold tools, caches and environments,
// never the project's own code. Other hidden folders (.claude, .github and
// the like) can hold real scripts, so they are scanned.
var toolDirs = map[string]bool{
	".git": true, ".hg": true, ".svn": true, ".venv": true, ".env": true, ".tox": true, ".nox": true, ".eggs": true,
	".mypy_cache": true, ".pytest_cache": true, ".ruff_cache": true, ".cache": true, ".idea": true, ".vscode": true,
	".next": true, ".nuxt": true, ".svelte-kit": true, ".turbo": true, ".parcel-cache": true, ".yarn": true, ".pnpm-store": true,
	".npm": true, ".gradle": true, ".terraform": true, ".serverless": true, ".direnv": true, ".ipynb_checkpoints": true,
	".angular": true, ".expo": true, ".docusaurus": true, ".vercel": true, ".netlify": true, ".aws-sam": true,
}

// skipHidden says a hidden folder is a tool's, not the project's code.
func skipHidden(name string) bool {
	return strings.HasPrefix(name, ".") && (toolDirs[name] || strings.HasSuffix(name, "_cache") || strings.HasPrefix(name, ".venv"))
}

func listFiles(root string, excludes []string) ([]string, error) {
	ex := map[string]bool{}
	for _, e := range excludes {
		ex[e] = true
	}
	var out []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && (ex[d.Name()] || skipHidden(d.Name())) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	sort.Strings(out)
	return out, err
}

// Options configure Evaluate.
type Options struct {
	// Budget bounds the whole scan's rule evaluation when the context has
	// no deadline of its own (review R4); 0 means DefaultBudget. Each single
	// evaluation is bounded too (rules.Limits.Timeout).
	Budget time.Duration
	// IncludeTests also reports findings in test files.
	IncludeTests bool
	// ExcludeThirdParty leaves vendored and generated files out. By
	// default their findings are reported, labeled third-party.
	ExcludeThirdParty bool
	// Changed, if set, keeps only findings on changed lines (diff mode).
	Changed Changes
	// RulesVersion is recorded on every finding.
	RulesVersion string
	// SourceRoot, if set, is used to read the flagged lines and to write
	// drop-in fixes. Without source, findings carry written guidance only.
	SourceRoot string
	// NoFixes skips drop-in fix generation.
	NoFixes bool
	Now     func() time.Time
}

// Result of an evaluation.
type Result struct {
	Findings []finding.Finding `json:"findings"`
	Stats    Stats             `json:"stats"`
}

// Stats summarize a run.
type Stats struct {
	Files         int            `json:"files"`
	Sites         int            `json:"sites"`
	ChecksRun     int            `json:"checks_run"`
	ShadowMatches map[string]int `json:"shadow_matches,omitempty"`
	CheckErrors   map[string]int `json:"check_errors,omitempty"`
	SkippedFiles  int            `json:"skipped_files"`
	TestFiles     int            `json:"test_files_skipped,omitempty"`
	ThirdParty    int            `json:"third_party_files_skipped,omitempty"`
}

// Applicable returns the pre-merge checks that are implemented and either
// reported (active, trusted) or shadowed. Candidates without detection logic
// are never run.
func Applicable(checks []*rules.Check) (report, shadow []*rules.Check) {
	for _, c := range checks {
		if c.Kind != rules.KindPreMerge || !c.Implemented() {
			continue
		}
		switch c.Status {
		case rules.StatusActive, rules.StatusTrusted:
			report = append(report, c)
		case rules.StatusShadow:
			shadow = append(shadow, c)
		}
	}
	return report, shadow
}

// Evaluate runs checks over an index.
// DefaultBudget is how long one scan's rule evaluation may take in all.
const DefaultBudget = time.Hour

func Evaluate(ctx context.Context, ev *rules.Evaluator, checks []*rules.Check, idx *indexer.Index, o Options) (*Result, error) {
	if _, has := ctx.Deadline(); !has {
		budget := o.Budget
		if budget <= 0 {
			budget = DefaultBudget
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	report, shadow := Applicable(checks)
	res := &Result{Findings: []finding.Finding{}, Stats: Stats{ShadowMatches: map[string]int{}, CheckErrors: map[string]int{}, SkippedFiles: len(idx.Skipped)}}
	res.Stats.ChecksRun = len(report)
	now := o.Now().UTC()
	// Files are checked in parallel; each file's results are kept in its own
	// slot and merged in file order, so the output does not depend on timing.
	type fileResult struct {
		findings             []finding.Finding
		shadow, errs         map[string]int
		counted, test, third bool
		sites                int
	}
	out := make([]fileResult, len(idx.Files))
	workers := runtime.GOMAXPROCS(0)
	if workers > len(idx.Files) {
		workers = len(idx.Files)
	}
	next := make(chan int)
	var wg sync.WaitGroup
	var evalErr error
	var errOnce sync.Once
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for fi := range next {
				r := &out[fi]
				// Checks see the file's own facts plus its project's (versions).
				f := idx.WithCodeFacts(&idx.Files[fi])
				if is, _ := f.Facts["is_test"].(bool); is && !o.IncludeTests {
					r.test = true
					continue
				}
				if tp, _ := f.Facts["third_party"].(string); tp != "" && o.ExcludeThirdParty {
					r.third = true
					continue
				}
				if o.Changed != nil && !o.Changed.HasFile(f.Path) {
					continue
				}
				r.counted, r.sites = true, len(f.Sites)
				r.shadow, r.errs = map[string]int{}, map[string]int{}
				if err := evalFile(ctx, ev, f, idx, o, now, report, shadow, r.shadow, r.errs, &r.findings); err != nil {
					errOnce.Do(func() { evalErr = err })
				}
			}
		}()
	}
	for fi := range idx.Files {
		if ctx.Err() != nil {
			break
		}
		next <- fi
	}
	close(next)
	wg.Wait()
	if evalErr != nil {
		return nil, evalErr
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		// Never report part of a scan as if it were all of it.
		return nil, fmt.Errorf("the scan's rule evaluation took longer than its time budget, so no result is given (rules too costly for this repository?)")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, r := range out {
		switch {
		case r.test:
			res.Stats.TestFiles++
		case r.third:
			res.Stats.ThirdParty++
		case r.counted:
			res.Stats.Files++
			res.Stats.Sites += r.sites
			res.Findings = append(res.Findings, r.findings...)
			for id, n := range r.shadow {
				res.Stats.ShadowMatches[id] += n
			}
			for id, n := range r.errs {
				res.Stats.CheckErrors[id] += n
			}
		}
	}
	if len(res.Stats.ShadowMatches) == 0 {
		res.Stats.ShadowMatches = nil
	}
	if len(res.Stats.CheckErrors) == 0 {
		res.Stats.CheckErrors = nil
	}
	Sort(res.Findings)
	return res, nil
}

// evalFile runs the report and shadow checks over one file's sites.
func evalFile(ctx context.Context, ev *rules.Evaluator, f *indexer.File, idx *indexer.Index, o Options, now time.Time,
	report, shadow []*rules.Check, shadowMatches, checkErrors map[string]int, findings *[]finding.Finding) error {
	var lines []string
	var src []byte
	occ := map[string]int{}
	for _, group := range []struct {
		checks []*rules.Check
		shadow bool
	}{{report, false}, {shadow, true}} {
		for _, c := range group.checks {
			if !applies(c, f) {
				continue
			}
			// One time budget per check per file.
			cctx, cancel := context.WithTimeout(ctx, rules.DefaultLimits.Timeout*time.Duration(1+len(f.Sites)/50))
			for si := range f.Sites {
				s := &f.Sites[si]
				if c.Detect.Target != "" && c.Detect.Target != s.Kind {
					continue
				}
				if err := ctx.Err(); err != nil {
					cancel()
					return err
				}
				m, err := ev.Eval(cctx, c, rules.Facts{Site: s.Facts, Code: f.Facts})
				if err != nil {
					if !errors.Is(err, rules.ErrNotImplemented) {
						checkErrors[c.ID]++
					}
					continue
				}
				if !m.Matched {
					continue
				}
				if group.shadow {
					shadowMatches[c.ID]++
					continue
				}
				if o.Changed != nil && !o.Changed.Touches(f.Path, siteSpan(s)) {
					continue
				}
				if lines == nil && o.SourceRoot != "" {
					if b, err := safepath.ReadFile(o.SourceRoot, f.Path); err == nil {
						src, lines = b, strings.Split(string(b), "\n")
					}
				}
				key := fmt.Sprintf("%s|%s|%s|%s|%s", c.ID, f.Path, s.Symbol, s.Kind, siteKey(s))
				occ[key]++
				fd := build(c, f, s, m, idx, o, now, key, occ[key], lines)
				if !o.NoFixes {
					attachFix(ctx, ev, c, f, src, s, &fd)
				}
				*findings = append(*findings, fd)
			}
			cancel()
		}
	}
	return nil
}

// Applicability says, for each check that runs on this index and says what it
// is about, whether the code contains something the check is about: a file in
// the check's scope with at least one site of the check's target kind that
// passes the check's detect.applies expression. It is true whether the code
// does it right or wrong, which is what separates "a rule with nothing to
// check" from "a rule that passed". Findings are not needed to answer it.
//
// A check without detect.applies is left false: nothing says what it is
// about, so nothing can be said about whether the code has it.
func Applicability(ctx context.Context, ev *rules.Evaluator, checks []*rules.Check, idx *indexer.Index, o Options) map[string]bool {
	if idx == nil || ev == nil {
		return nil
	}
	report, _ := Applicable(checks)
	out := make(map[string]bool, len(report))
	var declared []*rules.Check
	for _, c := range report {
		out[c.ID] = false
		if strings.TrimSpace(c.Detect.Applies) != "" {
			declared = append(declared, c)
		}
	}
	for fi := range idx.Files {
		if ctx.Err() != nil {
			return out
		}
		f := idx.WithCodeFacts(&idx.Files[fi])
		if is, _ := f.Facts["is_test"].(bool); is && !o.IncludeTests {
			continue
		}
		if tp, _ := f.Facts["third_party"].(string); tp != "" && o.ExcludeThirdParty {
			continue
		}
		for _, c := range declared {
			if out[c.ID] || !applies(c, f) {
				continue
			}
			cctx, cancel := context.WithTimeout(ctx, rules.DefaultLimits.Timeout*time.Duration(1+len(f.Sites)/50))
			for si := range f.Sites {
				s := &f.Sites[si]
				if c.Detect.Target != "" && c.Detect.Target != s.Kind {
					continue
				}
				if ok, err := ev.AppliesTo(cctx, c, rules.Facts{Site: s.Facts, Code: f.Facts}); err == nil && ok {
					out[c.ID] = true
					break
				} else if cctx.Err() != nil {
					break
				}
			}
			cancel()
		}
	}
	return out
}

// applies is the scope pre-filter: language and, if the check names
// frameworks, at least one of them imported by the file.
func applies(c *rules.Check, f *indexer.File) bool {
	if len(c.Scope.Languages) > 0 {
		ok := false
		for _, l := range c.Scope.Languages {
			if l == f.Language {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	if len(c.Scope.Frameworks) == 0 {
		return true
	}
	imports, _ := f.Facts["imports"].([]any)
	for _, fw := range c.Scope.Frameworks {
		for _, im := range imports {
			if s, _ := im.(string); s == fw || strings.HasPrefix(s, fw+".") {
				return true
			}
		}
	}
	return false
}

func siteSpan(s *indexer.Site) [2]int {
	if s.Kind == indexer.SiteFunction || s.Kind == indexer.SiteLoop {
		return [2]int{s.Line, s.Line}
	}
	return [2]int{s.Line, s.EndLine}
}

// siteKey identifies a site independent of its line number, so finding IDs
// survive unrelated edits above it.
func siteKey(s *indexer.Site) string {
	for _, k := range []string{"callee", "qualname", "var", "verb"} {
		if v, ok := s.Facts[k].(string); ok && v != "" {
			return v
		}
	}
	if t, ok := s.Facts["types"].([]any); ok {
		return fmt.Sprint(t...)
	}
	if k, ok := s.Facts["kind"].(string); ok {
		return k
	}
	return ""
}

func build(c *rules.Check, f *indexer.File, s *indexer.Site, m rules.Match, idx *indexer.Index, o Options, now time.Time, key string, n int, lines []string) finding.Finding {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d", idx.Repo, key, n)))
	weight := c.Weight
	if weight == 0 {
		weight = 0.5
	}
	what := append([]string{Describe(s)}, m.Evidence...)
	fd := finding.Finding{
		ID: "f-" + hex.EncodeToString(h[:6]), CheckID: c.ID, CheckVersion: c.Version, Category: c.Category,
		Origin: finding.OriginPreMerge, Risk: firstNonEmpty(c.Risk, c.Prevents),
		Location:   finding.Location{Repo: idx.Repo, Commit: idx.Commit, File: f.Path, StartLine: s.Line, EndLine: s.EndLine, Symbol: s.Symbol},
		Weight:     weight,
		ThirdParty: func() string { tp, _ := f.Facts["third_party"].(string); return tp }(),
		Reasoning: finding.Reasoning{
			WhatMatched:  what,
			WhyItMatters: c.Prevents,
			WhyThisFix:   c.Remediation.Summary,
			Ranking:      fmt.Sprintf("%s · weight %.2f", finding.OriginPreMerge.Label(), weight),
		},
		RulesVersion: o.RulesVersion, CreatedAt: now, Dependencies: dependencies(s),
	}
	if c.Remediation.Summary != "" || lines != nil {
		fx := &finding.Fix{Kind: finding.FixGuidance, Guidance: c.Remediation.Summary, BehaviorNote: c.Remediation.BehaviorNote}
		if lines != nil && s.Line-1 < len(lines) {
			end := s.Line
			if s.Kind != indexer.SiteFunction && s.Kind != indexer.SiteLoop && s.EndLine > s.Line {
				end = min(s.EndLine, s.Line+4)
			}
			fx.Before = strings.Join(lines[s.Line-1:min(end, len(lines))], "\n")
		}
		fd.Fix = fx
	}
	return fd
}

// dependencies lists the kinds of dependency the site calls.
func dependencies(s *indexer.Site) []string {
	var callees []any
	switch s.Kind {
	case indexer.SiteCall:
		callees = []any{s.Facts["callee"]}
	case indexer.SiteLoop, indexer.SiteExcept:
		callees, _ = s.Facts["try_calls"].([]any)
	case indexer.SiteIfNone:
		if src, ok := s.Facts["source"].(map[string]any); ok {
			callees = []any{src["callee"]}
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, c := range callees {
		if k := correlate.CalleeKind(fmt.Sprint(c)); k != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// attachFix replaces the guidance with a verified drop-in change when the
// check has a template that fits this code.
func attachFix(ctx context.Context, ev *rules.Evaluator, c *rules.Check, f *indexer.File, src []byte, s *indexer.Site, fd *finding.Finding) {
	if c.Remediation.Fix == nil || fd.Fix == nil {
		return
	}
	switch fd.ThirdParty {
	case indexer.ThirdPartyGenerated:
		fd.Fix.NoDropIn = "this file is generated: change the generator or its input instead, or the next generation run will undo the edit"
		return
	case indexer.ThirdPartyVendored:
		fd.Fix.NoDropIn = "this is vendored third-party code: fix it upstream or update the dependency instead of editing the copy"
		return
	}
	if src == nil {
		fd.Fix.NoDropIn = "the source is not available here, so no drop-in change was written"
		return
	}
	a, err := fixes.Generate(ctx, ev, c, f, src, s)
	if err != nil {
		var na fixspec.NotApplicable
		if errors.As(err, &na) {
			fd.Fix.NoDropIn = na.Reason
		} else {
			fd.Fix.NoDropIn = "no safe drop-in change could be written (" + err.Error() + ")"
		}
		return
	}
	before := fd.Fix.Before
	*fd.Fix = *a.Fix
	if fd.Fix.Before == "" {
		fd.Fix.Before = before
	}
	fd.Reasoning.SafetyChecks = append(append([]string{}, a.Fix.Safety...), fixes.Unverified)
}

// Describe states, in words, the code fact a finding is about. It never
// includes check logic.
func Describe(s *indexer.Site) string {
	str := func(k string) string { v, _ := s.Facts[k].(string); return v }
	switch s.Kind {
	case indexer.SiteCall:
		d := "call to " + str("callee")
		if kw, ok := s.Facts["kwargs"].([]any); ok {
			if len(kw) == 0 {
				d += " with no keyword arguments"
			} else {
				d += fmt.Sprintf(" with keyword arguments %v", kw)
			}
		}
		if ld, _ := s.Facts["loop_depth"].(int64); ld > 0 {
			d += ", inside a loop"
		}
		if a, _ := s.Facts["in_async"].(bool); a {
			d += ", inside an async function"
		}
		return d
	case indexer.SiteExcept:
		t, _ := s.Facts["types"].([]any)
		if len(t) == 0 {
			return "bare except handler"
		}
		return fmt.Sprintf("except handler catching %v", t)
	case indexer.SiteLoop:
		d := str("kind") + " loop"
		if tc, ok := s.Facts["try_calls"].([]any); ok && len(tc) > 0 {
			d += fmt.Sprintf(" retrying %v", uniq(tc))
		}
		return d
	case indexer.SiteFunction:
		return "function " + str("qualname")
	case indexer.SiteIfNone:
		src, _ := s.Facts["source"].(map[string]any)
		cal, _ := src["callee"].(string)
		return fmt.Sprintf("branch taken when %q from %s is missing", str("var"), cal)
	case indexer.SiteSQL:
		return "SQL " + str("verb") + " statement"
	}
	return s.Kind
}

func uniq(l []any) []any {
	seen := map[any]bool{}
	var out []any
	for _, x := range l {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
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

// Sort orders findings: seen-in-production first, then by weight, then by
// location.
func Sort(fs []finding.Finding) {
	sort.SliceStable(fs, func(i, j int) bool {
		a, b := fs[i], fs[j]
		if a.Origin.Rank() != b.Origin.Rank() {
			return a.Origin.Rank() < b.Origin.Rank()
		}
		if wa, wb := a.RankWeight(), b.RankWeight(); wa != wb {
			return wa > wb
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
