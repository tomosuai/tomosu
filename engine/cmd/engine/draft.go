// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// fix draft: ask the customer's own model for a fix when
// the check has no safe template. Off unless a provider is configured; the
// draft is verified, labeled AI-drafted and unverified, and only printed or
// written to a patch file: it never touches the checkout.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixes"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/internal/safepath"
	"github.com/tomosuai/tomosu/engine/models"
	"github.com/tomosuai/tomosu/engine/rules"
)

func runFixDraft(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("fix draft", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	rulesFlag := fs.String("rules", "", "rules directory or signed bundle")
	repo := fs.String("repo", "", "repository name to record, so ids match the engine's (default: git origin)")
	provider := fs.String("provider", "", "model provider: openai, anthropic, gemini or openai-compatible (env "+brand.Env("MODELS_PROVIDER")+")")
	model := fs.String("model", "", "model name (env "+brand.Env("MODELS_MODEL")+")")
	baseURL := fs.String("base-url", "", "provider endpoint, e.g. a gateway or self-hosted model in your network (env "+brand.Env("MODELS_BASE_URL")+")")
	timeout := fs.Duration("timeout", 60*time.Second, "how long to wait for the model")
	outFile := fs.String("out", "", "also write the draft as a patch file (apply it yourself with git apply)")
	force := fs.Bool("force", false, "draft even when the finding has a drop-in template fix")
	cf := configFlag(fs)
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 || len(pos) > 2 {
		return usageError{"usage: fix draft [flags] <finding-id> [path]"}
	}
	fileCfg, cfgRoot, err := findingConfig(fs, *cf, len(pos) == 2, false, errw)
	if err != nil {
		return err
	}
	// The model settings come from the config when it turns the fallback on,
	// otherwise from the environment; flags override either.
	cfg := modelSettings(fileCfg)
	if *provider != "" {
		cfg.Provider = *provider
	}
	if *model != "" {
		cfg.Model = *model
	}
	if *baseURL != "" {
		cfg.BaseURL = *baseURL
	}
	cfg.Timeout = *timeout
	if !cfg.Enabled() {
		return codeError{code: exitScanError, msg: fmt.Sprintf("AI-drafted fixes are off, and nothing was sent anywhere. To use your own model, set %s (openai, anthropic, gemini or openai-compatible), %s, and %s or the provider's usual key variable; or pass --provider and --model",
			brand.Env("MODELS_PROVIDER"), brand.Env("MODELS_MODEL"), brand.Env("MODELS_API_KEY"))}
	}
	if err := cfg.Validate(); err != nil {
		return codeError{code: exitScanError, msg: err.Error()}
	}
	id, root := pos[0], firstNonEmpty(cfgRoot, ".")
	if len(pos) == 2 {
		root = pos[1]
	}
	ls, err := scanLocal(root, *repo, *rulesFlag, ef, errw, true)
	if err != nil {
		return err
	}
	fd := ls.find(id)
	if fd == nil {
		return notFound(id, root)
	}
	if fd.Fix.DropIn() && !*force {
		fmt.Fprintf(out, "%s already has a drop-in template fix, which needs no model: run `%s fix accept %s` (or pass --force to draft anyway).\n", id, brand.BinaryName, id)
		return nil
	}
	c := ls.checks()[fd.CheckID]
	if c == nil {
		return fmt.Errorf("check %s is not in the loaded rules", fd.CheckID)
	}
	ev, err := rules.NewEvaluator(rules.DefaultLimits)
	if err != nil {
		return err
	}
	d, err := draftForFinding(context.Background(), draftArgs{
		cfg: cfg, ev: ev, check: c, category: ls.src.category(c.Category), idx: ls.idx, root: ls.root, fd: fd,
	}, func() {
		fmt.Fprintf(errw, "asking %s for a draft (only the function and the file's imports are sent, with likely secrets redacted)...\n", cfg.Describe())
	})
	if err != nil {
		return err
	}
	printDraft(out, id, c.Name, cfg, d, "Nothing has been applied.")
	if *outFile != "" {
		if err := os.WriteFile(*outFile, []byte(d.Patch), 0o600); err != nil {
			return err
		}
		fmt.Fprintf(out, "\nwritten to %s; review it, then apply with: git apply %s\n", *outFile, *outFile)
	}
	return nil
}

// modelSettings returns the model to use: the config's when it turns the
// fallback on, otherwise the environment's (off when neither names a
// provider). Flags override either, where a command has them.
func modelSettings(cfg *config.Config) models.Config {
	if cfg != nil && cfg.LLM.Enabled {
		return cfg.ModelsConfig()
	}
	return models.FromEnv()
}

// printDraft shows a verified draft: what it is, what was checked, the patch.
func printDraft(out io.Writer, id, check string, mc models.Config, d *draftResult, status string) {
	fmt.Fprintf(out, "AI-drafted fix for %s (%s), by %s %s\n", id, check, mc.Provider, mc.Model)
	fmt.Fprintf(out, "Unverified until your build and tests pass. %s\n", status)
	if !d.AddsOnly {
		fmt.Fprintln(out, "Proposal: this draft rewrites existing lines, not only adds code. Review the behavior change before using it.")
	}
	fmt.Fprintln(out, "Checked:")
	for _, s := range d.Safety {
		fmt.Fprintf(out, "  - %s\n", s)
	}
	fmt.Fprintln(out)
	fmt.Fprint(out, d.Patch)
}

// draftArgs is what a draft needs besides the model settings.
type draftArgs struct {
	cfg      models.Config
	ev       *rules.Evaluator
	check    *rules.Check
	category *rules.Category // the check's category; may be nil
	idx      *indexer.Index
	root     string // the folder the index was built from
	fd       *finding.Finding
}

// modelError marks a failed request to the model provider, as opposed to a
// draft that came back and was rejected. It is still a codeError for main.
type modelError struct{ codeError }

func (m modelError) Unwrap() error { return m.codeError }

// draftResult is a verified draft: a patch to review, never applied.
type draftResult struct {
	Patch    string
	Safety   []string
	AddsOnly bool
	// Path is the file the draft changes; Source is its content when the
	// draft was made and NewSource the content with the draft in place. They
	// let a caller that has the user's confirmation write the change without
	// recomputing it, and notice if the file moved on in the meantime.
	Path      string
	Source    []byte
	NewSource []byte
}

// draftPlan is a finding located in its file: everything needed to send its
// function to the model and to verify what comes back.
type draftPlan struct {
	args   draftArgs
	file   *indexer.File
	site   *indexer.Site
	path   string
	src    []byte
	region fixes.Region
	input  models.DraftInput
}

// prepareDraft locates the function around a finding, reading the file and
// checking that it is still the one that was indexed. Errors are ready to
// show to the user.
func prepareDraft(ctx context.Context, a draftArgs) (*draftPlan, error) {
	file, site := findingSite(ctx, a.ev, a.check, a.idx, a.fd.Location.File, a.fd.Location.StartLine)
	if file == nil || site == nil {
		return nil, errors.New("the finding's code could not be located in the index; run the command again")
	}
	path, err := safepath.Join(a.root, a.fd.Location.File)
	if err != nil {
		return nil, err
	}
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if file.SHA256 != "" && file.SHA256 != indexer.Sum(src) {
		return nil, errors.New("the file changed while scanning; run the command again")
	}
	region, ok := fixes.FunctionRegion(file, src, site)
	if !ok {
		return nil, codeError{code: exitScanError, msg: "the finding is not inside a function; drafts work on one function at a time"}
	}
	in := models.DraftInput{
		Language: file.Language, CheckName: a.check.Name, Risk: a.check.Risk,
		Guidance: a.check.Remediation.Summary, BehaviorNote: a.check.Remediation.BehaviorNote,
		Imports: fixes.ImportLines(src), Function: region.Text,
	}
	if a.category != nil {
		in.Category, in.CategoryNote = a.category.ID+" "+a.category.Name, a.category.Prevents
	}
	return &draftPlan{args: a, file: file, site: site, path: path, src: src, region: region, input: in}, nil
}

// problem describes the finding for a batch request.
func (p *draftPlan) problem() models.Problem {
	return models.Problem{
		Category: p.input.Category, CategoryNote: p.input.CategoryNote, CheckName: p.input.CheckName,
		Risk: p.input.Risk, Guidance: p.input.Guidance, BehaviorNote: p.input.BehaviorNote,
	}
}

// verify checks the model's corrected function for this finding the way a
// template fix is checked, and builds the patch.
func (p *draftPlan) verify(ctx context.Context, code string) (*draftResult, error) {
	return p.verifySpliced(ctx, fixes.Splice(p.src, p.region, code))
}

// verifySpliced is verify for a file that already has the corrected function
// in place. Several findings in one function share one such file and are each
// verified against it, because each rule must stop matching on its own.
func (p *draftPlan) verifySpliced(ctx context.Context, newSrc []byte) (*draftResult, error) {
	dc, err := fixes.CheckDraft(ctx, p.args.ev, p.args.check, p.file, p.src, newSrc, p.site)
	if err != nil {
		return nil, codeError{code: exitScanError, msg: "the draft was rejected: " + err.Error() + " (nothing was changed)"}
	}
	return &draftResult{
		Patch: fixes.LineDiff(p.args.fd.Location.File, p.src, newSrc), Safety: dc.Safety, AddsOnly: dc.AddsOnly,
		Path: p.path, Source: p.src, NewSource: newSrc,
	}, nil
}

// draftForFinding asks the configured model to fix the function around one
// finding and verifies the answer the way template fixes are verified. It
// never writes to the checkout. ask, when set, runs just before the request
// leaves the engine. Errors are ready to show to the user.
func draftForFinding(ctx context.Context, a draftArgs, ask func()) (*draftResult, error) {
	p, err := prepareDraft(ctx, a)
	if err != nil {
		return nil, err
	}
	if ask != nil {
		ask()
	}
	code, err := models.Draft(ctx, a.cfg, p.input, nil)
	if err != nil {
		return nil, modelError{codeError{code: exitScanError, msg: "no draft: " + err.Error() + " (the finding and its guidance are unchanged)"}}
	}
	return p.verify(ctx, code)
}

// findingSite returns the indexed file and the site a pre-merge finding was
// raised on.
func findingSite(ctx context.Context, ev *rules.Evaluator, c *rules.Check, idx *indexer.Index, file string, line int) (*indexer.File, *indexer.Site) {
	for i := range idx.Files {
		if idx.Files[i].Path != file {
			continue
		}
		f := idx.WithCodeFacts(&idx.Files[i])
		for j := range f.Sites {
			s := &f.Sites[j]
			if s.Line != line || (c.Detect != nil && c.Detect.Target != "" && c.Detect.Target != s.Kind) {
				continue
			}
			if m, err := ev.Eval(ctx, c, rules.Facts{Site: s.Facts, Code: f.Facts}); err == nil && m.Matched {
				return f, s
			}
		}
	}
	return nil, nil
}
