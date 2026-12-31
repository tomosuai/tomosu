// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// app run: the GitHub App's work, in the repository's own GitHub Actions
// runner (docs/github-app.md). Code never leaves the runner: GitHub gets the
// findings (check run, comment, a fix pull request); Tomosu cloud gets only
// the nameless PRI facts "PRI if merged" and the badge need.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/appcontract"
	"github.com/tomosuai/tomosu/engine/apprun"
	"github.com/tomosuai/tomosu/engine/badge"
	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/explain"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixes"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/internal/safehttp"
	"github.com/tomosuai/tomosu/engine/internal/safepath"
	"github.com/tomosuai/tomosu/engine/premerge"
	"github.com/tomosuai/tomosu/engine/pri"
	"github.com/tomosuai/tomosu/engine/rules"
)

// appHTTP talks to the app service and GitHub. A redirect never carries a
// token or a body to another host (safehttp.Guard).
var appHTTP = safehttp.Guard(&http.Client{Timeout: 30 * time.Second})

// maxWorkflowCommands bounds plain mode's annotations (GitHub shows ten a step).
const maxWorkflowCommands = 50

type appRunner struct {
	ctx       context.Context
	out, errw io.Writer
	root      string
	env       apprun.Env
	event     *apprun.Event
	actions   badge.ActionsRun
	appURL    string
	apiURL    string
	baseline  string
	dryRun    bool
	publish   bool
	failOnNew bool
	ef        engineFlags
	src       *ruleSource
	ev        *rules.Evaluator
	checks    map[string]*rules.Check
	// gh is GitHub with the app's token; nil in plain mode, and plain says why.
	gh      *apprun.GitHub
	plain   string
	summary strings.Builder
}

func appRun(ctx context.Context, args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("app run", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	rulesFlag := fs.String("rules", "", "rules directory or signed bundle (default: the signed rules the build carries, which a badge needs)")
	publish := fs.Bool("publish-badge", false, "on the default branch, refresh the repository's PRI badge (or publish it the first time, from the official workflow); see docs/badge.md")
	baselinePath := fs.String("baseline", filepath.Join("."+brand.ProductName, "baseline.json"), "the default branch's baseline: written on pushes, read on pull requests")
	appURL := fs.String("app-url", "", "the GitHub App service (env "+brand.Env("APP_URL")+"; default: the build's)")
	apiURL := fs.String("api-url", "", "GitHub's REST API (default: GITHUB_API_URL, else https://api.github.com)")
	dryRun := fs.Bool("dry-run", false, "print what would be posted to GitHub and to the cloud, and post nothing")
	failOnNew := fs.Bool("fail-on-new", false, fmt.Sprintf("exit %d when a pull request adds problems", exitFindings))
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return usageError{"usage: app run [flags] [checkout]"}
	}
	root := "."
	if len(pos) == 1 {
		root = pos[0]
	}
	env := apprun.EnvFrom(getenv)
	if !env.Actions && !*dryRun {
		return usageError{"app run runs in GitHub Actions, from the app's workflow (docs/github-app.md); add --dry-run to try it elsewhere"}
	}
	event, err := apprun.ReadEvent(env.EventPath)
	if err != nil {
		return codeError{code: exitScanError, msg: err.Error()}
	}
	env.Repo = firstNonEmpty(env.Repo, event.Repository.FullName)
	if env.Repo != "" && !badge.ValidRepo(env.Repo) {
		return codeError{code: exitScanError, msg: fmt.Sprintf("GITHUB_REPOSITORY %q is not owner/name", env.Repo)}
	}
	run, _ := badge.FromActions(getenv)
	r := &appRunner{ctx: ctx, out: out, errw: errw, root: root, env: env, event: event, actions: run,
		appURL: strings.TrimRight(firstNonEmpty(*appURL, getenv(brand.Env("APP_URL")), brand.AppURL), "/"),
		apiURL: firstNonEmpty(*apiURL, env.APIURL, "https://api.github.com"), baseline: *baselinePath,
		dryRun: *dryRun, publish: *publish, failOnNew: *failOnNew, ef: ef}
	defer r.writeSummary()
	if r.src, err = loadRules(*rulesFlag, ef, errw); err != nil {
		return codeError{code: exitScanError, msg: "scan failed: " + err.Error()}
	}
	if r.ev, err = rules.NewEvaluator(rules.DefaultLimits); err != nil {
		return codeError{code: exitScanError, msg: "scan failed: " + err.Error()}
	}
	r.checks = map[string]*rules.Check{}
	for _, c := range r.src.checks {
		r.checks[c.ID] = c
	}

	switch env.EventName {
	case "pull_request":
		pr := event.PullRequest
		if pr == nil || pr.Number <= 0 || pr.Head.SHA == "" || pr.Base.SHA == "" {
			return codeError{code: exitScanError, msg: "the pull_request event has no pull request in it"}
		}
		fork := pr.FromFork(env.Repo)
		r.connect(appcontract.StepScan, fork)
		return r.pullRequest(pr, fork)
	case "pull_request_target", "workflow_run":
		// They run with the base repository's rights on behalf of forks: the
		// app service refuses them a token, and app run does nothing.
		fmt.Fprintf(errw, "%s app run does nothing for %s runs; use the workflow from docs/github-app.md (pull_request, push, workflow_dispatch)\n",
			brand.DisplayName, env.EventName)
		return nil
	case "workflow_dispatch":
		d, err := event.Dispatch()
		if err != nil {
			return usageError{"app run: " + err.Error()}
		}
		if d.PR == 0 {
			// Run by hand from the Actions tab: a full scan of the branch.
			r.connect(appcontract.StepScan, false)
			return r.push()
		}
		switch d.Command {
		case appcontract.CommandFix:
			return r.fix(d)
		case appcontract.CommandExplain:
			return r.explain(d)
		}
		r.connect(appcontract.StepScan, false)
		if r.gh == nil {
			r.note("rescan of #%d needs the app's token, so it did nothing (plain mode: %s)", d.PR, r.plain)
			return nil
		}
		pr, err := r.gh.PullRequest(ctx, env.Repo, d.PR)
		if err != nil {
			r.note("rescan: could not read #%d: %v", d.PR, err)
			return nil
		}
		return r.pullRequest(pr, pr.FromFork(env.Repo))
	default:
		r.connect(appcontract.StepScan, false)
		return r.push()
	}
}

