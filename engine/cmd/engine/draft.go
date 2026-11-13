package main

// fix draft (CLAUDE.md §6.4b): ask the customer's own model for a fix when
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
	"path/filepath"
	"time"

	"github.com/tomosuai/tomosu/engine/fixes"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/internal/brand"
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
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 || len(pos) > 2 {
		return usageError{"usage: fix draft [flags] <finding-id> [path]"}
	}
	cfg := models.FromEnv()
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
	id, root := pos[0], "."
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
	file, site := findingSite(context.Background(), ev, c, ls.idx, fd.Location.File, fd.Location.StartLine)
	if file == nil || site == nil {
		return errors.New("the finding's code could not be located in the index; run the command again")
	}
	path := filepath.Join(ls.root, filepath.FromSlash(fd.Location.File))
	src, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if file.SHA256 != "" && file.SHA256 != indexer.Sum(src) {
		return errors.New("the file changed while scanning; run the command again")
	}
	region, ok := fixes.FunctionRegion(file, src, site)
	if !ok {
		return codeError{code: exitScanError, msg: "the finding is not inside a function; drafts work on one function at a time"}
	}
	in := models.DraftInput{
		Language: file.Language, CheckName: c.Name, Risk: c.Risk,
		Guidance: c.Remediation.Summary, BehaviorNote: c.Remediation.BehaviorNote,
		Imports: fixes.ImportLines(src), Function: region.Text,
	}
	fmt.Fprintf(errw, "asking %s for a draft (only the function and the file's imports are sent, with likely secrets redacted)...\n", cfg.Describe())
	code, err := models.Draft(context.Background(), cfg, in, nil)
	if err != nil {
		return codeError{code: exitScanError, msg: "no draft: " + err.Error() + " (the finding and its guidance are unchanged)"}
	}
	newSrc := fixes.Splice(src, region, code)
	dc, err := fixes.CheckDraft(context.Background(), ev, c, file, src, newSrc, site)
	if err != nil {
		return codeError{code: exitScanError, msg: "the draft was rejected: " + err.Error() + " (nothing was changed)"}
	}
	patch := fixes.LineDiff(fd.Location.File, src, newSrc)
	fmt.Fprintf(out, "AI-drafted fix for %s (%s), by %s %s\n", id, c.Name, cfg.Provider, cfg.Model)
	fmt.Fprintln(out, "Unverified until your build and tests pass. Nothing has been applied.")
	if !dc.AddsOnly {
		fmt.Fprintln(out, "Proposal: this draft rewrites existing lines, not only adds code. Review the behavior change before using it.")
	}
	fmt.Fprintln(out, "Checked:")
	for _, s := range dc.Safety {
		fmt.Fprintf(out, "  - %s\n", s)
	}
	fmt.Fprintln(out)
	fmt.Fprint(out, patch)
	if *outFile != "" {
		if err := os.WriteFile(*outFile, []byte(patch), 0o600); err != nil {
			return err
		}
		fmt.Fprintf(out, "\nwritten to %s; review it, then apply with: git apply %s\n", *outFile, *outFile)
	}
	return nil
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
