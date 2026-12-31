// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Command engine is the single binary. Its installed name comes from
// branding.yaml (brand.BinaryName); the source directory name is neutral so a
// rename never moves files.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/rules"
	"github.com/tomosuai/tomosu/engine/ruletest"
)

// startEnv is the environment the engine was started with, before .env is
// read into it and before Settings saves secrets into it, so a restart
// starts exactly as the first start did (values from .env are read again,
// not mistaken for variables set where the engine was started).
var startEnv = os.Environ()

func main() {
	err := run(os.Args[1:], os.Stdout, os.Stderr)
	if errors.Is(err, errRestart) {
		reexec()
		return
	}
	code, msg := exitFor(err)
	if msg != "" {
		fmt.Fprintln(os.Stderr, msg)
	}
	if code != 0 {
		os.Exit(code)
	}
}

// exitFor is the exit code for run's error, and what to print first.
func exitFor(err error) (int, string) {
	if err == nil || errors.Is(err, flag.ErrHelp) {
		// -h or --help: the usage is printed already, and help is not an error.
		return 0, ""
	}
	var ce codeError
	if errors.As(err, &ce) {
		return ce.code, ce.msg
	}
	var ue usageError
	if errors.As(err, &ue) {
		return 2, err.Error()
	}
	return 1, "error: " + err.Error()
}

// versionLine is the `version` output: the version and, when the version
// does not already name it (no tag, so the version is the commit), the commit.
func versionLine() string {
	v, c := brand.Version, brand.Commit
	if v == c || strings.HasPrefix(v, c+"-") {
		return brand.BinaryName + " " + v
	}
	return fmt.Sprintf("%s %s (%s)", brand.BinaryName, v, c)
}

type usageError struct{ msg string }

func (u usageError) Error() string { return u.msg }

// codeError ends the process with a specific exit code so schedulers and
// scripts can tell outcomes apart (see docs/air-gapped.md).
type codeError struct {
	code int
	msg  string
}

func (c codeError) Error() string { return fmt.Sprintf("exit %d: %s", c.code, c.msg) }