// note is a warning in the log and a line in the job summary.
func (r *appRunner) note(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	fmt.Fprintf(r.errw, "warning: %s\n", msg)
	fmt.Fprintf(&r.summary, "\n_%s_\n", msg)
}

func (r *appRunner) writeSummary() {
	if r.summary.Len() == 0 {
		return
	}
	if err := apprun.AppendSummary(r.env.StepSummary, r.summary.String()); err != nil {
		fmt.Fprintf(r.errw, "warning: the job summary was not written: %v\n", err)
	}
	if r.env.StepSummary == "" && r.dryRun {
		fmt.Fprintf(r.out, "\n%s\n", r.summary.String())
	}
}

// connect asks the app service for a token for step. Anything in the way
// (a fork, no OIDC, a placeholder address, a refusal) is plain mode, never
// an error: the run's result stands without the app.
func (r *appRunner) connect(step string, fork bool) {
	why := ""
	switch {
	case fork:
		why = "pull requests from forks get no app token"
	case cloudclient.IsPlaceholder(r.appURL):
		why = "this build has no GitHub App service address (app_url)"
	case !r.env.Actions:
		why = "not running in GitHub Actions"
	case !r.actions.CanSign():
		why = "the job cannot ask GitHub for an OIDC token (it needs permissions: id-token: write)"
	}
	if why == "" {
		oidc, err := r.actions.Token(r.ctx, appHTTP, r.appURL)
		if err != nil {
			why = err.Error()
		} else if tr, err := apprun.AppToken(r.ctx, appHTTP, r.appURL, oidc, step); err != nil {
			why = err.Error()
		} else if !strings.EqualFold(tr.Repository, r.env.Repo) {
			why = "the app service's token is for another repository"
		} else {
			r.gh = apprun.NewGitHub(r.apiURL, tr.Token, appHTTP)
			if r.dryRun {
				r.gh.DryRun = r.out
			}
		}
	}
	if why != "" {
		r.plain = why
		fmt.Fprintf(r.errw, "%s app: plain mode (results in the job summary and as annotations, nothing posted): %s\n", brand.DisplayName, why)
	}
}

// ── Scanning ─────────────────────────────────────────────────────────────────

type appScan struct {
	dir      string
	idx      *indexer.Index
	files    int
	findings []finding.Finding
}

