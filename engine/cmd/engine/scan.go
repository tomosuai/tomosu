// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// scan and index: pre-merge analysis.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/agentbudget"
	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/archmap"
	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/correlate"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/indexpack"
	"github.com/tomosuai/tomosu/engine/install"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/internal/snapshot"
	"github.com/tomosuai/tomosu/engine/models"
	"github.com/tomosuai/tomosu/engine/premerge"
	"github.com/tomosuai/tomosu/engine/report"
	"github.com/tomosuai/tomosu/engine/rules"
	"github.com/tomosuai/tomosu/engine/signals"
)

// Exit codes for scan.
const (
	exitFindings  = 1 // findings reported and --exit-code given
	exitScanError = 2 // scan could not run
)

// parseAnywhere parses flags that may appear before or after positional
// arguments (`scan . --format sarif`) and returns the positionals.
func parseAnywhere(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return pos, config.ApplyEnvFlags(fs)
		}
		if rest[0] == "--" {
			return append(pos, rest[1:]...), config.ApplyEnvFlags(fs)
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error {
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			*l = append(*l, s)
		}
	}
	return nil
}

// ruleSource is where a scan's checks came from.
type ruleSource struct {
	checks     []*rules.Check
	categories []rules.Category
	version    string
	from       string
}

// category returns the loaded category with this id, or nil.
func (s *ruleSource) category(id string) *rules.Category {
	for i := range s.categories {
		if s.categories[i].ID == id {
			return &s.categories[i]
		}
	}
	return nil
}

// loadRules picks rules in this order: --rules, $<PREFIX>RULES_DIR, the bundle
// installed in the data directory, the snapshot embedded in the binary, and
// finally ./rules when run from a checkout.
func loadRules(rulesFlag string, ef engineFlags, errw io.Writer) (*ruleSource, error) {
	licenseID := firstNonEmpty(*ef.licenseID, os.Getenv(brand.Env("LICENSE_ID")))
	if p := firstNonEmpty(rulesFlag, os.Getenv(brand.Env("RULES_DIR"))); p != "" {
		return rulesFromPath(p, ef, licenseID)
	}
	if kr, err := ef.keyring(); err == nil {
		if inst, err := install.New(install.Config{DataDir: ef.dir(), Keyring: kr, LicenseID: licenseID}); err == nil {
			b, err := inst.LoadActive()
			switch {
			case err != nil:
				fmt.Fprintf(errw, "warning: installed rules in %s did not verify (%v); using the next source\n", ef.dir(), err)
			case b != nil:
				return fromBundle(b, "installed bundle"), nil
			}
		}
	}
	b, err := snapshot.Load(licenseID, time.Now())
	if err == nil {
		return fromBundle(b, "embedded snapshot"), nil
	}
	if !errors.Is(err, snapshot.ErrNone) {
		fmt.Fprintf(errw, "warning: embedded rules snapshot: %v\n", err)
	}
	if st, err := os.Stat("rules"); err == nil && st.IsDir() {
		return rulesFromPath("rules", ef, licenseID)
	}
	return nil, fmt.Errorf("no rules found: pass --rules <dir|bundle>, install a bundle (rules import) or use a build with an embedded snapshot")
}