func usage() string {
	b := brand.BinaryName
	return fmt.Sprintf(`%s %s: reliability engine

Usage:
  %[1]s version
  %[1]s rules validate [paths...]        validate checks (default: rules dir)
  %[1]s rules stats [paths...]           summarize the rules matrix
  %[1]s rules test [dirs...]             run checks against their examples and the facts contract
  %[1]s rules facts [--lang l] [--target t] list the facts each language gives each kind of site
  %[1]s rules eval [--corpus] [rules]     evals: cross-rule precision, fixes, runtime examples, corpus noise
  %[1]s rules new <id> [flags]           scaffold a new check with test folders
  %[1]s rules try <check-dir> <path>     run a rule on your own code
  %[1]s rules create --name .. --calls .. --when .. --bad file   make a rule from a few answers (the console's New rule)
  %[1]s rules bundle [flags]             build and sign a rule bundle
  %[1]s rules verify [flags] <bundle>    verify a signed bundle
  %[1]s keys generate --out <dir>        create a development signing key

Configuration (see docs/scan.md):
  %[1]s config init [--out file]         write an example config.yaml (scan, index and run read it)
  %[1]s config check [--config file]     check that a config.yaml is usable; lists every setting and its source
  %[1]s config init --env                write .env.example with every environment variable

Model assist (your own model, off by default; see docs/model-assist.md):
  %[1]s memory show [--json] [-n N]      what model assist remembers locally (verdicts, drafts, suggestions)
  %[1]s memory stats [--json]            what the agent memory stores, why, and how much
  %[1]s memory reset --yes               delete the local agent memory
  %[1]s purge --runtime|--memory|--events|--all [--service NAME] [--before 7d] [--yes]
                                         delete stored data now; shows what it would delete unless --yes
  %[1]s audit [--since 30d] [--format text|json|csv] [--engine URL | path]
                                         audit report: repositories, files, when, agents run, weakness rate, decisions
  %[1]s contrib queue [--engine URL]     rejected findings ready to contribute
  %[1]s health [--engine URL]            a running engine's setup health, with fixes
  %[1]s cloud status [--json]            what is sent to Tomosu cloud and why (switches, DO_NOT_TRACK), the sign-in and the last sync
  %[1]s cloud off | cloud on              send nothing at all to Tomosu cloud for your user account on this computer (all folders), or allow it again (no running engine needed)
  %[1]s cloud logout                     sign out of Tomosu cloud and forget its scores (no more PRI is sent)
  %[1]s unlock-link [--open]             a one-time link that opens the console ready to make changes
  %[1]s keys create --name NAME          an access key for scripts, CI and installs (also: keys list, keys revoke ID)
  %[1]s runtime [--engine URL]           services a running engine sees in production
  %[1]s runtime --pdf <file> --service <name>  one service's runtime report as a PDF
  %[1]s digest [--since 7d] [--json]     summary of the agent's work: verdicts, drafts, patterns, reactions
  %[1]s rules propose [--min N]          turn often-accepted AI-suggested patterns into candidate rules (shadow)
  %[1]s rules contribute <id> --signoff "Name <email>" [--yes]   contribute one of your rules (shows what is sent first)

Pre-merge analysis (see docs/scan.md):
  %[1]s scan [flags] [path]              find reliability risks in code (text, json, sarif); with no path, scans the path in config.yaml
  %[1]s scan --diff origin/main          only lines changed in this branch
  %[1]s scan [path] --publish-badge [--badge-yes]   publish the repository's PRI as a public README badge (GitHub sign-in; in GitHub Actions, refresh it) (see docs/badge.md)
  %[1]s badge remove [path] [--repo owner/name]   take the PRI badge and its report down
  %[1]s index [--out file] [path]        build a code index (for CI and the running engine)
  %[1]s index push --to <store> <dir>     upload index packages to your bucket (CI)
  %[1]s index pull --from <store> --to <dir>  fetch new index packages (cron, air-gapped)
  %[1]s explain <finding-id> [path]      the full reasoning behind a finding (--engine URL to ask an engine)
  %[1]s fix accept <finding-id> [path]   write a finding's drop-in fix into your checkout (with a model configured, also a confirmed AI-drafted fix)
  %[1]s fix reject <finding-id> --reason <r>   dismiss a finding for this code
  %[1]s fix draft <finding-id> [path]    ask your own model for a fix where no template exists (off by default)
  %[1]s scan --github owner/name [--branch b] [--public]   scan a branch on GitHub through your app, or any public repository with --public (downloaded, scanned, deleted)
  %[1]s scan --pdf report.pdf [path | --github owner/name ...]   also write a PDF report: summary and charts, problem categories, pattern detectors, findings, recommended fixes, how the rules decide
  %[1]s fix accept --pr <finding-id>      open the fix as a pull request on GitHub as you, with auto-merge (needs login github)
  %[1]s fix prs [--refresh] [--json]      fix pull requests opened from Accept, and their status
  %[1]s fix timeline [<finding-id>]       each accepted fix on its way to production: merged, in the code, deployed, kept or reverted
  %[1]s graph [--engine URL | --index-dir D] [--focus id] [--format json|graphml|cypher]   the Production Context Graph: code and production connected
  %[1]s rules contribute finding:<id> [path]   turn a rejected finding into a contribution (shown in full; sent only with --yes)
  %[1]s publish --to github|gitlab|bitbucket --report results.json   post or update the PR/MR comment (and Bitbucket Code Insights) from CI

Runtime (see docs/runtime.md):
  %[1]s run [flags]                      receive OpenTelemetry, link it to code, serve the local UI

AI assistants (see docs/mcp.md):
  %[1]s mcp [--engine URL] [--scope read|write|admin] [--otlp]   everything the console and the CLI do, as MCP tools for Claude, Cursor, VS Code (the engine runs inside it unless --engine)
  %[1]s mcp install claude-code|claude-desktop|cursor|vscode [--engine URL]   add it to an assistant's settings
  %[1]s mcp --http ADDR --engine URL       the same tools over HTTP for a team; each request's bearer key goes to the engine

Rule delivery (online and air-gapped; see docs/air-gapped.md):
  %[1]s rules pull [flags]               download the latest bundle into an outbox
  %[1]s rules import [flags] <path>...   verify and install a bundle, set or folder
  %[1]s rules watch [flags]              install sets as they arrive in an inbox
  %[1]s rules status [--json]            show the installed bundle and last attempts
  %[1]s rules rollback                   make the previous bundle active again
  %[1]s ui [flags]                       local web UI (status, token-protected upload)
  %[1]s connect github [--org ORG]       create your own GitHub App in one click (sign-in and fix pull requests)
  %[1]s disconnect github                forget the GitHub App's keys on this engine
  %[1]s login github [--device]          sign in with GitHub for actions taken as you
  %[1]s logout                           sign out of GitHub on this machine
  %[1]s auth status [--json]             show the GitHub connection, who is signed in, and the engines this terminal is signed in to
  %[1]s signals show | export --out DIR   the learning signals the next upload holds, or write them to an outbox

GitHub App service (self-hosted; see docs/github-app-service.md):
  %[1]s app serve [flags]                receive the app's webhooks and give workflows a short-lived token for their own repository (OIDC)
  %[1]s app run [flags] [path]           in the app's GitHub Actions workflow: scan, check run, pull request comment, fix pull requests (see docs/github-app.md)

Everything the console does, on a running engine (--engine URL, or %[3]s; see docs/parity.md).
Sign this terminal in first to act as you (pull and merge requests as you, your branches):
  %[1]s login github|gitlab|bitbucket --engine URL [--no-browser]   sign this terminal in to the engine, like the console's sign-in
  %[1]s logout --engine URL               sign this terminal out of the engine
  %[1]s connect gitlab|bitbucket --client-id ID [--secret-file F] [--url URL]   connect your own GitLab or Bitbucket OAuth application
  %[1]s disconnect gitlab|bitbucket       disconnect it (everyone signed in with it is signed out)
  %[1]s integrations test github|gitlab|bitbucket   check a code host's connection
  %[1]s findings [--view V] [--repo R] [--origin O] [--severity S]   the Findings page
  %[1]s fix accept --pr <finding-id> --engine URL   Accept: the fix as a pull or merge request as you (GitHub, GitLab, Bitbucket)
  %[1]s fix accept-all|reject-all --repo R   Accept all / Reject all for one repository
  %[1]s fix pr --repo R                   one pull or merge request with the repository's accepted fixes
  %[1]s fix revert <finding-id>           open a pull request that takes an accepted fix out again (fix safety)
  %[1]s fix gate apply <gate-id> | fix gate use <finding-id> corrected|original   answer the CI/CD check
  %[1]s autofix plan --repo R|--service S [--apply]   Auto Fix: plan (and apply) for a repository or a service
  %[1]s autofix show|apply <plan-id> [--only IDS] [--skip IDS]   a plan, or Apply plan
  %[1]s scans start --github|--gitlab|--bitbucket owner/name [--branch B] [--public]   Pre-Merge: scan a branch on the engine
  %[1]s scans list | scans forget --id ID|--repo R [--branch B|--all-branches]   scanned branches, or remove them
  %[1]s settings list|get KEY|set KEY=VALUE...   the Settings page (set.* as on the page)
  %[1]s settings models [KEY=VALUE...]   Load models for a provider
  %[1]s settings restart                 Restart now
  %[1]s settings test-index-store [KEY=VALUE...]   check the code index storage
  %[1]s keys create|list|revoke --engine URL   access keys on a running engine
  %[1]s agent status                     the agent's schedule and today's model budget
  %[1]s agent ask <finding-id>            Ask Tomosu Agent now, whatever the schedule (the daily budget still applies)
  %[1]s agent schedule continuous|hourly|daily|every 6h|on-signal|manual [--min-severity S] [--signals R08,E02]   when the running engine's agent works
  %[1]s agent budget <requests-a-day> [--tokens N]   the daily model budget (0 = no cap; default 200)
  %[1]s ingest status|pause|resume        pause or resume taking in OpenTelemetry data (paused data is dropped and counted)
  %[1]s memory reset --engine URL --yes  the Memory page's Reset
  %[1]s rules catalog list|customize|test|save|rollback <rule-id>   Community Rules: one rule on the engine
  %[1]s rules contribute --all --engine URL   Auto Contribute: plan everything not yet sent (contrib apply sends it)
  %[1]s contrib list | contrib correct <finding-id> | contrib propose <pattern> | contrib apply <plan-id>   the Contributions page
  %[1]s cloud login [--provider google|github] | cloud sync | cloud backfill --repo R | cloud logout --engine URL   Tomosu cloud and the PRI
  %[1]s prorules [list] | prorules update   the Pro Rules page, and Update now
  %[1]s profile                          the Profile page: plan and accounts
  %[1]s dashboard                        the Dashboard's headline numbers (--json for everything)
  %[1]s tasks                            console work running in the background
  %[1]s dev registry [flags]             serve a folder of bundles as a local registry
  %[1]s dev practice-model [flags]       a stand-in model with recorded answers, to try model assist without a key
  %[1]s dev fake-github [flags]          a stand-in GitHub, to try Connect GitHub and sign-in without an organisation

Environment (every variable, and the older names still accepted: %[1]s config init --env):
`, b, brand.DisplayName, brand.Env("ENGINE")) + envHelp()
}