func (r *appRunner) scan(dir string) (*appScan, error) {
	idx, res, err := codeScan(r.ctx, r.ev, r.src.checks, dir, codeScanOptions{rulesVersion: r.src.version})
	if err != nil {
		return nil, err
	}
	for id, n := range res.Stats.CheckErrors {
		fmt.Fprintf(r.errw, "warning: check %s could not be evaluated %d times (budget or error); skipped\n", id, n)
	}
	finding.SetSeverity(res.Findings)
	return &appScan{dir: dir, idx: idx, files: res.Stats.Files, findings: res.Findings}, nil
}

func (r *appRunner) badgeScan(s *appScan) badgeScan {
	return badgeScan{root: s.dir, findings: s.findings, src: r.src, ev: r.ev, idx: s.idx, files: s.files}
}

// target is a scan's nameless PRI facts, nil when there is nothing to score.
func (r *appRunner) target(s *appScan) *pri.TargetPayload {
	t, err := badge.Target(measureForBadge(r.ctx, r.badgeScan(s), r.env.Repo))
	if err != nil {
		return nil
	}
	return &t
}

func (r *appRunner) checkName(id string) string {
	if c := r.checks[id]; c != nil {
		return c.Name
	}
	return ""
}

func scanFailed(err error) error {
	return codeError{code: exitScanError, msg: "scan failed: " + err.Error()}
}

// ── Push: the baseline, the check run and the badge ─────────────────────────

func (r *appRunner) push() error {
	head, err := r.scan(r.root)
	if err != nil {
		return scanFailed(err)
	}
	def := r.event.Repository.DefaultBranch
	onDefault := def == "" || (r.env.RefType != "tag" && r.env.RefName == def)
	fmt.Fprintf(r.errw, "%s: %d problems at %s\n", brand.DisplayName, len(head.findings), shortSHA(head.idx.Commit))
	if r.publish {
		switch {
		case cloudOff(nil, r.ef.dir()) != "":
			r.note("the PRI badge was not refreshed: nothing is sent to %s cloud (%s)", brand.DisplayName, cloudOff(nil, r.ef.dir()))
		case r.dryRun:
			fmt.Fprintln(r.out, "dry run: would refresh the PRI badge (docs/badge.md)")
		case !onDefault:
			r.note("the PRI badge is refreshed only from the default branch (%s)", def)
		case badgeRulesProblem(r.src) != "":
			r.note("the PRI badge was not refreshed: %s", badgeRulesProblem(r.src))
		default:
			// The CI path of scan --publish-badge; it only ever warns. Before the
			// baseline is written: the badge wants a clean checkout.
			_ = publishBadge(r.ctx, nil, r.ef.dir(), r.badgeScan(head), r.errw)
		}
	}
	if onDefault && !r.dryRun {
		b := apprun.Baseline{Repository: r.env.Repo, Commit: head.idx.Commit, EngineVersion: brand.Version, RulesVersion: r.src.version,
			IndexRepo: head.idx.Repo, ScannedAt: time.Now().UTC().Format(time.RFC3339), Findings: apprun.KnownOf(head.findings, r.checkName),
			PRI: r.target(head)}
		if err := b.Write(r.baseline); err != nil {
			r.note("the baseline was not written: %v", err)
		} else {
			fmt.Fprintf(r.errw, "baseline written to %s (%d findings at %s)\n", r.baseline, len(b.Findings), shortSHA(b.Commit))
		}
	}
	overview := apprun.Overview(brand.DisplayName, head.idx.Commit, head.findings, r.checkName, r.plain)
	r.summary.WriteString(overview)
	if r.gh != nil {
		sha := firstNonEmpty(r.env.SHA, head.idx.Commit)
		cr := apprun.CheckRun{Name: brand.DisplayName, HeadSHA: sha, Conclusion: conclusion(len(head.findings)),
			Title: fmt.Sprintf("%d problems", len(head.findings)), Summary: overview}
		if _, err := r.gh.PostCheckRun(r.ctx, r.env.Repo, cr); err != nil {
			r.note("the check run was not posted: %v", err)
		}
	}
	return nil
}

func conclusion(problems int) string {
	if problems == 0 {
		return "success"
	}
	return "neutral"
}

// ── Pull requests: new and fixed against the merge base ─────────────────────

// prResult is a pull request's head scan compared with its merge base.
type prResult struct {
	head       *appScan
	mergeBase  string
	added      []finding.Finding
	fixed      []apprun.Known
	baseTarget *pri.TargetPayload
	done       func()
}