func rulesFromPath(p string, ef engineFlags, licenseID string) (*ruleSource, error) {
	st, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() && strings.HasSuffix(p, ".json") {
		kr, err := ef.keyring()
		if err != nil {
			return nil, fmt.Errorf("trusted keys for %s: %w", p, err)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		sig, err := bundle.ReadSignature(p + ".sig")
		if err != nil {
			return nil, fmt.Errorf("signature for %s: %w", p, err)
		}
		b, err := bundle.VerifyAndDecode(kr, data, sig, licenseID, time.Now())
		if err != nil {
			return nil, err
		}
		return fromBundle(b, p), nil
	}
	set, err := rules.LoadPaths(p)
	if err != nil {
		return nil, err
	}
	ev, err := rules.NewEvaluator(rules.DefaultLimits)
	if err != nil {
		return nil, err
	}
	var errs []string
	for _, pr := range rules.Validate(set, ev) {
		if pr.Error {
			errs = append(errs, pr.String())
		}
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("rules in %s are invalid:\n  %s", p, strings.Join(errs, "\n  "))
	}
	cats := make([]rules.Category, 0, len(set.Categories))
	for _, c := range set.Categories {
		cats = append(cats, c)
	}
	sort.Slice(cats, func(i, j int) bool { return cats[i].ID < cats[j].ID })
	return &ruleSource{checks: set.Sorted(), categories: cats, version: "local:" + filepath.Base(filepath.Clean(p)), from: p}, nil
}

func fromBundle(b *bundle.Bundle, from string) *ruleSource {
	disabled := map[string]bool{}
	for _, id := range b.Manifest.Disabled {
		disabled[id] = true
	}
	src := &ruleSource{version: string(b.Manifest.Channel) + "/" + b.Manifest.Version, from: from, categories: b.Categories}
	for i := range b.Checks {
		if !disabled[b.Checks[i].ID] {
			src.checks = append(src.checks, &b.Checks[i])
		}
	}
	return src
}

func runScan(args []string, out, errw io.Writer) error {
	softMemoryLimit()
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	format := fs.String("format", "text", "text, json, sarif or gitlab (GitLab Code Quality report)")
	outFile := fs.String("out", "", "write the report to this file instead of stdout")
	diff := fs.String("diff", "", "only report findings on lines changed since the merge base with this git ref (e.g. origin/main)")
	rulesFlag := fs.String("rules", "", "rules directory or signed bundle file (env "+brand.Env("RULES_DIR")+")")
	indexFile := fs.String("index", "", "evaluate a prebuilt code index (from the index command) instead of reading source")
	includeTests := fs.Bool("include-tests", false, "also report findings in test files")
	excludeThirdParty := fs.Bool("exclude-third-party", false, "leave vendored and generated files out (by default their findings are reported, labeled third-party)")
	exitCode := fs.Bool("exit-code", false, fmt.Sprintf("exit %d when there are findings", exitFindings))
	workers := fs.Int("workers", 0, "parallel indexing workers (default: CPU count)")
	engine := fs.String("engine", "", "running engine (e.g. http://localhost:7600): findings it sees in production are labeled Pre-merge + Runtime")
	repoFlag := fs.String("repo", "", "repository name to record (default: git origin); use the engine's name so ids and code links match")
	cf := configFlag(fs)
	ghRepo := fs.String("github", "", "scan a repository on GitHub (owner/name) through your GitHub App, instead of a folder (needs 'login github')")
	ghBranch := fs.String("branch", "", "with --github: the branch to scan (default: the repository's default branch)")
	ghPublic := fs.Bool("public", false, "with --github: a public repository, read without the GitHub App or sign-in")
	reportShadow := fs.Bool("report-shadow", false, "also report rules in shadow (rules try uses it to show what a new rule finds)")
	pdfFile := fs.String("pdf", "", "also write a PDF report (summary, charts, categories, detectors, findings, recommended fixes) to this file")
	publishBadgeFlag := fs.Bool("publish-badge", false, "publish this repository's PRI as a public badge (GitHub sign-in; in GitHub Actions, refresh a published one); see docs/badge.md")
	badgeYes := fs.Bool("badge-yes", false, "with --publish-badge: publish without asking (you have read what is sent, docs/badge.md)")
	var excludes listFlag
	fs.Var(&excludes, "exclude", "directory names to skip (repeatable or comma-separated)")
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 || (*ghRepo != "" && len(pos) > 0) {
		return usageError{"usage: scan [flags] [path] | scan --github owner/name [--branch name]"}
	}
	if *ghRepo != "" && *publishBadgeFlag {
		return usageError{"--publish-badge needs a full scan of a checkout as it is; it cannot be used with --github"}
	}
	if *ghRepo != "" {
		// Download the branch into a temporary folder on this machine, scan
		// it like any folder, then delete it.
		dir, cleanup, err := downloadBranch(ef, *ghRepo, *ghBranch, *ghPublic, errw)
		if err != nil {
			return err
		}
		defer cleanup()
		pos = []string{dir}
		if *repoFlag == "" {
			*repoFlag = *ghRepo
		}
	}
	started := time.Now()
	actor, actorHost := scanActor(ef.dir())
	logged := false
	fail := func(err error) error {
		countUse(ef.dir(), "err.scan_failed")
		if !logged {
			// A failed scan is a row in the admin page's scan list too: who,
			// where, how long. The error text itself stays here.
			logged = true
			if st, e := os.Stat(ef.dir()); e == nil && st.IsDir() {
				logEvents(ef.dir(), nil, failedScanEvent(firstNonEmpty(*repoFlag, *ghRepo), actor, actorHost, scanMeta{Duration: time.Since(started),
					CI: ciHost(), Visibility: scanVisibility(*ghRepo, *ghPublic)}))
			}
		}
		return codeError{code: exitScanError, msg: "scan failed: " + err.Error()}
	}

	// The config file supplies what the command line leaves out. Without a
	// path (or an index file to read) it is the only way to know what to scan.
	cfg, err := loadConfig(*cf, len(pos) == 0 && *indexFile == "", errw)
	if err != nil {
		return err
	}
	if cfg != nil {
		if err := config.Overlay(fs, cfg.File, cfg.ScanSettings()); err != nil {
			return fail(err)
		}
	}
	if *publishBadgeFlag {
		scope := badgeScope{diff: *diff, index: *indexFile, ghRepo: *ghRepo, shadow: *reportShadow, thirdPartyOut: *excludeThirdParty, excludes: excludes}
		if f := scope.conflict(); f != "" {
			return usageError{"--publish-badge needs a full scan of a checkout as it is; it cannot be used with " + f}
		}
	}
	switch *format {
	case "text", "json", "sarif", "gitlab":
	default:
		return usageError{"--format must be text, json, sarif or gitlab"}
	}
	root := "."
	switch {
	case len(pos) == 1:
		root = pos[0]
	case cfg != nil && *indexFile == "":
		if root, err = cfg.ScanPath(); err != nil {
			return codeError{code: exitScanError, msg: err.Error()}
		}
	}

	src, err := loadRules(*rulesFlag, ef, errw)
	if err != nil {
		return fail(err)
	}
	if *publishBadgeFlag {
		if why := badgeRulesProblem(src); why != "" {
			return usageError{why}
		}
	}
	addScanProRules(cfg, ef, src, errw)
	if *reportShadow {
		// A rule in shadow is evaluated but never shown; someone trying a
		// rule wants to see what it finds, so report it this once.
		shown := 0
		for i, c := range src.checks {
			if c.Status == rules.StatusShadow {
				cp := *c
				cp.Status = rules.StatusActive
				src.checks[i] = &cp
				shown++
			}
		}
		if shown > 0 {
			fmt.Fprintf(errw, "note: %d rule(s) in shadow are reported for this run; set status: active to report them in every scan\n", shown)
		}
	}
	ev, err := rules.NewEvaluator(rules.DefaultLimits)
	if err != nil {
		return fail(err)
	}
	ctx := context.Background()
	var idx *indexer.Index
	var res *premerge.Result
	so := codeScanOptions{repo: *repoFlag, excludes: excludes, workers: *workers, includeTests: *includeTests,
		excludeThirdParty: *excludeThirdParty, rulesVersion: src.version}
	if *diff != "" {
		if so.changes, err = premerge.GitChanges(root, *diff); err != nil {
			return fail(err)
		}
	}
	if *indexFile != "" {
		if idx, err = readIndex(*indexFile); err != nil {
			return fail(err)
		}
		if res, err = premerge.Evaluate(ctx, ev, src.checks, idx, so.evaluate("")); err != nil {
			return fail(err)
		}
	} else {
		st, err := os.Stat(root)
		if err != nil {
			return fail(err)
		}
		if !st.IsDir() {
			return usageError{"scan takes a directory"}
		}
		if idx, res, err = codeScan(ctx, ev, src.checks, root, so); err != nil {
			return fail(err)
		}
	}
	for id, n := range res.Stats.CheckErrors {
		fmt.Fprintf(errw, "warning: check %s could not be evaluated %d times (budget or error); skipped\n", id, n)
	}
	byID := map[string]*rules.Check{}
	for _, c := range src.checks {
		byID[c.ID] = c
	}
	matched := len(res.Findings)
	// The badge counts every rule finding: a local rejection hides one here,
	// it does not fix it.
	ruleFindings := append([]finding.Finding(nil), res.Findings...)
	// Findings rejected from this machine stay hidden until the code changes.
	rejected := 0
	reacts := localReactions(ef)
	kept := res.Findings[:0]
	for _, f := range res.Findings {
		if r, ok := reacts[f.ID]; ok && r.Reaction == graph.ReactionRejected {
			rejected++
			continue
		}
		kept = append(kept, f)
	}
	res.Findings = kept
	if *engine != "" {
		rt, err := newEngineClient(*engine, "").runtimeFindings()
		if err != nil {
			fmt.Fprintf(errw, "warning: %v; showing code findings only\n", err)
		} else {
			res.Findings = joinPreMerge(res.Findings, rt, byID)
		}
	}
	// The optional model fallback; a no-op unless the config turns it on.
	stage := &llmStage{cfg: cfg, src: src, ev: ev, checks: byID, idx: idx, errw: errw, mode: "scan"}
	if cfg != nil && cfg.LLM.Enabled {
		stage.mem = agentmem.Open(ef.dir(), cfg.LLM.MemoryDays)
		stage.daily = agentbudget.Open(ef.dir())
		if cfg.ModelsConfig().Provider == models.Tomosu {
			newCloudLink(cfg, ef.dir(), nil) // registers the Tomosu cloud sign-in
		}
	}
	if *indexFile == "" {
		stage.root = root
	}
	if res.Findings = stage.apply(ctx, matched, res.Findings); stage.cfg != nil && stage.cfg.LLM.Enabled {
		premerge.Sort(res.Findings)
	}
	finding.SetSeverity(res.Findings)
	rep := &report.Report{Findings: res.Findings, Checks: byID, RulesVersion: src.version, Repo: idx.Repo, Commit: idx.Commit,
		Summary: report.Summary{Files: res.Stats.Files, ChecksRun: res.Stats.ChecksRun, SkippedFiles: res.Stats.SkippedFiles,
			TestFiles: res.Stats.TestFiles, Diff: *diff}, Model: stage.Summary()}
	rep.Fill()
	logEvents(ef.dir(), cfg, scanEvent(rep, scanMeta{Duration: time.Since(started), Files: res.Stats.Files, Format: *format,
		PDF: *pdfFile != "", CI: ciHost(), Visibility: scanVisibility(*ghRepo, *ghPublic), Language: mainLanguage(idx),
		Frameworks: signals.Frameworks(dependencyNames(idx)), Actor: actor, ActorHost: actorHost})...)
	logged = true
	// Learning signals: one brief upload when the scan ends (time-boxed; it
	// never changes the scan's result), so scans outside `run` are counted.
	defer sendOnExit(ef.dir(), cfg, src)

	w := out
	if *outFile != "" {
		f, err := os.Create(*outFile)
		if err != nil {
			return fail(err)
		}
		defer f.Close()
		w = f
	}
	switch *format {
	case "json":
		err = report.JSON(w, rep)
	case "sarif":
		err = report.SARIF(w, rep)
	case "gitlab":
		err = report.GitLabCodeQuality(w, rep)
	default:
		err = report.Text(w, rep)
	}
	if err != nil {
		return fail(err)
	}
	if rejected > 0 && *format == "text" {
		fmt.Fprintf(errw, "%d rejected finding(s) hidden\n", rejected)
	}
	if rep.Model != nil && *format != "text" {
		fmt.Fprintln(errw, rep.Model.Line())
	}
	if *outFile != "" && *format != "text" {
		fmt.Fprintf(out, "%d findings written to %s (%s)\n", len(rep.Findings), *outFile, *format)
	}
	if *pdfFile != "" {
		branch := *ghBranch
		if branch == "" && *ghRepo == "" {
			branch = gitBranch(root)
		}
		vis := ""
		if *ghRepo != "" {
			vis = map[bool]string{true: "public", false: "private"}[*ghPublic]
		}
		if err := writeScanPDF(*pdfFile, rep, src, byID, archmap.Build(idx), res.Stats.Files, branch, vis); err != nil {
			return fail(err)
		}
		fmt.Fprintf(errw, "PDF report written to %s\n", *pdfFile)
	}
	if *publishBadgeFlag {
		if err := publishBadge(ctx, cfg, ef.dir(), badgeScan{root: root, findings: ruleFindings, src: src, ev: ev, idx: idx,
			files: res.Stats.Files, yes: *badgeYes}, errw); err != nil {
			return err
		}
	}
	if *exitCode && len(rep.Findings) > 0 {
		return codeError{code: exitFindings}
	}
	return nil
}

// codeScanOptions are what a scan of a folder's code takes.
type codeScanOptions struct {
	repo              string // recorded instead of the git origin (finding ids hash it)
	excludes          []string
	workers           int
	includeTests      bool
	excludeThirdParty bool
	changes           premerge.Changes // only findings on these lines (scan --diff)
	rulesVersion      string
}

// evaluate is the evaluation's options; root "" for a code index (no source,
// so written guidance only).
func (o codeScanOptions) evaluate(root string) premerge.Options {
	return premerge.Options{IncludeTests: o.includeTests, ExcludeThirdParty: o.excludeThirdParty, Changed: o.changes,
		RulesVersion: o.rulesVersion, SourceRoot: root}
}

// codeScan indexes the code under root and runs the checks on it, with
// drop-in fixes: the folder scan of `scan` and of `app run`, so both give a
// finding the same id.
func codeScan(ctx context.Context, ev *rules.Evaluator, checks []*rules.Check, root string, o codeScanOptions) (*indexer.Index, *premerge.Result, error) {
	repo, commit := premerge.GitInfo(root)
	ixo := premerge.IndexOptions{Repo: firstNonEmpty(o.repo, repo), Commit: commit, Excludes: o.excludes, Workers: o.workers, SkipTests: !o.includeTests}
	if o.changes != nil {
		ixo.Files = changedSupported(root, o.changes)
	}
	idx, err := premerge.IndexRepo(ctx, root, ixo)
	if err != nil {
		return nil, nil, err
	}
	res, err := premerge.Evaluate(ctx, ev, checks, idx, o.evaluate(root))
	if err != nil {
		return nil, nil, err
	}
	return idx, res, nil
}

// joinPreMerge labels code findings seen in production; a scan only reports
// its own code, so runtime findings no code finding absorbed are dropped.
func joinPreMerge(pre, rt []finding.Finding, checks map[string]*rules.Check) []finding.Finding {
	var out []finding.Finding
	for _, f := range correlate.Join(pre, rt, checks) {
		if f.Origin != finding.OriginRuntime {
			out = append(out, f)
		}
	}
	return out
}

// changedSupported keeps changed files the indexer understands and that
// still exist.
func changedSupported(root string, ch premerge.Changes) []string {
	files := []string{}
	for _, f := range ch.Files() {
		if _, ok := indexer.ForExtension(filepath.Ext(f)); !ok {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(f))); err == nil {
			files = append(files, f)
		}
	}
	return files
}