// envHelp is the Environment part of usage(): the variables people set most.
func envHelp() string {
	e := brand.Env
	rows := [][2]string{
		{e("CONFIG"), "config file (default ./config.yaml)"},
		{e("ENGINE"), "the running engine commands talk to (default http://" + defaultUIAddr + ")"},
		{e("UI_TOKEN"), "the start-up key: a fixed console key for scripts and CI (or --token-file)"},
		{e("DATA_DIR"), "engine data directory (default " + brand.ConfigDir + "/data)"},
		{e("RULES_DIR"), "rules directory (default ./rules)"},
		{e("TRUST"), "comma-separated trusted public key files"},
		{e("LICENSE_ID"), "license id (needed to accept Pro bundles)"},
		{e("LICENSE_TOKEN"), "license token for rules pull (or --license-file)"},
		{e("REGISTRY_URL"), "rules registry URL"},
		{e("LLM_ENABLED"), "true turns on model assist with your own model (off by default)"},
		{e("LLM_PROVIDER"), "anthropic, openai, gemini, ollama, openai-compatible, ... (docs/model-providers.md)"},
		{e("LLM_MODEL"), "model name, matching the provider"},
		{e("LLM_API_KEY"), "the provider's API key"},
		{e("LLM_BASE_URL"), "the provider's endpoint, when it is not the usual one"},
		{e("CLOUD_ENABLED"), "false sends nothing at all to " + brand.DisplayName + " cloud (as cloud off)"},
		{"DO_NOT_TRACK", "1 turns off the learning signals and identity sent without a sign-in"},
		{e("SIGNALS_ON_EXIT"), "0 stops scan from sending learning signals when it ends"},
	}
	w := 0
	for _, r := range rows {
		w = max(w, len(r[0]))
	}
	var b strings.Builder
	for _, r := range rows {
		fmt.Fprintf(&b, "  %-*s  %s\n", w, r[0], r[1])
	}
	b.WriteString("A .env file in the working directory fills in variables the environment does not set.\n")
	return b.String()
}