// compare scans the pull request's head and its merge base (or reads the
// baseline when it is of the merge base). done removes the worktrees.
func (r *appRunner) compare(pr *apprun.Pull) (*prResult, error) {
	headDir, done, err := r.checkoutAt(pr.Head.SHA, fmt.Sprintf("refs/pull/%d/head", pr.Number))
	if err != nil {
		return nil, err
	}
	res := &prResult{done: done}
	fail := func(err error) (*prResult, error) { done(); return nil, err }
	if err := r.ensureCommit(pr.Base.SHA, "refs/heads/"+pr.Base.Ref); err != nil {
		return fail(err)
	}
	if res.mergeBase, err = r.git(r.root, nil, "merge-base", pr.Head.SHA, pr.Base.SHA); err != nil {
		return fail(fmt.Errorf("the merge base of #%d: %w", pr.Number, err))
	}
	if res.head, err = r.scan(headDir); err != nil {
		return fail(err)
	}
	var base []apprun.Known
	b, err := apprun.ReadBaseline(r.baseline)
	if err != nil {
		fmt.Fprintf(r.errw, "warning: %v; scanning the merge base instead\n", err)
	}
	if b.Matches(res.mergeBase, brand.Version, r.src.version, res.head.idx.Repo) {
		fmt.Fprintf(r.errw, "base: the baseline of %s (%d findings)\n", shortSHA(b.Commit), len(b.Findings))
		base, res.baseTarget = b.Findings, b.PRI
	} else {
		dir, doneBase, err := r.checkoutAt(res.mergeBase, "")
		if err != nil {
			return fail(err)
		}
		s, err := r.scan(dir)
		if err == nil {
			base, res.baseTarget = apprun.KnownOf(s.findings, r.checkName), r.target(s)
		}
		doneBase()
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(r.errw, "base: scanned the merge base %s (%d findings)\n", shortSHA(res.mergeBase), len(base))
	}
	res.added, res.fixed = apprun.Compare(base, res.head.findings)
	return res, nil
}

func (r *appRunner) pullRequest(pr *apprun.Pull, fork bool) error {
	res, err := r.compare(pr)
	if err != nil {
		return scanFailed(err)
	}
	defer res.done()
	changes := r.changed(res.mergeBase, pr.Head.SHA)
	onChanged := func(f finding.Finding) bool {
		end := max(f.Location.EndLine, f.Location.StartLine)
		return changes.Touches(f.Location.File, [2]int{f.Location.StartLine, end})
	}
	anns := apprun.Annotations(res.added, onChanged, r.checkName, apprun.MaxAnnotations)
	rep := apprun.Report{Display: brand.DisplayName, Command: "/" + brand.ProductName, New: res.added, Fixed: len(res.fixed),
		Name: r.checkName, Fork: fork, Plain: r.plain}
	fmt.Fprintf(r.errw, "%s: #%d adds %d problems and fixes %d\n", brand.DisplayName, pr.Number, len(res.added), len(res.fixed))
	if r.gh == nil {
		apprun.WorkflowCommands(r.out, anns[:min(len(anns), maxWorkflowCommands)])
		r.summary.WriteString(rep.Markdown())
		return r.newProblems(len(res.added))
	}
	rep.PRI = r.preview(res.baseTarget, r.target(res.head))
	rep.FixAll = !fork && anyDropIn(res.added)
	cr := apprun.CheckRun{Name: brand.DisplayName, HeadSHA: pr.Head.SHA, Conclusion: conclusion(len(res.added)),
		Title: apprun.Headline(brand.DisplayName, len(res.added), len(res.fixed), rep.PRI), Summary: rep.Markdown(), Annotations: anns}
	if rep.FixAll {
		cr.Actions = []apprun.CheckAction{apprun.FixAllAction}
	}
	url, err := r.gh.PostCheckRun(r.ctx, r.env.Repo, cr)
	if err != nil {
		r.note("the check run was not posted: %v", err)
	}
	rep.CheckURL = url
	body := apprun.Marker(brand.ProductName) + "\n" + rep.Markdown()
	// A pull request with nothing new or fixed gets no new comment, but an
	// earlier one is kept up to date.
	create := len(res.added) > 0 || len(res.fixed) > 0
	if _, err := r.gh.UpsertComment(r.ctx, r.env.Repo, pr.Number, apprun.Marker(brand.ProductName), body, create); err != nil {
		r.note("the pull request comment was not posted: %v", err)
	}
	r.summary.WriteString(rep.Markdown())
	return r.newProblems(len(res.added))
}