// readIndex reads a code index: plain JSON, a compressed .json.gz, or a
// package manifest (whose digest is checked).
func readIndex(p string) (*indexer.Index, error) {
	idx, _, err := indexpack.Load(p, indexpack.Options{})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return idx, nil
}

func runIndex(args []string, out, errw io.Writer) error {
	softMemoryLimit()
	// `index push` and `index pull` are subcommands, not paths: they must be
	// recognized before the flags of plain `index` are parsed.
	if len(args) > 0 {
		switch args[0] {
		case "push":
			return runIndexPush(args[1:], out)
		case "pull":
			return runIndexPull(args[1:], out)
		}
	}
	fs := flag.NewFlagSet("index", flag.ContinueOnError)
	outFile := fs.String("out", "", "where to write the index (default code-index.json, or the folder code-index/ with --pack)")
	pack := fs.Bool("pack", false, "write a compressed package (<repo>@<commit>.json.gz and .manifest.json) into the --out folder")
	signKey := fs.String("sign-key", "", "sign the package with this private key file (your own key; implies --pack)")
	repoFlag := fs.String("repo", "", "repository name to record (default: git origin URL)")
	commitFlag := fs.String("commit", "", "commit to record (default: git HEAD)")
	versionFlag := fs.String("version", "", "release label this commit is deployed as, if service.version is not the commit")
	cf := configFlag(fs)
	var services listFlag
	fs.Var(&services, "service", "service.name of a service built from this code (repeatable)")
	var excludes listFlag
	fs.Var(&excludes, "exclude", "directory names to skip")
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return usageError{"usage: index [flags] [path]"}
	}
	// A config file is optional here: without one, index uses its defaults.
	cfg, err := loadConfig(*cf, false, errw)
	if err != nil {
		return err
	}
	if cfg != nil {
		if err := config.Overlay(fs, cfg.File, cfg.IndexSettings()); err != nil {
			return codeError{code: exitScanError, msg: err.Error()}
		}
	}
	root := "."
	switch {
	case len(pos) == 1:
		root = pos[0]
	case cfg != nil && cfg.Path != "":
		if root, err = cfg.ScanPath(); err != nil {
			return codeError{code: exitScanError, msg: err.Error()}
		}
	}
	repo, commit := premerge.GitInfo(root)
	idx, err := premerge.IndexRepo(context.Background(), root, premerge.IndexOptions{
		Repo: firstNonEmpty(*repoFlag, repo), Commit: firstNonEmpty(*commitFlag, commit), Excludes: excludes})
	if err != nil {
		countUse(commandDataDir(args), "err.index_failed")
		return err
	}
	idx.Version, idx.Services = *versionFlag, services
	sites := 0
	for _, f := range idx.Files {
		sites += len(f.Sites)
	}
	if *pack || *signKey != "" {
		var signer bundle.Signer
		if *signKey != "" {
			s, err := bundle.LoadSigner(*signKey)
			if err != nil {
				return err
			}
			signer = s
		}
		dir := firstNonEmpty(*outFile, "code-index")
		mp, m, err := indexpack.Write(dir, idx, signer, brand.BinaryName+" "+brand.Version, time.Now())
		if err != nil {
			return err
		}
		signed := ""
		if m.Signature != nil {
			signed = ", signed " + m.Signature.KeyID
		}
		fmt.Fprintf(out, "indexed %d files (%d sites) at %s into %s (%d bytes compressed%s)\n",
			len(idx.Files), sites, firstNonEmpty(idx.Commit, "working tree"), mp, m.Data.Size, signed)
		return nil
	}
	*outFile = firstNonEmpty(*outFile, "code-index.json")
	b, err := json.Marshal(idx)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*outFile), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(*outFile, append(b, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "indexed %d files (%d sites) at %s into %s\n", len(idx.Files), sites, firstNonEmpty(idx.Commit, "working tree"), *outFile)
	return nil
}

// scanVisibility is public or private for a scan of a GitHub repository
// (--github), "" for a folder.
func scanVisibility(ghRepo string, public bool) string {
	switch {
	case ghRepo == "":
		return ""
	case public:
		return "public"
	}
	return "private"
}

// scanMemoryLimit is the soft heap target for one-shot scans and indexing
// when GOMEMLIMIT is not set. It is soft: the Go runtime collects garbage
// harder as the heap nears it but never fails an allocation, so a very large
// repository still scans, only a little slower. On a 395,000-line repository
// it kept peak memory near 420 MB instead of 580 MB for about 4% more time.
const scanMemoryLimit = 384 << 20

func softMemoryLimit() {
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(scanMemoryLimit)
	}
}