func run(args []string, out, errw io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(out, usage())
		return nil
	}
	// A config rejected by an earlier command in this process (tests) says
	// nothing about this one.
	setConfigRejected("")
	defer setConfigRejected("")
	if helpAsked(args[1:]) {
		return runHelp(args, out, errw)
	}
	return runCommand(args, out, errw)
}

func runCommand(args []string, out, errw io.Writer) error {
	// A .env file (./.env, or the file named by <PREFIX>ENV_FILE) fills in
	// variables the environment does not already set, except for the
	// commands in noDotEnv.
	if !skipsDotEnv(args) {
		if _, err := config.LoadDotEnv(""); err != nil {
			return codeError{code: exitScanError, msg: err.Error()}
		}
	}
	if countedCommands[args[0]] && !helpAsked(args[1:]) {
		countUse(commandDataDir(args[1:]), "cmd."+args[0])
	}
	switch args[0] {
	case "version":
		// One write: a reader that stops after the first line (grep -q) must not
		// break the pipe before the second.
		fmt.Fprint(out, versionLine()+"\n"+brand.Attribution+"\n")
		return nil
	case "rules":
		if len(args) < 2 {
			return usageError{usage()}
		}
		return runRules(args[1], args[2:], out, errw)
	case "run":
		return runEngine(args[1:], out, errw)
	case "mcp":
		return runMCP(args[1:], out, errw)
	case "scan":
		return runScan(args[1:], out, errw)
	case "badge":
		return runBadge(args[1:], out, errw)
	case "scans":
		return runScans(args[1:], out, errw)
	case "findings":
		return runFindings(args[1:], out, errw)
	case "autofix":
		return runAutofix(args[1:], out, errw)
	case "settings":
		return runSettings(args[1:], out, errw)
	case "integrations":
		return runIntegrations(args[1:], out, errw)
	case "prorules":
		return runProRules(args[1:], out, errw)
	case "profile":
		return runShow("profile", "/api/profile", args[1:], out)
	case "dashboard":
		return runShow("dashboard", "/api/dashboard", args[1:], out)
	case "tasks":
		return runShow("tasks", "/api/tasks", args[1:], out)
	case "index":
		return runIndex(args[1:], out, errw)
	case "config":
		return runConfig(args[1:], out, errw)
	case "explain":
		return runExplain(args[1:], out, errw)
	case "fix":
		return runFix(args[1:], out, errw)
	case "graph":
		return runGraph(args[1:], out, errw)
	case "ui":
		return runUI(args[1:], out, errw)
	case "agent":
		return runAgent(args[1:], out, errw)
	case "ingest":
		return runIngest(args[1:], out, errw)
	case "memory":
		return runMemory(args[1:], out, errw)
	case "purge":
		return runPurge(args[1:], out, errw)
	case "publish":
		return runPublish(args[1:], out, errw)
	case "digest":
		return runDigest(args[1:], out, errw)
	case "contrib":
		return runContrib(args[1:], out, errw)
	case "audit":
		return runAudit(args[1:], out, errw)
	case "unlock-link":
		return runUnlockLink(args[1:], out, errw)
	case "keys":
		return runKeys(args[1:], out, errw)
	case "cloud":
		return runCloud(args[1:], out, errw)
	case "signals":
		return signalsCmd(args[1:], out, errw)
	case "health":
		return runHealth(args[1:], out, errw)
	case "runtime":
		return runRuntime(args[1:], out, errw)
	case "connect":
		return runConnect(args[1:], out, errw)
	case "disconnect":
		return runDisconnect(args[1:], out, errw)
	case "login":
		return runLogin(args[1:], out, errw)
	case "logout":
		return runLogout(args[1:], out, errw)
	case "auth":
		return runAuth(args[1:], out, errw)
	case "app":
		return runApp(args[1:], out, errw)
	case "dev":
		if len(args) >= 2 && args[1] == "fake-github" {
			return devFakeGitHub(args[2:], out)
		}
		if len(args) >= 2 && args[1] == "practice-model" {
			return devPracticeModel(args[2:], out)
		}
		if len(args) < 2 || args[1] != "registry" {
			return usageError{usage()}
		}
		return devRegistry(args[2:], out)
	}
	return usageError{fmt.Sprintf("unknown command %q\n\n%s", args[0], usage())}
}