func (r *appRunner) newProblems(n int) error {
	if r.failOnNew && n > 0 {
		return codeError{code: exitFindings, msg: fmt.Sprintf("the pull request adds %d problems (--fail-on-new)", n)}
	}
	return nil
}

func anyDropIn(fs []finding.Finding) bool {
	for _, f := range fs {
		if f.Fix.DropIn() {
			return true
		}
	}
	return false
}

// changed is the lines the pull request changes (nothing on error).
func (r *appRunner) changed(base, head string) premerge.Changes {
	out, err := r.git(r.root, nil, "diff", "--no-color", "--no-ext-diff", "--unified=0", "--diff-filter=AMR", base, head)
	if err != nil {
		fmt.Fprintf(r.errw, "warning: the changed lines are unknown (%v); no annotations\n", err)
		return premerge.Changes{}
	}
	return premerge.ParseUnifiedDiff(out)
}

// preview asks the cloud for "PRI if merged". Anything in the way leaves the
// line out; it never fails the run.
func (r *appRunner) preview(base, head *pri.TargetPayload) *apprun.PRIChange {
	if head == nil || r.gh == nil {
		return nil
	}
	link := newCloudLink(nil, r.ef.dir(), nil)
	if !link.Open() {
		return nil
	}
	if why := link.Off(); why != "" {
		fmt.Fprintf(r.errw, "note: PRI if merged is left out: nothing is sent to %s cloud (%s)\n", brand.DisplayName, why)
		return nil
	}
	payload := badge.Preview(r.env.Repo, base, *head)
	if r.dryRun {
		b, _ := json.MarshalIndent(payload, "  ", "  ")
		fmt.Fprintf(r.out, "dry run: would ask %s cloud for PRI if merged, sending:\n  %s\n", brand.DisplayName, b)
		return nil
	}
	c, err := link.BadgeClient()
	if err != nil {
		fmt.Fprintf(r.errw, "note: PRI if merged is left out: %v\n", err)
		return nil
	}
	tok, err := r.actions.Token(r.ctx, badgeHTTP, link.CloudURL())
	if err != nil {
		fmt.Fprintf(r.errw, "note: PRI if merged is left out: %v\n", err)
		return nil
	}
	res, err := c.BadgePreview(r.ctx, tok, payload)
	if err != nil {
		fmt.Fprintf(r.errw, "note: PRI if merged is left out: %v\n", explainBadgeError(err))
		return nil
	}
	if res.Head == nil {
		return nil
	}
	pc := &apprun.PRIChange{Head: res.Head.PRI}
	if res.Base != nil {
		b := res.Base.PRI
		pc.Base = &b
	}
	return pc
}

// ── git: commits, fetches and temporary worktrees ────────────────────────────

// git runs git in dir with extra environment.
func (r *appRunner) git(dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(r.ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0"), env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return strings.TrimSpace(out.String()), nil
}

// fetchAuth lets git fetch with the app's token, through the environment
// (never the command line, where other processes could read it).
func (r *appRunner) fetchAuth() []string {
	if r.gh == nil {
		return nil
	}
	server := strings.TrimRight(firstNonEmpty(r.env.ServerURL, "https://github.com"), "/")
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + r.gh.Token))
	return []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http." + server + "/.extraheader", "GIT_CONFIG_VALUE_0=AUTHORIZATION: basic " + basic}
}

// ensureCommit fetches sha (through ref) when the checkout lacks it.
func (r *appRunner) ensureCommit(sha, ref string) error {
	has := func() bool { _, err := r.git(r.root, nil, "cat-file", "-e", sha+"^{commit}"); return err == nil }
	if has() {
		return nil
	}
	var last error
	for _, what := range []string{ref, sha} {
		if what == "" || what == "refs/heads/" {
			continue
		}
		if _, last = r.git(r.root, r.fetchAuth(), "fetch", "--no-tags", "--quiet", "origin", what); last == nil && has() {
			return nil
		}
	}
	if last == nil {
		last = errors.New("not found")
	}
	return fmt.Errorf("commit %s is not in the checkout and could not be fetched: %v", shortSHA(sha), last)
}