func rulesDir() string {
	if d := os.Getenv(brand.Env("RULES_DIR")); d != "" {
		return d
	}
	return "rules"
}

func pathsOrDefault(p []string) []string {
	if len(p) > 0 {
		return p
	}
	return []string{rulesDir()}
}

func runRules(sub string, args []string, out, errw io.Writer) error {
	ev, err := rules.NewEvaluator(rules.DefaultLimits)
	if err != nil {
		return err
	}
	switch sub {
	case "validate":
		set, err := rules.LoadPaths(pathsOrDefault(args)...)
		if err != nil {
			return err
		}
		ps := rules.Validate(set, ev)
		for _, p := range ps {
			fmt.Fprintln(errw, p)
		}
		st := rules.Summarize(set)
		fmt.Fprintf(out, "%d checks (%d pre-merge, %d runtime), %d implemented, %d scored\n",
			st.Total, st.PreMerge, st.Runtime, st.Implemented, st.Scored)
		if rules.HasErrors(ps) {
			return errors.New("validation failed")
		}
		return nil
	case "stats":
		set, err := rules.LoadPaths(pathsOrDefault(args)...)
		if err != nil {
			return err
		}
		st := rules.Summarize(set)
		fmt.Fprintf(out, "checks:        %d\npre-merge:     %d (%d paired with runtime)\nruntime:       %d\nimplemented:   %d\nscored:        %d\n",
			st.Total, st.PreMerge, st.PreMergePaired, st.Runtime, st.Implemented, st.Scored)
		fmt.Fprintf(out, "by status:     %v\nby tier:       %v\n", st.ByStatus, st.ByTier)
		return nil
	case "coverage":
		return rulesCoverage(args, out)
	case "test":
		dirs, err := ruletest.Discover(pathsOrDefault(args)...)
		if err != nil {
			return err
		}
		res, err := ruletest.Run(context.Background(), ev, dirs...)
		if err != nil {
			return err
		}
		failed := 0
		for _, r := range res {
			if !r.OK() {
				failed++
				fmt.Fprintln(out, r)
			}
		}
		fmt.Fprintf(out, "%d checks, %d examples, %d failed\n", len(dirs), len(res), failed)
		// The facts contract: no rule may read a fact its languages never
		// give its target, on any branch of its condition.
		problems, refs, err := rulesContract(pathsOrDefault(args), dirs)
		if err != nil {
			return err
		}
		for _, p := range problems {
			fmt.Fprintln(out, "FAIL facts", p)
		}
		fmt.Fprintf(out, "facts contract: %d fact references, %d never given\n", refs, len(problems))
		if failed > 0 {
			return errors.New("rule tests failed")
		}
		if len(problems) > 0 {
			return errors.New("rules read facts the indexer never gives")
		}
		return nil
	case "facts":
		return rulesFacts(args, out)
	case "eval":
		return rulesEval(args, out)
	case "create":
		return rulesCreate(args, out, errw)
	case "try":
		// rules try <check-dir> <path>: run one rule (or a folder of rules)
		// on your own code, as a scan with only those rules.
		if len(args) < 2 {
			return usageError{"usage: rules try <check-dir> <path> [scan flags]"}
		}
		return runScan(append([]string{args[1], "--rules", args[0], "--include-tests", "--report-shadow"}, args[2:]...), out, errw)
	case "propose":
		return rulesPropose(args, out, errw)
	case "contribute":
		return rulesContribute(args, out, errw)
	case "catalog":
		return runRulesCatalog(args, out, errw)
	case "new":
		return rulesNew(args, out)
	case "bundle":
		return rulesBundle(args, out)
	case "verify":
		return rulesVerify(args, out)
	case "pull":
		return rulesPull(args, out)
	case "import":
		return rulesImport(args, out)
	case "watch":
		return rulesWatch(args, out, errw)
	case "status":
		return rulesStatus(args, out)
	case "rollback":
		return rulesRollback(args, out)
	}
	return usageError{fmt.Sprintf("unknown rules command %q\n\n%s", sub, usage())}
}

func rulesNew(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("rules new", flag.ContinueOnError)
	kind := fs.String("kind", "pre-merge", "pre-merge or runtime")
	dir := fs.String("dir", ".", "parent directory")
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return usageError{"usage: rules new <id> [--kind pre-merge|runtime] [--dir path]"}
	}
	id := args[0]
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	cat, _, _ := strings.Cut(id, ".")
	target := "call"
	if *kind == "runtime" {
		target = "window"
	}
	root := filepath.Join(*dir, id)
	for _, d := range []string{"tests/positive", "tests/negative"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			return err
		}
	}
	tmpl := fmt.Sprintf(`checks:
  - id: %s
    category: "%s"
    kind: %s
    name: TODO short name
    status: candidate
    pairs_with: []   # runtime signal ids that show this failure in production
    detect:
      analyzer: cel
      target: %s
      condition: >-
        false
    risk: TODO what goes wrong in production
    prevents: TODO the failure this prevents
    remediation:
      summary: TODO the fix
      behavior_note: ""
`, id, cat, *kind, target)
	p := filepath.Join(root, "check.yaml")
	if _, err := os.Stat(p); err == nil {
		return fmt.Errorf("%s already exists", p)
	}
	if err := os.WriteFile(p, []byte(tmpl), 0o644); err != nil {
		return err
	}
	if *kind != "runtime" {
		examples := map[string]string{
			"positive": "# Code the check must flag. Mark every flagged line with a trailing comment:\n" +
				"def example():\n    risky_call()  # expect-finding\n",
			"negative": "# Similar code the check must NOT flag.\ndef example():\n    safe_call()\n",
		}
		for sub, body := range examples {
			if err := os.WriteFile(filepath.Join(root, "tests", sub, "example.py"), []byte(body), 0o644); err != nil {
				return err
			}
		}
	}
	fmt.Fprintf(out, "created %s\nadd examples under %s and %s, then run: %s rules test %s\n",
		p, filepath.Join(root, "tests", "positive"), filepath.Join(root, "tests", "negative"), brand.BinaryName, root)
	return nil
}