// checkoutAt is a folder with commit sha checked out: the checkout itself
// when it is at sha, else a temporary worktree that done removes.
func (r *appRunner) checkoutAt(sha, ref string) (string, func(), error) {
	if cur, err := r.git(r.root, nil, "rev-parse", "HEAD"); err == nil && cur == sha {
		return r.root, func() {}, nil
	}
	if err := r.ensureCommit(sha, ref); err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp("", brand.ProductName+"-worktree-")
	if err != nil {
		return "", nil, err
	}
	if _, err := r.git(r.root, nil, "worktree", "add", "--detach", "--force", dir, sha); err != nil {
		os.RemoveAll(dir)
		return "", nil, err
	}
	return dir, func() {
		_, _ = r.git(r.root, nil, "worktree", "remove", "--force", dir)
		os.RemoveAll(dir)
		_, _ = r.git(r.root, nil, "worktree", "prune")
	}, nil
}

// ── Commands from the pull request: fix and explain ─────────────────────────

// reply comments on the pull request; a failure is only a warning.
func (r *appRunner) reply(n int, body string) {
	r.summary.WriteString(body + "\n")
	if _, err := r.gh.Comment(r.ctx, r.env.Repo, n, body); err != nil {
		r.note("the reply on #%d was not posted: %v", n, err)
	}
}

func mention(login string) string {
	if login == "" {
		return ""
	}
	return "@" + login + " "
}

// openPull reads the pull request a command is about; nil (after a note or
// a reply) when the command cannot go on.
func (r *appRunner) openPull(d apprun.Dispatch) *apprun.Pull {
	if r.gh == nil {
		r.note("%s on #%d needs the app's token, so it did nothing (plain mode: %s)", d.Command, d.PR, r.plain)
		return nil
	}
	pr, err := r.gh.PullRequest(r.ctx, r.env.Repo, d.PR)
	if err != nil {
		r.note("%s: could not read #%d: %v", d.Command, d.PR, err)
		return nil
	}
	if pr.State != "" && pr.State != "open" {
		r.reply(pr.Number, fmt.Sprintf("%s#%d is %s, so `/%s %s` did nothing.", mention(d.RequestedBy), pr.Number, pr.State, brand.ProductName, d.Command))
		return nil
	}
	return pr
}

func findByID(fs []finding.Finding, id string) *finding.Finding {
	for i := range fs {
		if fs[i].ID == id {
			return &fs[i]
		}
	}
	return nil
}

func (r *appRunner) notFoundReply(d apprun.Dispatch, pr *apprun.Pull) {
	r.reply(pr.Number, fmt.Sprintf("%sThere is no finding `%s` at %s. Ids change when the code they point at changes: `/%s %s` lists the current ones.",
		mention(d.RequestedBy), d.Finding, shortSHA(pr.Head.SHA), brand.ProductName, appcontract.CommandRescan))
}

func (r *appRunner) explain(d apprun.Dispatch) error {
	r.connect(appcontract.StepScan, false)
	pr := r.openPull(d)
	if pr == nil {
		return nil
	}
	dir, done, err := r.checkoutAt(pr.Head.SHA, fmt.Sprintf("refs/pull/%d/head", pr.Number))
	if err != nil {
		return scanFailed(err)
	}
	defer done()
	head, err := r.scan(dir)
	if err != nil {
		return scanFailed(err)
	}
	f := findByID(head.findings, d.Finding)
	if f == nil {
		r.notFoundReply(d, pr)
		return nil
	}
	var b bytes.Buffer
	explain.Text(&b, *f, r.checks[f.CheckID])
	r.reply(pr.Number, fmt.Sprintf("%s**%s: why `%s`** (%s, `%s:%d`)\n\n%s", mention(d.RequestedBy), brand.DisplayName, f.ID,
		firstNonEmpty(r.checkName(f.CheckID), f.CheckID), f.Location.File, f.Location.StartLine, apprun.Fence(b.String())))
	return nil
}

// fixFile is one file of a fix commit.
type fixFile struct {
	path    string
	mode    string
	content []byte
}

// fixPlan is what a fix commit changes, and what it leaves out and why.
type fixPlan struct {
	files   []fixFile
	applied []finding.Finding
	refused []string
}