func rulesBundle(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("rules bundle", flag.ContinueOnError)
	src := fs.String("rules", rulesDir(), "rules directory")
	ch := fs.String("channel", "dev", "community, pro or dev")
	ver := fs.String("version", "", "bundle version (required)")
	prev := fs.String("previous", "", "previous bundle version, for rollback")
	key := fs.String("key", ".dev-keys/signing.json", "signing key file")
	dst := fs.String("out", "", "output file (default dist/rules-<channel>-<version>.json)")
	disabled := fs.String("disable", "", "comma-separated check ids to switch off fleet-wide")
	lic := fs.String("license-id", "", "license id (pro only)")
	exp := fs.String("expires", "", "license expiry, RFC3339 (pro only)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	set, err := rules.LoadPaths(*src)
	if err != nil {
		return err
	}
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	if ps := rules.Validate(set, ev); rules.HasErrors(ps) {
		return fmt.Errorf("refusing to bundle: %d validation errors (run rules validate)", len(ps))
	}
	o := bundle.BuildOptions{Channel: bundle.Channel(*ch), Version: *ver, Previous: *prev, CreatedAt: time.Now()}
	if *disabled != "" {
		o.Disabled = strings.Split(*disabled, ",")
	}
	if *lic != "" {
		t, err := time.Parse(time.RFC3339, *exp)
		if err != nil {
			return fmt.Errorf("--expires: %w", err)
		}
		o.License = &bundle.LicenseBinding{LicenseID: *lic, ExpiresAt: t}
	}
	b, err := bundle.Build(set, o)
	if err != nil {
		return err
	}
	signer, err := bundle.LoadSigner(*key)
	if err != nil {
		return fmt.Errorf("signing key: %w (run: make dev-keys)", err)
	}
	data, err := b.Encode()
	if err != nil {
		return err
	}
	sig, err := bundle.Sign(signer, data)
	if err != nil {
		return err
	}
	if *dst == "" {
		*dst = filepath.Join("dist", fmt.Sprintf("rules-%s-%s.json", *ch, *ver))
	}
	if err := os.MkdirAll(filepath.Dir(*dst), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(*dst, data, 0o644); err != nil {
		return err
	}
	if err := bundle.WriteJSON(*dst+".sig", sig, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "wrote %s (%d checks, channel %s, key %s)\n", *dst, len(b.Checks), *ch, sig.KeyID)
	return nil
}

func rulesVerify(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("rules verify", flag.ContinueOnError)
	pub := fs.String("pubkey", ".dev-keys/signing.pub.json", "comma-separated trusted public key files")
	lic := fs.String("license-id", "", "license id, for pro bundles")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return usageError{"usage: rules verify [--pubkey files] [--license-id id] <bundle>"}
	}
	kr, err := bundle.LoadKeyring(strings.Split(*pub, ",")...)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	sig, err := bundle.ReadSignature(fs.Arg(0) + ".sig")
	if err != nil {
		return err
	}
	b, err := bundle.VerifyAndDecode(kr, data, sig, *lic, time.Now())
	if err != nil {
		return err
	}
	m := b.Manifest
	fmt.Fprintf(out, "OK: %s channel %s version %s, %d checks, signed by %s\n", fs.Arg(0), m.Channel, m.Version, m.Checks, sig.KeyID)
	return nil
}

func keysGenerate(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("keys generate", flag.ContinueOnError)
	dir := fs.String("out", ".dev-keys", "output directory")
	force := fs.Bool("force", false, "overwrite existing keys")
	if err := fs.Parse(args); err != nil {
		return err
	}
	priv := filepath.Join(*dir, "signing.json")
	if _, err := os.Stat(priv); err == nil && !*force {
		fmt.Fprintf(out, "%s exists; keeping it (use --force to replace)\n", priv)
		return nil
	}
	k, err := bundle.GenerateKey()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		return err
	}
	if err := bundle.WriteJSON(priv, k, 0o600); err != nil {
		return err
	}
	pk := *k
	pk.PrivateKey = ""
	if err := bundle.WriteJSON(filepath.Join(*dir, "signing.pub.json"), pk, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "development key %s written to %s (never commit this directory)\n", k.KeyID, *dir)
	return nil
}

// noDotEnv are the commands, by command path ("app run"), that never read a
// .env file. app run: its working folder is a pull request's code, which
// must not pick the addresses it sends to (or the tokens it sends them).
var noDotEnv = map[string]bool{"app run": true}

// skipsDotEnv says whether the command args name is in noDotEnv, by its
// first word or its first two.
func skipsDotEnv(args []string) bool {
	return noDotEnv[args[0]] || (len(args) > 1 && noDotEnv[args[0]+" "+args[1]])
}

// countedCommands are the commands the learning signals count (by name
// only, never their arguments).
var countedCommands = map[string]bool{"rules": true, "run": true, "scan": true, "index": true, "config": true, "explain": true,
	"fix": true, "graph": true, "ui": true, "memory": true, "publish": true, "digest": true, "contrib": true, "audit": true,
	"unlock-link": true, "keys": true, "cloud": true, "signals": true, "health": true, "runtime": true, "connect": true,
	"disconnect": true, "login": true, "logout": true, "auth": true}

// commandDataDir is the data folder a command will use: --data-dir when it
// is given, else the environment or the default (as engineFlags.dir).
func commandDataDir(args []string) string {
	dir := ""
	for i, a := range args {
		switch {
		case a == "--data-dir" || a == "-data-dir":
			if i+1 < len(args) {
				dir = args[i+1]
			}
		case strings.HasPrefix(a, "--data-dir="):
			dir = strings.TrimPrefix(a, "--data-dir=")
		case strings.HasPrefix(a, "-data-dir="):
			dir = strings.TrimPrefix(a, "-data-dir=")
		}
	}
	return expandHome(firstNonEmpty(dir, os.Getenv(brand.Env("DATA_DIR")), brand.ConfigDir+"/data"))
}