// planFixes applies the drop-in fixes of fs to the files at dir (commit
// sha), never writing them: the new contents become the fix commit. Edits
// under .github/workflows are refused, as are links and anything outside
// the checkout.
func (r *appRunner) planFixes(dir, sha string, fs []finding.Finding) fixPlan {
	var p fixPlan
	byFile := map[string][]finding.Finding{}
	var order []string
	for _, f := range fs {
		switch {
		case !f.Fix.DropIn():
			p.refused = append(p.refused, fmt.Sprintf("`%s`: no drop-in fix", f.ID))
		case apprun.Protected(f.Location.File):
			p.refused = append(p.refused, fmt.Sprintf("`%s`: %s never changes files under .github/workflows", f.ID, brand.DisplayName))
		default:
			if byFile[f.Location.File] == nil {
				order = append(order, f.Location.File)
			}
			byFile[f.Location.File] = append(byFile[f.Location.File], f)
		}
	}
	for _, file := range order {
		group := byFile[file]
		refuse := func(why string) {
			for _, f := range group {
				p.refused = append(p.refused, fmt.Sprintf("`%s`: %s", f.ID, why))
			}
		}
		mode := "100644"
		if ls, err := r.git(dir, nil, "ls-tree", sha, "--", file); err == nil && ls != "" {
			mode = strings.Fields(ls)[0]
		}
		if mode != "100644" && mode != "100755" {
			refuse("not a regular file")
			continue
		}
		path, err := safepath.Join(dir, file)
		if err != nil {
			refuse("outside the repository")
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			refuse("could not be read")
			continue
		}
		var edits []finding.TextEdit
		for _, f := range group {
			edits = append(edits, f.Fix.Edits...)
		}
		out, err := fixes.ApplyText(src, edits)
		if err != nil {
			refuse("the fix no longer fits the file")
			continue
		}
		p.files = append(p.files, fixFile{path: file, mode: mode, content: out})
		p.applied = append(p.applied, group...)
	}
	return p
}

func (r *appRunner) fix(d apprun.Dispatch) error {
	r.connect(appcontract.StepFix, false)
	if r.gh == nil {
		r.note("fix on #%d needs the app's token, so it did nothing (plain mode: %s)", d.PR, r.plain)
		return nil
	}
	pr := r.openPull(d)
	if pr == nil {
		return nil
	}
	if pr.FromFork(r.env.Repo) {
		r.reply(pr.Number, fmt.Sprintf("%s#%d comes from a fork, so %s cannot push fixes for it. `/%s %s <finding>` still works, and each finding's fix is in the check run.",
			mention(d.RequestedBy), pr.Number, brand.DisplayName, brand.ProductName, appcontract.CommandExplain))
		return nil
	}
	var picked []finding.Finding
	var head *appScan
	if d.Finding == appcontract.FindingAll {
		res, err := r.compare(pr)
		if err != nil {
			return scanFailed(err)
		}
		defer res.done()
		head = res.head
		for _, f := range res.added {
			if f.Fix.DropIn() {
				picked = append(picked, f)
			}
		}
		if len(picked) == 0 {
			r.reply(pr.Number, fmt.Sprintf("%sNone of the problems #%d adds has a drop-in fix, so there is nothing to open. Each one's guidance is in the check run.",
				mention(d.RequestedBy), pr.Number))
			return nil
		}
	} else {
		dir, done, err := r.checkoutAt(pr.Head.SHA, fmt.Sprintf("refs/pull/%d/head", pr.Number))
		if err != nil {
			return scanFailed(err)
		}
		defer done()
		if head, err = r.scan(dir); err != nil {
			return scanFailed(err)
		}
		f := findByID(head.findings, d.Finding)
		if f == nil {
			r.notFoundReply(d, pr)
			return nil
		}
		picked = []finding.Finding{*f}
	}
	plan := r.planFixes(head.dir, pr.Head.SHA, picked)
	if len(plan.files) == 0 {
		r.reply(pr.Number, fmt.Sprintf("%sNo fix pull request: %s.", mention(d.RequestedBy), strings.Join(plan.refused, "; ")))
		return nil
	}
	title, body := r.fixText(pr, d, plan)
	if r.dryRun {
		fmt.Fprintf(r.out, "dry run: would commit %d file(s) on a new branch from %s and open a pull request into %s:\n  %s\n",
			len(plan.files), shortSHA(pr.Head.SHA), pr.Head.Ref, title)
		for _, f := range plan.applied {
			fmt.Fprint(r.out, f.Fix.Patch)
		}
		fmt.Fprintln(r.out, body)
		return nil
	}
	url, err := r.commitFixes(pr, title, body, plan)
	if err != nil {
		r.note("the fix pull request was not opened: %v", err)
		r.reply(pr.Number, fmt.Sprintf("%sThe fix pull request could not be opened: %v", mention(d.RequestedBy), err))
		return nil
	}
	r.reply(pr.Number, fmt.Sprintf("%sOpened %s with %s for #%d. Review it before merging: %s never merges, and never pushes to this branch.",
		mention(d.RequestedBy), url, apprun.Plural(len(plan.applied), "fix", "fixes"), pr.Number, brand.DisplayName))
	return nil
}

// fixText is the fix pull request's title and body.
func (r *appRunner) fixText(pr *apprun.Pull, d apprun.Dispatch, plan fixPlan) (string, string) {
	title := fmt.Sprintf("%s fixes for #%d", brand.DisplayName, pr.Number)
	if len(plan.applied) == 1 {
		f := plan.applied[0]
		title = fmt.Sprintf("%s fix: %s in %s", brand.DisplayName, firstNonEmpty(r.checkName(f.CheckID), f.CheckID), f.Location.File)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Drop-in fixes from %s's rules for problems in #%d.\n\n", brand.DisplayName, pr.Number)
	for _, f := range plan.applied {
		fmt.Fprintf(&b, "- `%s` **%s** at `%s:%d`: %s", f.ID, firstNonEmpty(r.checkName(f.CheckID), f.CheckID), f.Location.File,
			f.Location.StartLine, strings.TrimSpace(f.Risk))
		if f.Fix.Guidance != "" {
			fmt.Fprintf(&b, " Fix: %s", strings.TrimSpace(f.Fix.Guidance))
		}
		b.WriteString("\n")
	}
	if len(plan.refused) > 0 {
		fmt.Fprintf(&b, "\nLeft out: %s.\n", strings.Join(plan.refused, "; "))
	}
	b.WriteString("\n")
	if d.RequestedBy != "" {
		fmt.Fprintf(&b, "Requested by @%s on #%d. ", d.RequestedBy, pr.Number)
	} else {
		fmt.Fprintf(&b, "Requested on #%d. ", pr.Number)
	}
	fmt.Fprintf(&b, "Review before merging; %s never merges. The fixes are unverified until your tests pass.\n", brand.DisplayName)
	return title, b.String()
}

// commitFixes makes the app's commit through the Git Data API (blobs, a
// tree, a commit on the pull request's head), puts it on a new branch and
// opens a pull request into the pull request's head branch. It never pushes
// to an existing branch and never merges.
func (r *appRunner) commitFixes(pr *apprun.Pull, title, body string, plan fixPlan) (string, error) {
	baseTree, err := r.git(r.root, nil, "rev-parse", pr.Head.SHA+"^{tree}")
	if err != nil {
		return "", err
	}
	sort.Slice(plan.files, func(i, j int) bool { return plan.files[i].path < plan.files[j].path })
	var entries []apprun.TreeEntry
	for _, f := range plan.files {
		sha, err := r.gh.CreateBlob(r.ctx, r.env.Repo, f.content)
		if err != nil {
			return "", err
		}
		entries = append(entries, apprun.TreeEntry{Path: f.path, Mode: f.mode, Type: "blob", SHA: sha})
	}
	tree, err := r.gh.CreateTree(r.ctx, r.env.Repo, baseTree, entries)
	if err != nil {
		return "", err
	}
	commit, err := r.gh.CreateCommit(r.ctx, r.env.Repo, title+"\n\n"+body, tree, []string{pr.Head.SHA})
	if err != nil {
		return "", err
	}
	if len(commit) < 7 {
		return "", errors.New("GitHub did not return the new commit")
	}
	branch := fmt.Sprintf("%s/fix-%d-%s", brand.ProductName, pr.Number, commit[:7])
	if err := r.gh.CreateBranch(r.ctx, r.env.Repo, branch, commit); err != nil {
		return "", fmt.Errorf("branch %s: %w", branch, err)
	}
	p, err := r.gh.OpenPull(r.ctx, r.env.Repo, title, branch, pr.Head.Ref, body)
	if err != nil {
		return "", err
	}
	return firstNonEmpty(p.HTMLURL, fmt.Sprintf("#%d", p.Number)), nil
}
