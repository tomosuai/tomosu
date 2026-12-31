// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/mcp"
)

// toolSpec is one MCP tool: what it is, what it may do, which commands and
// console features it covers (parity tests read these), and how it runs.
type toolSpec struct {
	name, title, desc string
	scope             string // read, write or admin: the least a key needs
	readOnly          bool
	// destructive says whether this call changes code, data or settings;
	// such calls are confirmed by the person first.
	destructive func(a targs) string
	covers      []string // commands, as in the help, without the binary name
	features    []string // rows of docs/parity.md
	params      []tparam
	run         func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error)
}

type tparam struct {
	name, typ, desc string
	enum            []string
	required        bool
}

// targs are a call's arguments.
type targs map[string]any

func (a targs) s(k string) string { v, _ := a[k].(string); return strings.TrimSpace(v) }
func (a targs) b(k string) bool   { v, _ := a[k].(bool); return v }
func (a targs) n(k string) int    { v, _ := a[k].(float64); return int(v) }

// list reads an array of strings, or one comma-separated string.
func (a targs) list(k string) []string {
	var out []string
	switch v := a[k].(type) {
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case string:
		for _, s := range strings.Split(v, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func p(name, typ, desc string) tparam { return tparam{name: name, typ: typ, desc: desc} }
func req(name, typ, desc string) tparam {
	return tparam{name: name, typ: typ, desc: desc, required: true}
}
func enum(name, desc string, vals ...string) tparam {
	return tparam{name: name, typ: "string", desc: desc, enum: vals}
}
func action(desc string, vals ...string) tparam {
	t := enum("action", desc, vals...)
	t.required = true
	return t
}

// always marks every call of a tool as a change, with this question.
func always(q string) func(targs) string { return func(targs) string { return q } }

// on marks some actions of a tool as changes.
func on(qs map[string]string) func(targs) string {
	return func(a targs) string { return qs[a.s("action")] }
}

const outputLimit = 120_000

// leftOut are commands with no MCP tool, and why (docs/mcp.md).
var mcpLeftOut = map[string]string{
	"run":                                 "the MCP server is itself a running engine; `run` stays the way to start a team engine",
	"ui":                                  "the MCP server is itself a running engine",
	"rules watch":                         "runs until stopped, and a tool must return",
	"dev":                                 "tools for the engine's own developers",
	"keys generate":                       "development signing keys, for building the engine",
	"rules bundle":                        "builds and signs rule bundles with the maintainers' keys",
	"rules verify":                        "part of building rule bundles; rule_bundles imports and checks them",
	"mcp":                                 "this server",
	"app":                                 "the GitHub App service runs until stopped, on a server; a tool must return",
	"app run":                             "runs only inside the GitHub App's own workflow in GitHub Actions, with that run's identity; an assistant uses scan, explain and fix",
	"memory show":                         "covered by memory stats; show prints raw model memory, kept to the terminal",
	"config init --env":                   "writes a file of every environment variable, for people setting up a server",
	"rules contribute --all --engine URL": "covered by contribute action plan",
	"badge":                               "publishing a repository's score in public needs its maintainer's own GitHub sign-in in a browser, never an assistant",
	"badge remove":                        "taking a public badge down needs its maintainer's own GitHub sign-in in a browser, never an assistant",
}

// mcpTools is every tool.
func mcpTools() []toolSpec {
	return []toolSpec{
		// --- set up and connect ---
		{
			name: "health", title: "Setup health", scope: "read", readOnly: true,
			desc:     "What is set up and what is missing (code index, OpenTelemetry, service.version, sign-in), each with the exact fix, plus the engine's version. Start here.",
			covers:   []string{"health", "version"},
			features: []string{"Setup health"},
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				r, err := e.cmd(ctx, opts{json: true}, "health")
				if r != nil {
					r.Text = versionLine() + "\n" + r.Text
					if e.embedded != nil {
						r.Text += fmt.Sprintf("\n\nThe engine runs inside this MCP server; its data is in %s.", e.dataDir())
					}
				}
				return r, err
			},
		},
		{
			name: "connect_code", title: "Connect a local folder", scope: "write",
			desc:   "Index a folder on this computer (default: the current folder) so production signals link to its code and its findings show everywhere. Code stays on this computer. For a repository on GitHub, GitLab or Bitbucket, use connect_code_host then scan.",
			covers: []string{"index"}, features: []string{"Code indexes"},
			params: []tparam{p("path", "string", "folder to index (default: the current folder)"),
				p("repo", "string", "repository name to record (default: the git origin)"),
				p("services", "array", "service.name values built from this code, when they differ from the folder name"),
				p("version", "string", "release label this code is deployed as, when service.version is not the git commit")},
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				ixDir := e.indexDir(ctx)
				if ixDir == "" {
					return nil, fmt.Errorf("the engine at %s is on another computer: build the index in CI and deliver it with the index tool (push), or connect the repository with connect_code_host", e.base)
				}
				path := firstNonEmpty(a.s("path"), ".")
				abs, _ := filepath.Abs(path)
				args := []string{"index", "--pack", "--out", ixDir}
				if r := a.s("repo"); r != "" {
					args = append(args, "--repo", r)
				}
				if v := a.s("version"); v != "" {
					args = append(args, "--version", v)
				}
				for _, s := range a.list("services") {
					args = append(args, "--service", s)
				}
				r, err := e.cmd(ctx, opts{}, append(args, abs)...)
				if r != nil && err == nil {
					r.Text += "\n\nThe engine loads new indexes within 15 seconds. Next: scan this folder, or set up OpenTelemetry with otel_setup."
				}
				return r, err
			},
		},
		{
			name: "otel_setup", title: "Set up OpenTelemetry", scope: "write",
			desc:   "How to send this service's OpenTelemetry to the engine: endpoint, environment variables, and a Collector exporter that never slows the pipeline. With receive: true, the engine inside this server starts listening on localhost 4317 and 4318.",
			params: []tparam{p("service", "string", "service.name to use"), enum("language", "the service's language", "go", "python", "node", "java", "dotnet", "other"), p("collector", "boolean", "the service already sends to an OpenTelemetry Collector"), p("receive", "boolean", "start receiving OpenTelemetry on localhost now (engine inside this server only)")},
			destructive: func(a targs) string {
				if a.b("receive") {
					return "Restart the engine inside the MCP server so it listens for OpenTelemetry on localhost ports 4317 and 4318?"
				}
				return ""
			},
			run: runOTelSetup,
		},
		{
			name: "otel_verify", title: "Is OpenTelemetry arriving", scope: "read", readOnly: true,
			desc: "Whether production data is arriving, per service: requests, errors, versions, and what is missing (service.version, environment, trace ids in logs).",
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				var b strings.Builder
				var st map[string]any
				if err := e.api(ctx, "/api/runtime/status", &st); err == nil {
					j, _ := json.MarshalIndent(st, "", "  ")
					b.WriteString("Runtime status:\n" + string(j) + "\n\n")
				}
				r, err := e.cmd(ctx, opts{json: true}, "runtime")
				if err != nil {
					return nil, err
				}
				b.WriteString("Services:\n" + r.Text)
				if e.datadog != nil {
					b.WriteString("\n\nDatadog: " + e.datadog.status())
				}
				return &mcp.Result{Text: b.String(), Structured: r.Structured}, nil
			},
		},
		{
			name: "connect_datadog", title: "Read production data from Datadog", scope: "write",
			desc: "Read recent traces and logs from Datadog with a read-only API key and application key, and run Tomosu's production rules on them on this computer. Data goes from Datadog to this computer only. Keys can also come from DD_API_KEY and DD_APP_KEY.",
			params: []tparam{action("connect, status or disconnect", "connect", "status", "disconnect"),
				p("api_key", "string", "Datadog API key (default: DD_API_KEY)"), p("app_key", "string", "Datadog application key with read scopes (default: DD_APP_KEY)"),
				p("site", "string", "Datadog site, such as datadoghq.com, us3.datadoghq.com, datadoghq.eu (default: DD_SITE or datadoghq.com)"),
				p("services", "array", "only these Datadog services (default: all)"), p("env", "string", "only this Datadog env, such as prod"),
				p("lookback_minutes", "integer", "how far back to read at first (default 60, at most 1440)")},
			destructive: on(map[string]string{"connect": "Read traces and logs from Datadog with these keys and keep reading every minute while the MCP server runs?"}),
			run:         runConnectDatadog,
		},
		{
			name: "connect_code_host", title: "Connect a code host", scope: "admin",
			desc:     "Connect GitHub (your own GitHub App, in one click), or GitLab or Bitbucket (your own OAuth application); test or remove a connection. Connecting GitHub opens a browser on this computer.",
			covers:   []string{"connect github", "connect gitlab|bitbucket --client-id ID", "disconnect github", "disconnect gitlab|bitbucket", "integrations test github|gitlab|bitbucket"},
			features: []string{"Connect GitHub", "Connect GitLab or Bitbucket", "Test a code host's connection"},
			params: []tparam{action("connect, test or disconnect", "connect", "test", "disconnect"), {name: "host", typ: "string", enum: []string{"github", "gitlab", "bitbucket"}, required: true, desc: "the code host"},
				p("org", "string", "github: the organisation that owns the repositories"), p("client_id", "string", "gitlab, bitbucket: the OAuth application's client id"),
				p("secret_file", "string", "gitlab, bitbucket: a file holding the application secret (never pass the secret itself)"), p("url", "string", "self-managed GitLab: its address")},
			destructive: on(map[string]string{"connect": "Connect this code host to the engine?", "disconnect": "Disconnect this code host? Everyone signed in with it is signed out."}),
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				host := a.s("host")
				switch a.s("action") {
				case "test":
					return e.cmd(ctx, opts{}, "integrations", "test", host)
				case "disconnect":
					return e.cmd(ctx, opts{}, "disconnect", host)
				}
				args := []string{"connect", host}
				if host == "github" {
					if o := a.s("org"); o != "" {
						args = append(args, "--org", o)
					}
					return e.cmd(ctx, opts{}, append(args, "--console", e.base)...)
				}
				if a.s("client_id") == "" || a.s("secret_file") == "" {
					return nil, fmt.Errorf("%s needs client_id and secret_file (a file holding the secret, so it never passes through the conversation)", host)
				}
				args = append(args, "--client-id", a.s("client_id"), "--secret-file", a.s("secret_file"))
				if u := a.s("url"); u != "" {
					args = append(args, "--url", u)
				}
				return e.cmd(ctx, opts{}, args...)
			},
		},
		{
			name: "sign_in", title: "Sign in", scope: "read",
			desc:     "Sign in with GitHub, GitLab or Bitbucket so pull requests are opened as you and your branches can be scanned; sign out; or see who is signed in. Signing in opens a browser on this computer.",
			covers:   []string{"login github", "login github|gitlab|bitbucket --engine URL", "logout --engine URL", "auth status"},
			features: []string{"Sign in with GitHub", "Who is signed in", "Sign this terminal in to a running engine (acts as you)"},
			params:   []tparam{action("login, logout or status", "login", "logout", "status"), enum("host", "code host for login (default github)", "github", "gitlab", "bitbucket"), p("device", "boolean", "sign in with a code on another device")},
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				switch a.s("action") {
				case "status":
					return e.cmd(ctx, opts{json: true}, "auth", "status")
				case "logout":
					return e.cmd(ctx, opts{}, "logout", "--engine", e.base)
				}
				args := []string{"login", firstNonEmpty(a.s("host"), "github"), "--engine", e.base}
				if a.b("device") {
					args = append(args, "--device")
				}
				return e.cmd(ctx, opts{progress: c}, args...)
			},
		},
		{
			name: "ingest", title: "OpenTelemetry intake", scope: "admin",
			desc:        "Pause, resume or check taking in OpenTelemetry data. Data that arrives while paused is dropped and counted; senders are never slowed.",
			covers:      []string{"ingest status|pause|resume"},
			features:    []string{"Pause taking in OpenTelemetry data"},
			params:      []tparam{action("status, pause or resume", "status", "pause", "resume")},
			destructive: on(map[string]string{"pause": "Pause taking in OpenTelemetry? Data that arrives while paused is dropped."}),
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				return e.cmd(ctx, opts{json: true}, "ingest", a.s("action"))
			},
		},
		{
			name: "index", title: "Code indexes in storage", scope: "write",
			desc:        "Upload code index packages to your own storage (as CI does), or fetch new ones (air-gapped installs).",
			covers:      []string{"index push --to <store> <dir>", "index pull --from <store> --to <dir>"},
			params:      []tparam{action("push or pull", "push", "pull"), req("store", "string", "s3://, gs://, azblob:// or a folder"), req("dir", "string", "the local folder of packages")},
			destructive: on(map[string]string{"push": "Upload these code index packages to the storage?"}),
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				if a.s("action") == "push" {
					return e.cmd(ctx, opts{}, "index", "push", "--to", a.s("store"), a.s("dir"))
				}
				return e.cmd(ctx, opts{}, "index", "pull", "--from", a.s("store"), "--to", a.s("dir"))
			},
		},
		{
			name: "publish", title: "Comment on a pull request", scope: "write",
			desc:        "Post or update the pull or merge request comment (and Bitbucket Code Insights) from a scan's JSON report, as CI does.",
			covers:      []string{"publish --to github|gitlab|bitbucket --report results.json"},
			features:    []string{"Code hosts: comments and reports"},
			params:      []tparam{{name: "to", typ: "string", enum: []string{"github", "gitlab", "bitbucket"}, required: true, desc: "the code host"}, req("report", "string", "the scan's JSON report file")},
			destructive: always("Post this scan's results as a comment on the pull request?"),
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				return e.cmd(ctx, opts{}, "publish", "--to", a.s("to"), "--report", a.s("report"))
			},
		},

		// --- scan ---
		{
			name: "scan", title: "Scan for reliability risks", scope: "write",
			desc:     "Pre-merge scan of a local folder (default: the current folder), a branch on GitHub, GitLab or Bitbucket, or any public GitHub repository. Findings seen in production are labelled Pre-merge + Runtime. Returns a summary and the most important findings.",
			covers:   []string{"scan", "scan --diff origin/main", "scan --github owner/name", "scans start --github|--gitlab|--bitbucket"},
			features: []string{"Pre-merge scan", "Pre-Merge: scan a branch on GitHub", "Scan a public repository", "Pre-Merge: scan a branch on GitHub, GitLab or Bitbucket, on the engine"},
			params: []tparam{p("path", "string", "local folder (default: the current folder)"), p("repo", "string", "owner/name on a code host, instead of a folder"),
				enum("host", "code host for repo (default github)", "github", "gitlab", "bitbucket"), p("branch", "string", "branch to scan (default: the default branch)"),
				p("public", "boolean", "a public GitHub repository, read without sign-in"), p("on_engine", "boolean", "run the branch scan on the engine as you, and keep it in Scanned branches"),
				p("diff", "string", "local folder: only lines changed since the merge base with this git ref, such as origin/main"),
				p("include_tests", "boolean", "also report findings in test files"), enum("min_severity", "only this severity and above", "Critical", "High", "Low"),
				p("limit", "integer", "findings to list (default 40)")},
			run: runScanTool,
		},
		{
			name: "scans", title: "Scanned branches", scope: "write",
			desc:        "List the branches scanned on the engine, or forget some.",
			covers:      []string{"scans list | scans forget"},
			features:    []string{"Scanned branches: list and remove"},
			params:      []tparam{action("list or forget", "list", "forget"), p("id", "string", "forget: one scan by id"), p("repo", "string", "forget: a repository"), p("branch", "string", "forget: one branch of repo"), p("all_branches", "boolean", "forget: every branch of repo")},
			destructive: on(map[string]string{"forget": "Remove these scanned branches and their findings from the engine?"}),
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				if a.s("action") == "list" {
					return e.cmd(ctx, opts{json: true}, "scans", "list")
				}
				args := []string{"scans", "forget"}
				switch {
				case a.s("id") != "":
					args = append(args, "--id", a.s("id"))
				case a.s("repo") != "":
					args = append(args, "--repo", a.s("repo"))
					if a.b("all_branches") {
						args = append(args, "--all-branches")
					} else if a.s("branch") != "" {
						args = append(args, "--branch", a.s("branch"))
					}
				default:
					return nil, fmt.Errorf("forget needs id, or repo with branch or all_branches")
				}
				return e.cmd(ctx, opts{}, args...)
			},
		},
		{
			name: "report", title: "PDF report", scope: "read",
			desc:     "Write a PDF report: of a scan (summary, charts, categories, findings, recommended fixes), or of one service in production (traffic, versions, every recommendation with its evidence). Returns the file's path. Pro detection logic is never included.",
			covers:   []string{"scan --pdf report.pdf", "runtime --pdf <file> --service <name>"},
			features: []string{"PDF report of a scan", "PDF report of a service in production"},
			params: []tparam{{name: "kind", typ: "string", enum: []string{"scan", "runtime"}, required: true, desc: "scan or runtime"}, p("path", "string", "scan: local folder"), p("repo", "string", "scan: owner/name on GitHub"),
				p("branch", "string", "scan: branch"), p("public", "boolean", "scan: a public repository"), p("service", "string", "runtime: the service"), p("out", "string", "where to write the PDF (default: a reports folder in the engine's data folder)")},
			run: runReportTool,
		},

		// --- findings and fixes ---
		{
			name: "findings", title: "Findings", scope: "read", readOnly: true,
			desc:     "The Findings page: code and production problems together, each with its origin (pre-merge, runtime or both), severity and fix. Filter to keep it short.",
			covers:   []string{"findings"},
			features: []string{"Findings list"},
			params:   []tparam{enum("view", "which list", "all", "pre-merge", "runtime", "both", "accepted", "rejected"), p("repo", "string", "one repository"), enum("origin", "where it was found", "pre-merge", "runtime", "pre-merge+runtime"), enum("severity", "one severity", "Critical", "High", "Low")},
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				args := []string{"findings"}
				for _, f := range []string{"view", "repo", "origin", "severity"} {
					if v := a.s(f); v != "" {
						args = append(args, "--"+f, v)
					}
				}
				return e.cmd(ctx, opts{json: true}, args...)
			},
		},
		{
			name: "finding", title: "One finding", scope: "read", readOnly: true,
			desc:     "One finding in full: the evidence, the step-by-step reasoning, the fix and its patch.",
			covers:   []string{"explain <finding-id>"},
			features: []string{"Findings and reasoning"},
			params:   []tparam{req("id", "string", "the finding id"), p("path", "string", "a local folder the finding came from (a local scan), when the engine does not know it")},
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				r, err := e.cmd(ctx, opts{json: true, engine: true}, "explain", a.s("id"))
				if err != nil && !e.http && strings.Contains(err.Error(), "404") {
					// Found by a scan of a folder the engine has no index of:
					// explain it from the folder, as the terminal does.
					return e.cmd(ctx, opts{json: true}, "explain", a.s("id"), firstNonEmpty(a.s("path"), "."))
				}
				if err != nil {
					return nil, err
				}
				var patch map[string]any
				if e.api(ctx, "/api/findings/"+urlPath(a.s("id"))+"/patch", &patch) == nil && len(patch) > 0 {
					j, _ := json.MarshalIndent(patch, "", "  ")
					r.Text += "\n\nPatch:\n" + string(j)
				}
				return r, nil
			},
		},
		{
			name: "fix", title: "Act on a finding", scope: "write",
			desc: "Accept (write the drop-in fix, or open it as a pull request), reject with a reason, accept or reject all for a repository, open one pull request for accepted fixes, revert an accepted fix, or answer the CI/CD check. Every change is confirmed by the person first.",
			covers: []string{"fix accept <finding-id>", "fix reject <finding-id> --reason <r>", "fix accept --pr <finding-id>", "fix accept-all|reject-all --repo R",
				"fix pr --repo R", "fix revert <finding-id>", "fix gate apply <gate-id>", "fix gate use <finding-id> corrected|original"},
			features: []string{"Accept and Reject", "Fix pull request on Accept", "Accept all and Reject all", "One pull or merge request for accepted fixes", "Revert an accepted fix", "Answer the CI/CD check"},
			params: []tparam{action("what to do", "accept", "reject", "accept_all", "reject_all", "pr", "revert", "gate_apply", "gate_use"),
				p("id", "string", "the finding id (gate_apply: the gate id)"), p("repo", "string", "accept_all, reject_all, pr: the repository"),
				p("reason", "string", "reject: why (it teaches the rule)"), p("pull_request", "boolean", "accept: open the fix as a pull request as you"),
				p("path", "string", "accept: write the fix into this local checkout instead of the engine's"), enum("use", "gate_use: which fix", "corrected", "original")},
			destructive: func(a targs) string {
				id, repo := a.s("id"), a.s("repo")
				return map[string]string{
					"accept":     map[bool]string{true: "Open a pull request with the fix for finding " + id + "?", false: "Write the fix for finding " + id + " into the code?"}[a.b("pull_request")],
					"reject":     "Reject finding " + id + "?",
					"accept_all": "Accept every finding in " + repo + " and open one pull request with the fixes?",
					"reject_all": "Reject every finding in " + repo + "?",
					"pr":         "Open one pull request with the accepted fixes in " + repo + "?",
					"revert":     "Open a pull request that takes the fix for finding " + id + " out again?",
					"gate_apply": "Apply the CI/CD check's answer " + id + "?",
					"gate_use":   "Use the " + a.s("use") + " fix for finding " + id + "?",
				}[a.s("action")]
			},
			run: runFixTool,
		},
		{
			name: "fix_draft", title: "Draft a fix with your model", scope: "write",
			desc:     "Ask your own model (configured in settings; off by default) to draft a fix where no drop-in fix exists. Shows the draft; nothing is written.",
			covers:   []string{"fix draft <finding-id>"},
			features: []string{"AI-drafted fix with your own model"},
			params:   []tparam{req("id", "string", "the finding id"), p("path", "string", "local checkout (default: the current folder)"), p("force", "boolean", "draft even when a drop-in fix exists")},
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				args := []string{"fix", "draft", a.s("id")}
				if a.b("force") {
					args = append(args, "--force")
				}
				return e.cmd(ctx, opts{}, append(args, firstNonEmpty(a.s("path"), "."))...)
			},
		},
		{
			name: "autofix", title: "Auto Fix", scope: "write",
			desc:        "Plan fixes for a repository or a service (nothing changes), show a plan, or apply it.",
			covers:      []string{"autofix plan --repo R|--service S", "autofix show|apply <plan-id>"},
			features:    []string{"Auto Fix plan", "Auto Fix: show or apply a plan"},
			params:      []tparam{action("plan, show or apply", "plan", "show", "apply"), p("repo", "string", "plan: a repository"), p("service", "string", "plan: a service"), p("plan_id", "string", "show, apply: the plan"), p("only", "array", "apply: only these finding ids"), p("skip", "array", "apply: leave these finding ids out")},
			destructive: on(map[string]string{"apply": "Apply this Auto Fix plan?"}),
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				switch a.s("action") {
				case "plan":
					args := []string{"autofix", "plan"}
					if a.s("repo") != "" {
						args = append(args, "--repo", a.s("repo"))
					}
					if a.s("service") != "" {
						args = append(args, "--service", a.s("service"))
					}
					return e.cmd(ctx, opts{json: true}, args...)
				case "show":
					return e.cmd(ctx, opts{json: true}, "autofix", "show", a.s("plan_id"))
				}
				args := []string{"autofix", "apply", a.s("plan_id")}
				if l := a.list("only"); len(l) > 0 {
					args = append(args, "--only", strings.Join(l, ","))
				}
				if l := a.list("skip"); len(l) > 0 {
					args = append(args, "--skip", strings.Join(l, ","))
				}
				return e.cmd(ctx, opts{}, args...)
			},
		},
		{
			name: "fix_prs", title: "Fix pull requests", scope: "read", readOnly: true,
			desc:     "Fix pull requests opened from Accept, and their status: opened, merged, open, closed, time to merge.",
			covers:   []string{"fix prs"},
			features: []string{"Fix pull requests and their status"},
			params:   []tparam{p("refresh", "boolean", "ask the code host for the latest status first")},
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				args := []string{"fix", "prs"}
				if a.b("refresh") {
					args = append(args, "--refresh")
				}
				return e.cmd(ctx, opts{json: true, engine: true}, args...)
			},
		},
		{
			name: "fix_timeline", title: "Fix safety timeline", scope: "read", readOnly: true,
			desc:     "Each accepted fix on its way to production: merged, in the code, deployed, kept or reverted.",
			covers:   []string{"fix timeline"},
			features: []string{"Fix safety timeline"},
			params:   []tparam{p("id", "string", "one finding (default: all)")},
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				args := []string{"fix", "timeline"}
				if a.s("id") != "" {
					args = append(args, a.s("id"))
				}
				return e.cmd(ctx, opts{json: true, engine: true}, args...)
			},
		},

		// --- production ---
		{
			name: "services", title: "Production services", scope: "read", readOnly: true,
			desc:     "Every service the engine sees in production, with requests, error rate, p95, versions and how much is linked to code.",
			covers:   []string{"runtime"},
			features: []string{"Production services"},
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				return e.cmd(ctx, opts{json: true}, "runtime")
			},
		},
		{
			name: "service", title: "One service", scope: "read", readOnly: true,
			desc:   "One service in production: what to fix, its signals with evidence, endpoints, versions and the code they run.",
			params: []tparam{req("id", "string", "the service id or name, as services lists it")},
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				var svc, rf map[string]any
				if err := e.api(ctx, "/api/runtime/services/"+urlPath(a.s("id")), &svc); err != nil {
					return nil, err
				}
				_ = e.api(ctx, "/api/runtime/findings?status=active", &rf)
				out := map[string]any{"service": svc}
				if fs, ok := rf["findings"].([]any); ok {
					var mine []any
					for _, f := range fs {
						if strings.Contains(fmt.Sprint(f), a.s("id")) {
							mine = append(mine, f)
						}
					}
					out["runtime_findings"] = mine
				}
				return jsonResult(out), nil
			},
		},
		{
			name: "graph", title: "Production Context Graph", scope: "read", readOnly: true,
			desc:     "Code and production connected: services, endpoints, functions and the calls between them. Focus on one node to keep it short.",
			covers:   []string{"graph"},
			features: []string{"Production Context Graph"},
			params:   []tparam{p("focus", "string", "a node id to centre on"), enum("format", "json (default), graphml or cypher", "json", "graphml", "cypher")},
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				args := []string{"graph", "--format", firstNonEmpty(a.s("format"), "json")}
				if a.s("focus") != "" {
					args = append(args, "--focus", a.s("focus"))
				}
				return e.cmd(ctx, opts{engine: true}, args...)
			},
		},

		// --- rules and contributions ---
		{
			name: "rules_catalog", title: "Rules catalogue", scope: "read", readOnly: true,
			desc:     "Every check, its status and scorecard; the rules matrix in numbers; or one rule.",
			covers:   []string{"rules stats", "rules catalog list"},
			features: []string{"Rules catalogue"},
			params:   []tparam{enum("action", "list (default), stats or show", "list", "stats", "show"), p("id", "string", "show: the rule id")},
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				switch a.s("action") {
				case "stats":
					return e.cmd(ctx, opts{}, "rules", "stats") // takes paths, not flags, after its name
				case "show":
					var cat map[string]any
					if err := e.api(ctx, "/api/rules/catalog", &cat); err != nil {
						return nil, err
					}
					for _, k := range []string{"rules", "checks", "items"} {
						if xs, ok := cat[k].([]any); ok {
							for _, x := range xs {
								if m, ok := x.(map[string]any); ok && (m["id"] == a.s("id") || m["check_id"] == a.s("id")) {
									return jsonResult(m), nil
								}
							}
						}
					}
					return nil, fmt.Errorf("no rule %q in the catalogue", a.s("id"))
				}
				return e.cmd(ctx, opts{json: true}, "rules", "catalog", "list")
			},
		},
		{
			name: "rule_write", title: "Write and test a rule", scope: "write",
			desc:     "Write your own rule: list the facts a rule can read, scaffold one, validate it, test it on its examples, try it on your code, run the evals, create one from a few answers, or propose rules from patterns the agent keeps fixing.",
			covers:   []string{"rules facts", "rules new <id>", "rules validate", "rules test", "rules try <check-dir> <path>", "rules eval", "rules create --name .. --calls .. --when .. --bad file", "rules propose", "rules new|test|try"},
			features: []string{"Write and test a rule", "Create a rule from a few answers"},
			params: []tparam{action("what to do", "facts", "new", "validate", "test", "try", "eval", "create", "propose"),
				p("lang", "string", "facts: language"), p("target", "string", "facts, create: the kind of site (call, function, file, ...)"),
				p("id", "string", "new, create: the rule id"), p("dir", "string", "validate, test, try: the rule's folder"), p("path", "string", "try: your code"),
				p("corpus", "boolean", "eval: also run on the pinned open-source corpus (slow)"),
				p("name", "string", "create: the rule's name"), p("calls", "string", "create: functions to look at, comma-separated"),
				enum("when", "create: when a call is a problem", "missing-arg", "in-loop", "result-ignored", "outside-try", "any-call", "custom"),
				p("arg", "string", "create, missing-arg: the argument that must be there"), p("value", "string", "create, missing-arg: value to add as a fix"),
				p("condition", "string", "create, custom: CEL condition"), p("risk", "string", "create: what can go wrong"), p("fix", "string", "create: how to fix it"),
				enum("severity", "create: severity", "Critical", "High", "Low"), p("category", "string", "create: category id, such as 01"),
				p("bad_code", "string", "create: code the rule must flag"), p("good_code", "string", "create: code the rule must leave alone"),
				p("bad_ext", "string", "create: file extension of the examples, such as py or ts (default py)")},
			destructive: on(map[string]string{"new": "Scaffold a new rule folder?", "create": "Create and save this rule (it starts in shadow)?"}),
			run:         runRuleWrite,
		},
		{
			name: "rule_customize", title: "Customize a Community rule", scope: "admin",
			desc:        "One Community rule on the engine: list them, start a customized copy, test it, save it, or roll back to an earlier version.",
			covers:      []string{"rules catalog list|customize|test|save|rollback <rule-id>"},
			features:    []string{"Community Rules: one rule on the engine"},
			params:      []tparam{action("what to do", "list", "customize", "test", "save", "rollback"), p("id", "string", "the rule id"), p("file", "string", "test, save: the rule's check.yaml"), p("version", "integer", "rollback: the version to go back to")},
			destructive: on(map[string]string{"customize": "Start a customized copy of this rule on the engine?", "save": "Save this rule on the engine?", "rollback": "Roll this rule back?"}),
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				args := []string{"rules", "catalog", a.s("action")}
				if a.s("id") != "" {
					args = append(args, a.s("id"))
				}
				if a.s("file") != "" {
					args = append(args, "--file", a.s("file"))
				}
				if a.n("version") > 0 {
					args = append(args, "--version", fmt.Sprint(a.n("version")))
				}
				return e.cmd(ctx, opts{json: true}, args...)
			},
		},
		{
			name: "rule_bundles", title: "Rule bundles", scope: "admin",
			desc:        "Signed rule bundles for air-gapped installs: status, download the latest, import (verified first), or roll back.",
			covers:      []string{"rules import", "rules status", "rules rollback", "rules pull", "rules import|status|rollback"},
			features:    []string{"Install, check and roll back rule bundles"},
			params:      []tparam{action("what to do", "status", "pull", "import", "rollback"), p("paths", "array", "import: bundle files, sets or folders")},
			destructive: on(map[string]string{"import": "Install these rule bundles?", "rollback": "Make the previous rule bundle active again?"}),
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				switch a.s("action") {
				case "import":
					if len(a.list("paths")) == 0 {
						return nil, fmt.Errorf("import needs paths")
					}
					return e.cmd(ctx, opts{}, append([]string{"rules", "import"}, a.list("paths")...)...)
				case "status":
					return e.cmd(ctx, opts{json: true}, "rules", "status")
				}
				return e.cmd(ctx, opts{}, "rules", a.s("action"))
			},
		},
		{
			name: "contribute", title: "Contributions", scope: "write",
			desc: "Turn what you learned into better rules for everyone: the queue of rejected findings that can improve a rule, correct a rule from one, make a rule from an agent pattern, contribute a rejected finding or your own rule (you see exactly what is sent first), or plan and apply Auto Contribute.",
			covers: []string{"contrib queue", "contrib list", "contrib correct <finding-id>", "contrib propose <pattern>", "contrib apply <plan-id>",
				"rules contribute <id>", "rules contribute finding:<id>", "rules contribute --all --engine URL"},
			features: []string{"Rejected findings → your rules", "Contribute a rejected finding", "Contribute your own rule", "Auto Contribute", "Correct a rule from a rejected finding", "Make a rule from an agent pattern", "Auto Contribute: plan and Apply plan"},
			params: []tparam{action("what to do", "queue", "list", "correct", "propose", "preview", "send", "plan", "apply"),
				p("id", "string", "correct: a finding id; preview, send: a rule id, or finding:<id>"), p("pattern", "string", "propose: the agent pattern"),
				p("plan_id", "string", "apply: the plan"), p("signoff", "string", "send: DCO sign-off, \"Name <email>\""), p("path", "string", "preview, send: the local checkout for finding:<id>")},
			destructive: on(map[string]string{"correct": "Correct this rule from the rejected finding (the new version starts in shadow)?",
				"propose": "Make a rule from this agent pattern?", "send": "Send this contribution?", "apply": "Apply this Auto Contribute plan and open the pull request?"}),
			run: runContribute,
		},
		{
			name: "signals", title: "Learning signals", scope: "read", readOnly: true,
			desc:     "Exactly what the next learning-signals upload to Tomosu cloud holds (on by default; cloud off or DO_NOT_TRACK=1 turns it off), or write it to a folder.",
			covers:   []string{"signals show | export --out DIR"},
			features: []string{"Learning signals"},
			params:   []tparam{enum("action", "show (default) or export", "show", "export"), p("out", "string", "export: the folder")},
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				if a.s("action") == "export" {
					if a.s("out") == "" {
						return nil, fmt.Errorf("export needs out")
					}
					return e.cmd(ctx, opts{}, "signals", "export", "--out", a.s("out"))
				}
				return e.cmd(ctx, opts{json: true}, "signals", "show")
			},
		},

		// --- agent, numbers and admin ---
		{
			name: "agent", title: "Tomosu Agent", scope: "write",
			desc:     "The agent (model assist with your own model): its status and today's budget, ask it about one finding now, set when it works or its daily budget, or its weekly digest.",
			covers:   []string{"agent status", "agent ask <finding-id>", "agent schedule", "agent budget", "digest"},
			features: []string{"When the agent works, and its daily budget", "Ask the agent about one finding now", "Agent work and weekly digest"},
			params: []tparam{action("what to do", "status", "ask", "schedule", "budget", "digest"), p("id", "string", "ask: the finding id"),
				enum("schedule", "schedule: when it works", "continuous", "hourly", "daily", "every 6h", "on-signal", "manual"), p("min_severity", "string", "schedule: lowest severity it works on"),
				p("requests_a_day", "integer", "budget: model requests a day (0 = no cap)"), p("since", "string", "digest: how far back, such as 7d")},
			destructive: on(map[string]string{"schedule": "Change when the agent works?", "budget": "Change the agent's daily model budget?"}),
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				switch a.s("action") {
				case "ask":
					return e.cmd(ctx, opts{}, "agent", "ask", a.s("id"))
				case "schedule":
					args := []string{"agent", "schedule", a.s("schedule")}
					if a.s("min_severity") != "" {
						args = append(args, "--min-severity", a.s("min_severity"))
					}
					return e.cmd(ctx, opts{}, args...)
				case "budget":
					return e.cmd(ctx, opts{}, "agent", "budget", fmt.Sprint(a.n("requests_a_day")))
				case "digest":
					return e.cmd(ctx, opts{json: true}, "digest", "--since", firstNonEmpty(a.s("since"), "7d"))
				}
				return e.cmd(ctx, opts{json: true}, "agent", "status")
			},
		},
		{
			name: "memory", title: "Agent memory", scope: "admin",
			desc:        "What the agent remembers on this engine, why and how much; or reset it so model assist starts from nothing.",
			covers:      []string{"memory stats", "memory reset", "memory reset --engine URL --yes"},
			features:    []string{"Agent memory: what, why, how much", "Delete agent memory"},
			params:      []tparam{action("stats or reset", "stats", "reset")},
			destructive: on(map[string]string{"reset": "Delete the agent's memory? Model assist starts again from nothing."}),
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				if a.s("action") == "reset" {
					return e.cmd(ctx, opts{}, "memory", "reset", "--engine", e.base, "--yes")
				}
				return e.cmd(ctx, opts{json: true}, "memory", "stats")
			},
		},
		{
			name: "purge", title: "Delete stored data", scope: "admin",
			desc:        "Delete runtime data, agent memory or the operations log, all or older than a date. Shows the counts and asks before deleting.",
			covers:      []string{"purge --runtime|--memory|--events|--all"},
			features:    []string{"Delete stored data"},
			params:      []tparam{{name: "what", typ: "string", enum: []string{"runtime", "memory", "events", "all"}, required: true, desc: "what to delete"}, p("service", "string", "runtime: one service"), p("before", "string", "only data older than this, such as 7d or 2026-12-01")},
			destructive: func(a targs) string { return "" }, // asks itself, with the counts
			run:         mcpPurge,
		},
		{
			name: "dashboard", title: "Dashboard", scope: "read", readOnly: true,
			desc:     "The Dashboard's headline numbers and every chart's data; the audit report (repositories, files, agents run, reliability weakness rate, decisions); or console work running in the background.",
			covers:   []string{"dashboard", "audit", "tasks"},
			features: []string{"Dashboard headline numbers", "Dashboard numbers", "Audit report", "Console work running in the background"},
			params:   []tparam{enum("action", "headline (default), audit or tasks", "headline", "audit", "tasks"), p("since", "string", "audit: how far back, such as 30d")},
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				switch a.s("action") {
				case "audit":
					return e.cmd(ctx, opts{engine: true}, "audit", "--format", "json", "--since", firstNonEmpty(a.s("since"), "30d"))
				case "tasks":
					return e.cmd(ctx, opts{json: true}, "tasks")
				}
				return e.cmd(ctx, opts{json: true}, "dashboard")
			},
		},
		{
			name: "settings", title: "Settings", scope: "admin",
			desc:     "The Settings page: list (one group or all), get or set values, load a provider's models, test the code index storage, restart the engine, or check a config.yaml.",
			covers:   []string{"settings list|get KEY|set KEY=VALUE...", "settings models", "settings restart", "settings test-index-store", "config init|check", "config check"},
			features: []string{"Settings", "Read and change settings", "Load models for a provider", "Restart the engine", "Test the code index storage", "Tomosu cloud on or off"},
			params: []tparam{action("what to do", "list", "get", "set", "models", "test_index_store", "restart", "config_check"), p("group", "string", "list: one group"), p("key", "string", "get: the key"),
				p("values", "array", "set, models, test_index_store: KEY=VALUE pairs"), p("config", "string", "config_check: the config.yaml (default: the usual places)")},
			destructive: on(map[string]string{"set": "Change these settings on the engine?", "restart": "Restart the engine?"}),
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				switch act := a.s("action"); act {
				case "list":
					args := []string{"settings", "list"}
					if a.s("group") != "" {
						args = append(args, "--group", a.s("group"))
					}
					return e.cmd(ctx, opts{json: true}, args...)
				case "get":
					return e.cmd(ctx, opts{}, "settings", "get", a.s("key"))
				case "set", "models":
					if act == "set" && len(a.list("values")) == 0 {
						return nil, fmt.Errorf("set needs values, such as [\"llm.provider=anthropic\"]")
					}
					return e.cmd(ctx, opts{}, append([]string{"settings", act}, a.list("values")...)...)
				case "test_index_store":
					return e.cmd(ctx, opts{}, append([]string{"settings", "test-index-store"}, a.list("values")...)...)
				case "restart":
					return e.cmd(ctx, opts{}, "settings", "restart")
				}
				args := []string{"config", "check"}
				if a.s("config") != "" {
					args = append(args, "--config", a.s("config"))
				}
				return e.cmd(ctx, opts{}, args...)
			},
		},
		{
			name: "keys", title: "Access keys", scope: "admin",
			desc:        "Access keys for scripts, CI and assistants: create (shown once), list, revoke.",
			covers:      []string{"keys create|list|revoke", "keys create|list|revoke --engine URL"},
			features:    []string{"Access keys for scripts, CI and installs", "Access keys on a running engine"},
			params:      []tparam{action("create, list or revoke", "create", "list", "revoke"), p("name", "string", "create: what it is for"), enum("scope", "create: what it may do (default read)", "read", "write", "admin"), p("expires", "string", "create: 30d, a date, or never"), p("id", "string", "revoke: the key's id or name")},
			destructive: on(map[string]string{"create": "Create an access key?", "revoke": "Revoke this access key? Anything using it stops working."}),
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				switch a.s("action") {
				case "create":
					if a.s("name") == "" {
						return nil, fmt.Errorf("create needs a name")
					}
					return e.cmd(ctx, opts{json: true}, "keys", "create", "--name", a.s("name"), "--scope", firstNonEmpty(a.s("scope"), "read"), "--expires", firstNonEmpty(a.s("expires"), "never"), "--engine", e.base)
				case "revoke":
					return e.cmd(ctx, opts{}, "keys", "revoke", a.s("id"), "--engine", e.base)
				}
				return e.cmd(ctx, opts{}, "keys", "list", "--engine", e.base)
			},
		},
		{
			name: "unlock_link", title: "Unlock the console", scope: "admin",
			desc:     "A one-time link that opens the web console ready to make changes.",
			covers:   []string{"unlock-link"},
			features: []string{"Unlock the console for changes"},
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				return e.cmd(ctx, opts{}, "unlock-link")
			},
		},
		{
			name: "cloud", title: "Tomosu cloud and the PRI", scope: "admin",
			desc:     "What is sent to Tomosu cloud and why; turn it off or on; sign up and sign in (PRI); update now; score past scans; sign out.",
			covers:   []string{"cloud status", "cloud off | cloud on", "cloud off", "cloud login", "cloud sync", "cloud backfill --repo R", "cloud logout"},
			features: []string{"Tomosu cloud on or off", "Sign up for Tomosu cloud (PRI)", "PRI: update now and score past scans"},
			params:   []tparam{action("what to do", "status", "on", "off", "login", "sync", "backfill", "logout"), enum("provider", "login: sign in with", "google", "github"), p("repo", "string", "backfill: the repository")},
			destructive: on(map[string]string{"on": "Allow sending to Tomosu cloud again?", "off": "Turn Tomosu cloud off for your user account on this computer?",
				"logout": "Sign out of Tomosu cloud and forget its scores?", "backfill": "Score this repository's past scans in Tomosu cloud?"}),
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				switch act := a.s("action"); act {
				case "status":
					return e.cmd(ctx, opts{json: true}, "cloud", "status")
				case "login":
					args := []string{"cloud", "login"}
					if a.s("provider") != "" {
						args = append(args, "--provider", a.s("provider"))
					}
					return e.cmd(ctx, opts{progress: c}, args...)
				case "backfill":
					return e.cmd(ctx, opts{}, "cloud", "backfill", "--repo", a.s("repo"))
				case "logout":
					return e.cmd(ctx, opts{}, "cloud", "logout", "--engine", e.base)
				default:
					return e.cmd(ctx, opts{}, "cloud", act)
				}
			},
		},
		{
			name: "prorules", title: "Pro rules", scope: "read",
			desc:     "The Pro rules in use (Pro plans), or Update now.",
			covers:   []string{"prorules update", "prorules [list]"},
			features: []string{"Pro rules and Update now"},
			params:   []tparam{enum("action", "list (default) or update", "list", "update")},
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				return e.cmd(ctx, opts{}, "prorules", firstNonEmpty(a.s("action"), "list"))
			},
		},
		{
			name: "profile", title: "Plan and accounts", scope: "read", readOnly: true,
			desc:     "Your plan and Tomosu cloud account.",
			covers:   []string{"profile"},
			features: []string{"Plan and accounts"},
			run: func(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
				return e.cmd(ctx, opts{json: true}, "profile")
			},
		},
	}
}

// freeText are arguments that hold text or code, which may start with "-".
// They only ever go to a file or after a flag of their own, where the
// command reads them as that flag's value.
var freeText = []string{"bad_code", "good_code", "value", "condition", "risk", "fix"}

// noFlags refuses values the command line would read as flags. The commands
// take flags anywhere, so a path of "--yes" would otherwise confirm a change
// nobody was asked about.
func noFlags(t toolSpec, a targs) error {
	for _, p := range t.params {
		if contains(freeText, p.name) {
			continue
		}
		vals := []string{a.s(p.name)}
		if p.typ == "array" {
			vals = append(vals, a.list(p.name)...)
		}
		for _, v := range vals {
			if strings.HasPrefix(v, "-") {
				return fmt.Errorf("argument %q may not start with \"-\" (for a file or folder with such a name, write ./%s)", p.name, v)
			}
		}
	}
	return nil
}

// --- running commands ---

type opts struct {
	json     bool      // ask for JSON (dropped if the command has no --json)
	engine   bool      // pass --engine (commands that otherwise work offline)
	progress *mcp.Call // forward each line written as progress
}

// cmd runs a command as the terminal would, in this process, and returns
// what it printed.
func (e *mcpEnv) cmd(ctx context.Context, o opts, args ...string) (*mcp.Result, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if k := keyFrom(ctx); k != "" { // HTTP: this request's key
		old := os.Getenv(brand.Env("UI_TOKEN"))
		_ = os.Setenv(brand.Env("UI_TOKEN"), k)
		defer os.Setenv(brand.Env("UI_TOKEN"), old)
	}
	extra := []string{}
	if o.engine {
		extra = append(extra, "--engine", e.base)
	}
	if o.json {
		extra = append(extra, "--json")
	}
	for {
		var out, errw bytes.Buffer
		var w = &out
		var pw *progressWriter
		if o.progress != nil {
			pw = &progressWriter{call: o.progress, buf: &out}
		}
		var err error
		if pw != nil {
			err = run(append(append([]string{}, args...), extra...), pw, &errw)
		} else {
			err = run(append(append([]string{}, args...), extra...), w, &errw)
		}
		// A command without --json or --engine: run it again without.
		if err != nil && len(extra) > 0 {
			msg := err.Error() + errw.String()
			if f := undefinedFlag(msg); f != "" {
				extra = dropFlag(extra, f)
				continue
			}
		}
		text := strings.TrimSpace(out.String())
		if m := strings.TrimSpace(errw.String()); m != "" && (err != nil || text == "") {
			text = strings.TrimSpace(text + "\n" + m)
		}
		if err != nil {
			if text != "" {
				return nil, fmt.Errorf("%s\n%v", text, err)
			}
			return nil, err
		}
		return textResult(text), nil
	}
}

func undefinedFlag(msg string) string {
	const marker = "flag provided but not defined: -"
	i := strings.Index(msg, marker)
	if i < 0 {
		return ""
	}
	rest := msg[i+len(marker):]
	if j := strings.IndexAny(rest, " \n\t"); j >= 0 {
		rest = rest[:j]
	}
	return strings.TrimPrefix(rest, "-")
}

func dropFlag(extra []string, name string) []string {
	var out []string
	for i := 0; i < len(extra); i++ {
		if extra[i] == "--"+name {
			if name == "engine" {
				i++ // and its value
			}
			continue
		}
		out = append(out, extra[i])
	}
	if len(out) == len(extra) { // not one of ours: stop retrying
		return nil
	}
	return out
}

// progressWriter forwards each line a command prints as MCP progress, so a
// sign-in link reaches the person while the command waits for them.
type progressWriter struct {
	call *mcp.Call
	buf  *bytes.Buffer
	n    float64
	line []byte
}

func (w *progressWriter) Write(b []byte) (int, error) {
	w.buf.Write(b)
	for _, c := range b {
		if c == '\n' {
			if s := strings.TrimSpace(string(w.line)); s != "" {
				w.n++
				w.call.Progress(w.n, 0, s)
			}
			w.line = w.line[:0]
			continue
		}
		w.line = append(w.line, c)
	}
	return len(b), nil
}

// api reads one engine API answer.
func (e *mcpEnv) api(ctx context.Context, path string, v any) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	token := e.token
	if k := keyFrom(ctx); k != "" {
		token = k
	}
	return newEngineClient(e.base, token).get(path, v)
}

// indexDir is the folder the engine loads code indexes from, when that
// folder is on this computer: as the engine reports it, else its data
// folder's indexes.
func (e *mcpEnv) indexDir(ctx context.Context) string {
	var st struct {
		Detail struct {
			CodeIndexes struct {
				Dir string `json:"dir"`
			} `json:"code_indexes"`
		} `json:"detail"`
	}
	if e.api(ctx, "/api/runtime/status", &st) == nil && st.Detail.CodeIndexes.Dir != "" {
		if fi, err := os.Stat(st.Detail.CodeIndexes.Dir); err == nil && fi.IsDir() && (e.embedded != nil || isLoopback(e.base)) {
			return st.Detail.CodeIndexes.Dir
		}
	}
	if d := e.dataDir(); d != "" {
		return filepath.Join(d, "indexes")
	}
	return ""
}

func urlPath(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "/", "%2F"), " ", "%20")
}

// textResult answers with text, as JSON too when it is a JSON object.
func textResult(text string) *mcp.Result {
	r := &mcp.Result{Text: text}
	if strings.HasPrefix(text, "{") {
		var m map[string]any
		if json.Unmarshal([]byte(text), &m) == nil {
			r.Structured = m
		}
	}
	if len(r.Text) > outputLimit {
		r.Text = r.Text[:outputLimit] + "\n… (cut: the answer was too long; filter it, for example by repository, service or severity)"
		r.Structured = nil
	}
	return r
}

func jsonResult(v any) *mcp.Result {
	b, _ := json.MarshalIndent(v, "", "  ")
	return textResult(string(b))
}

// --- tools with more to them ---

func runScanTool(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
	repo, host := a.s("repo"), firstNonEmpty(a.s("host"), "github")
	if e.http && (repo == "" || !a.b("public")) {
		return nil, fmt.Errorf("over HTTP the engine scans public GitHub repositories: pass repo (owner/name) and public: true. A private branch is read as a person: scan it from the console, or from CI")
	}
	if repo != "" && (e.http || a.b("on_engine") || host != "github") {
		args := []string{"scans", "start", "--" + host, repo}
		if a.s("branch") != "" {
			args = append(args, "--branch", a.s("branch"))
		}
		if a.b("public") {
			args = append(args, "--public")
		}
		c.Progress(0, 0, "scanning "+repo+" on the engine")
		return e.cmd(ctx, opts{progress: c}, args...)
	}
	args := []string{"scan", "--format", "json", "--engine", e.base}
	if a.b("include_tests") {
		args = append(args, "--include-tests")
	}
	if repo != "" {
		args = append(args, "--github", repo)
		if a.s("branch") != "" {
			args = append(args, "--branch", a.s("branch"))
		}
		if a.b("public") {
			args = append(args, "--public")
		}
	} else {
		if a.s("diff") != "" {
			args = append(args, "--diff", a.s("diff"))
		}
		args = append(args, firstNonEmpty(a.s("path"), "."))
	}
	c.Progress(0, 0, "scanning")
	r, err := e.cmd(ctx, opts{}, args...)
	if err != nil {
		return nil, err
	}
	return summarizeScan(r.Text, a.s("min_severity"), a.n("limit"))
}

// summarizeScan keeps a scan's answer short: the summary, then the most
// important findings first.
func summarizeScan(raw, minSeverity string, limit int) (*mcp.Result, error) {
	var rep struct {
		Findings []finding.Finding `json:"findings"`
		Summary  map[string]any    `json:"summary"`
		Repo     string            `json:"repo"`
		Commit   string            `json:"commit"`
	}
	if err := json.Unmarshal([]byte(raw), &rep); err != nil {
		return textResult(raw), nil
	}
	if limit <= 0 {
		limit = 40
	}
	floor := 99
	if minSeverity != "" {
		floor = finding.SeverityRank(minSeverity)
	}
	sort.SliceStable(rep.Findings, func(i, j int) bool {
		return finding.SeverityRank(rep.Findings[i].Severity) < finding.SeverityRank(rep.Findings[j].Severity)
	})
	bySev := map[string]int{}
	type row struct {
		ID, Check, Title, Severity, Origin, File string
		Line                                     int
		DropInFix                                bool
	}
	var rows []row
	for _, f := range rep.Findings {
		bySev[firstNonEmpty(f.Severity, "unrated")]++
		if minSeverity != "" && finding.SeverityRank(f.Severity) > floor {
			continue
		}
		if len(rows) < limit {
			rows = append(rows, row{f.ID, f.CheckID, firstNonEmpty(f.Title, f.Risk), f.Severity, string(f.Origin), f.Location.File, f.Location.StartLine, f.Fix != nil})
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d findings", len(rep.Findings))
	if rep.Repo != "" {
		fmt.Fprintf(&b, " in %s", rep.Repo)
	}
	keys := make([]string, 0, len(bySev))
	for k := range bySev {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return finding.SeverityRank(keys[i]) < finding.SeverityRank(keys[j]) })
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%d %s", bySev[k], k))
	}
	if len(parts) > 0 {
		b.WriteString(" (" + strings.Join(parts, ", ") + ")")
	}
	b.WriteString(".\n")
	for _, r := range rows {
		fix := ""
		if r.DropInFix {
			fix = " [drop-in fix]"
		}
		fmt.Fprintf(&b, "- %s %s %s:%d %s (%s, id %s)%s\n", r.Severity, r.Check, r.File, r.Line, r.Title, r.Origin, r.ID, fix)
	}
	if n := len(rep.Findings) - len(rows); n > 0 {
		fmt.Fprintf(&b, "… and %d more (raise limit, or filter with min_severity).\n", n)
	}
	b.WriteString("Use the finding tool with an id for the evidence, reasoning and fix.")
	return &mcp.Result{Text: b.String(), Structured: map[string]any{"summary": rep.Summary, "by_severity": bySev, "findings": rows, "repo": rep.Repo, "commit": rep.Commit}}, nil
}

func runReportTool(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
	out := a.s("out")
	if out == "" {
		dir := firstNonEmpty(e.dataDir(), os.TempDir())
		name := a.s("kind") + "-" + time.Now().Format("20060102-150405") + ".pdf"
		out = filepath.Join(dir, "reports", name)
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return nil, err
	}
	if a.s("kind") == "runtime" {
		if a.s("service") == "" {
			return nil, fmt.Errorf("a runtime report needs service")
		}
		if _, err := e.cmd(ctx, opts{}, "runtime", "--pdf", out, "--service", a.s("service")); err != nil {
			return nil, err
		}
	} else {
		args := []string{"scan", "--format", "json", "--pdf", out, "--engine", e.base}
		if a.s("repo") != "" {
			args = append(args, "--github", a.s("repo"))
			if a.s("branch") != "" {
				args = append(args, "--branch", a.s("branch"))
			}
			if a.b("public") {
				args = append(args, "--public")
			}
		} else {
			args = append(args, firstNonEmpty(a.s("path"), "."))
		}
		if _, err := e.cmd(ctx, opts{}, args...); err != nil {
			return nil, err
		}
	}
	return &mcp.Result{Text: "PDF report written to " + out, Structured: map[string]any{"path": out}}, nil
}

func runFixTool(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
	id, repo := a.s("id"), a.s("repo")
	need := func(what, v string) error {
		if v == "" {
			return fmt.Errorf("%s needs %s", a.s("action"), what)
		}
		return nil
	}
	switch a.s("action") {
	case "accept":
		if err := need("id", id); err != nil {
			return nil, err
		}
		if e.http {
			return fixOverHTTP(ctx, e, a)
		}
		if a.s("path") != "" {
			return e.cmd(ctx, opts{}, "fix", "accept", id, a.s("path"))
		}
		args := []string{"fix", "accept", id, "--engine", e.base}
		if a.b("pull_request") {
			args = append(args, "--pr")
		}
		return e.cmd(ctx, opts{}, args...)
	case "reject":
		if err := need("id", id); err != nil {
			return nil, err
		}
		if err := need("reason", a.s("reason")); err != nil {
			return nil, err
		}
		if e.http {
			return fixOverHTTP(ctx, e, a)
		}
		return e.cmd(ctx, opts{}, "fix", "reject", id, "--reason", a.s("reason"), "--engine", e.base)
	case "accept_all", "reject_all":
		if err := need("repo", repo); err != nil {
			return nil, err
		}
		return e.cmd(ctx, opts{}, "fix", strings.ReplaceAll(a.s("action"), "_", "-"), "--repo", repo)
	case "pr":
		if err := need("repo", repo); err != nil {
			return nil, err
		}
		return e.cmd(ctx, opts{}, "fix", "pr", "--repo", repo)
	case "revert":
		if err := need("id", id); err != nil {
			return nil, err
		}
		return e.cmd(ctx, opts{}, "fix", "revert", id)
	case "gate_apply":
		if err := need("id", id); err != nil {
			return nil, err
		}
		return e.cmd(ctx, opts{}, "fix", "gate", "apply", id)
	case "gate_use":
		if err := need("id", id); err != nil {
			return nil, err
		}
		if err := need("use", a.s("use")); err != nil {
			return nil, err
		}
		return e.cmd(ctx, opts{}, "fix", "gate", "use", id, a.s("use"))
	}
	return nil, fmt.Errorf("unknown action")
}

func runRuleWrite(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
	switch a.s("action") {
	case "facts":
		args := []string{"rules", "facts"}
		if a.s("lang") != "" {
			args = append(args, "--lang", a.s("lang"))
		}
		if a.s("target") != "" {
			args = append(args, "--target", a.s("target"))
		}
		return e.cmd(ctx, opts{json: true}, args...)
	case "new":
		if a.s("id") == "" {
			return nil, fmt.Errorf("new needs id")
		}
		return e.cmd(ctx, opts{}, "rules", "new", a.s("id"))
	case "validate", "test":
		args := []string{"rules", a.s("action")}
		if a.s("dir") != "" {
			args = append(args, a.s("dir"))
		}
		return e.cmd(ctx, opts{}, args...)
	case "try":
		if a.s("dir") == "" {
			return nil, fmt.Errorf("try needs dir (the rule's folder) and path (your code)")
		}
		return e.cmd(ctx, opts{}, "rules", "try", a.s("dir"), firstNonEmpty(a.s("path"), "."))
	case "eval":
		args := []string{"rules", "eval"}
		if a.b("corpus") {
			args = append(args, "--corpus")
		}
		if a.s("dir") != "" {
			args = append(args, a.s("dir"))
		}
		return e.cmd(ctx, opts{progress: c}, args...)
	case "propose":
		return e.cmd(ctx, opts{}, "rules", "propose")
	}
	// create: the examples are written to files, as the command reads them.
	if a.s("name") == "" || a.s("calls") == "" || a.s("bad_code") == "" {
		return nil, fmt.Errorf("create needs name, calls and bad_code (and when, risk and fix help people)")
	}
	tmp, err := os.MkdirTemp("", "rule-create-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	ext := strings.TrimPrefix(firstNonEmpty(a.s("bad_ext"), "py"), ".")
	bad := filepath.Join(tmp, "bad."+ext)
	if err := os.WriteFile(bad, []byte(a.s("bad_code")), 0o600); err != nil {
		return nil, err
	}
	args := []string{"rules", "create", "--name", a.s("name"), "--calls", a.s("calls"), "--bad", bad}
	if g := a.s("good_code"); g != "" {
		good := filepath.Join(tmp, "good."+ext)
		if err := os.WriteFile(good, []byte(g), 0o600); err != nil {
			return nil, err
		}
		args = append(args, "--good", good)
	}
	for _, f := range []string{"when", "arg", "value", "condition", "risk", "fix", "severity", "category", "id", "target"} {
		if v := a.s(f); v != "" {
			args = append(args, "--"+f, v)
		}
	}
	return e.cmd(ctx, opts{}, args...)
}

func runContribute(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
	switch act := a.s("action"); act {
	case "queue":
		return e.cmd(ctx, opts{json: true}, "contrib", "queue", "--engine", e.base)
	case "list":
		return e.cmd(ctx, opts{json: true}, "contrib", "list")
	case "correct":
		return e.cmd(ctx, opts{}, "contrib", "correct", a.s("id"))
	case "propose":
		return e.cmd(ctx, opts{}, "contrib", "propose", a.s("pattern"))
	case "plan":
		return e.cmd(ctx, opts{}, "rules", "contribute", "--all", "--engine", e.base)
	case "apply":
		return e.cmd(ctx, opts{}, "contrib", "apply", a.s("plan_id"))
	case "preview", "send":
		if a.s("id") == "" {
			return nil, fmt.Errorf("%s needs id: a rule id, or finding:<id>", act)
		}
		args := []string{"rules", "contribute", a.s("id")}
		if a.s("signoff") != "" {
			args = append(args, "--signoff", a.s("signoff"))
		} else if act == "send" {
			return nil, fmt.Errorf("send needs signoff: the DCO sign-off, \"Name <email>\"")
		}
		if act == "send" {
			args = append(args, "--yes")
		}
		if a.s("path") != "" {
			args = append(args, a.s("path"))
		}
		return e.cmd(ctx, opts{}, args...)
	}
	return nil, fmt.Errorf("unknown action")
}

func mcpPurge(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
	args := []string{"purge", "--" + a.s("what")}
	if a.s("service") != "" {
		args = append(args, "--service", a.s("service"))
	}
	if a.s("before") != "" {
		args = append(args, "--before", a.s("before"))
	}
	preview, err := e.cmd(ctx, opts{}, args...)
	if err != nil {
		return nil, err
	}
	if err := confirmCall(ctx, c, a, "Delete this stored data? "+preview.Text); err != nil {
		if pe, ok := err.(pendingConfirm); ok {
			return &mcp.Result{Text: preview.Text + "\n\n" + pe.Error()}, nil
		}
		return nil, err
	}
	return e.cmd(ctx, opts{}, append(args, "--yes")...)
}

func runOTelSetup(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
	if a.b("receive") {
		if e.embedded == nil {
			return nil, fmt.Errorf("the engine at %s is not inside this server: it receives OpenTelemetry on its own ports", e.base)
		}
		if err := e.embedded.receiveOTLP(ctx); err != nil {
			return nil, err
		}
		e.base, e.token = e.embedded.base, e.embedded.token
		e.apply()
	}
	host := "localhost"
	if e.remote && !isLoopback(e.base) {
		h := strings.TrimPrefix(strings.TrimPrefix(e.base, "http://"), "https://")
		if i := strings.IndexAny(h, ":/"); i >= 0 {
			h = h[:i]
		}
		host = h
	}
	svc := firstNonEmpty(a.s("service"), "my-service")
	var b strings.Builder
	switch {
	case e.embedded != nil && !e.embedded.otlp:
		b.WriteString("The engine inside this server is not receiving OpenTelemetry yet. Call otel_setup again with receive: true to start it on localhost.\n\n")
	case e.embedded != nil:
		b.WriteString("The engine inside this server receives OpenTelemetry on localhost: gRPC 4317, HTTP 4318.\n\n")
	}
	fmt.Fprintf(&b, "Set these on the service (any OpenTelemetry SDK reads them):\n\n")
	fmt.Fprintf(&b, "  OTEL_EXPORTER_OTLP_ENDPOINT=http://%s:4318\n  OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf\n  OTEL_SERVICE_NAME=%s\n", host, svc)
	b.WriteString("  OTEL_RESOURCE_ATTRIBUTES=service.version=$(git rev-parse HEAD),deployment.environment.name=dev\n\n")
	b.WriteString("service.version should be the deployed git commit: that is how production links to the exact code. ")
	b.WriteString("code.function, code.filepath and code.lineno on spans make the link exact.\n\n")
	switch a.s("language") {
	case "python":
		b.WriteString("Python: pip install opentelemetry-distro opentelemetry-exporter-otlp; opentelemetry-bootstrap -a install; start with opentelemetry-instrument <your command>.\n")
	case "node":
		b.WriteString("Node: npm install @opentelemetry/auto-instrumentations-node; start with node --require @opentelemetry/auto-instrumentations-node/register app.js.\n")
	case "java":
		b.WriteString("Java: download opentelemetry-javaagent.jar and start with java -javaagent:opentelemetry-javaagent.jar -jar app.jar.\n")
	case "dotnet":
		b.WriteString(".NET: install the OpenTelemetry .NET automatic instrumentation and set the variables above.\n")
	case "go":
		b.WriteString("Go: add the OpenTelemetry SDK with an OTLP exporter (go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp) and the otelhttp/otelsql instrumentation; the SDK reads the variables above.\n")
	}
	if a.b("collector") {
		fmt.Fprintf(&b, "\nAlready using an OpenTelemetry Collector? Add the engine as a second exporter, with settings that can never back up your pipeline:\n\n"+
			"exporters:\n  otlp/%[2]s:\n    endpoint: %[1]s:4317\n    tls:\n      insecure: true\n    compression: gzip\n    timeout: 2s\n"+
			"    sending_queue:\n      enabled: true\n      num_consumers: 2\n      queue_size: 100\n    retry_on_failure:\n      enabled: true\n      initial_interval: 1s\n      max_interval: 2s\n      max_elapsed_time: 5s\n\n"+
			"and list otlp/%[2]s next to your existing exporters in the traces, metrics and logs pipelines.\n", host, brand.BinaryName)
	}
	b.WriteString("\nThen run otel_verify to see the data arrive. Production data in Datadog? Use connect_datadog instead.")
	return &mcp.Result{Text: b.String()}, nil
}

// --- confirmation ---

// pendingConfirm is a change waiting for the person's yes, when the
// assistant cannot ask them through the client.
type pendingConfirm string

func (p pendingConfirm) Error() string { return string(p) }

// confirmCall gets the person's yes for a change: through the client when
// it can ask, otherwise through the assistant, which must ask the person
// and call again with confirmed: true.
func confirmCall(ctx context.Context, c *mcp.Call, a targs, question string) error {
	ok, asked, err := c.Confirm(ctx, question)
	if err != nil {
		return err
	}
	if asked {
		if !ok {
			return fmt.Errorf("the person did not confirm, so nothing was changed")
		}
		return nil
	}
	if a.b("confirmed") {
		return nil
	}
	return pendingConfirm("Nothing changed yet. Ask the person: \"" + question + "\" Only if they say yes, call this tool again with the same arguments and confirmed: true.")
}

// --- the server ---

// br puts the product's names from branding.yaml into text written with
// the default names, so a rename needs no change here.
func br(s string) string {
	return strings.NewReplacer("Tomosu", brand.DisplayName, "tomosu", brand.BinaryName).Replace(s)
}

const mcpInstructions = `Tomosu finds reliability problems in code before merge and in production from OpenTelemetry, links the two, and recommends drop-in fixes.
Start with health. To connect: connect_code (a local folder), connect_code_host (GitHub, GitLab, Bitbucket), otel_setup and otel_verify (OpenTelemetry), connect_datadog (data already in Datadog).
To answer "what should I fix first": findings, then finding for one. Production: services, service, graph.
Changes (fix, autofix, contribute, settings, keys, purge) are proposals the person confirms; never set confirmed: true unless the person said yes in this conversation.
Rules decide what is a finding; models only explain and draft fixes.`

func newMCPServer(e *mcpEnv) *mcp.Server {
	s := mcp.New(brand.BinaryName, versionLine(), br(mcpInstructions))
	for _, t := range mcpTools() {
		if scopeRank(t.scope) > scopeRank(e.scope) {
			continue // a key that cannot use it never sees it
		}
		if e.http {
			var ok bool
			if t, ok = overHTTP(t); !ok {
				continue // works on this computer, which is not the caller's
			}
		}
		t := t
		props := map[string]any{}
		var required []string
		for _, pa := range t.params {
			prop := map[string]any{"type": pa.typ, "description": pa.desc}
			if pa.typ == "array" {
				prop["items"] = map[string]any{"type": "string"}
			}
			if len(pa.enum) > 0 {
				prop["enum"] = pa.enum
			}
			props[pa.name] = prop
			if pa.required {
				required = append(required, pa.name)
			}
		}
		if t.destructive != nil {
			props["confirmed"] = map[string]any{"type": "boolean", "description": "set to true only after the person said yes to this exact change in this conversation"}
		}
		schema := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			schema["required"] = required
		}
		s.AddTool(&mcp.Tool{
			Name: t.name, Title: br(t.title), Description: br(t.desc), InputSchema: schema,
			ReadOnly: t.readOnly, Destructive: t.destructive != nil,
			Handler: func(ctx context.Context, c *mcp.Call) (*mcp.Result, error) {
				a := targs(c.Args)
				if e.http && scopeRank(keyScopeFrom(ctx)) < scopeRank(t.scope) {
					return nil, fmt.Errorf("%s needs a key with the %s scope", t.name, t.scope)
				}
				if err := noFlags(t, a); err != nil {
					return nil, err
				}
				if t.destructive != nil {
					if q := br(t.destructive(a)); q != "" {
						if err := confirmCall(ctx, c, a, q); err != nil {
							if pe, ok := err.(pendingConfirm); ok {
								return &mcp.Result{Text: pe.Error()}, nil
							}
							return nil, err
						}
					}
				}
				return t.run(ctx, e, c, a)
			},
		})
	}
	for _, pr := range mcpPrompts() {
		pr := pr
		text := pr.Text
		pr.Title, pr.Description = br(pr.Title), br(pr.Description)
		pr.Text = func(a map[string]string) string { return br(text(a)) }
		s.AddPrompt(pr)
	}
	s.AddResource(&mcp.Resource{URI: brand.BinaryName + "://docs/mcp", Name: br("How to use Tomosu from an assistant"), MIMEType: "text/markdown",
		Read: func(context.Context) (string, error) { return br(mcpInstructions), nil }})
	return s
}

func mcpPrompts() []*mcp.Prompt {
	return []*mcp.Prompt{
		{Name: "triage", Title: "Triage this repository", Description: "Scan the code, read production, and say what to fix first",
			Text: func(map[string]string) string {
				return "Use Tomosu. Run health, then scan this folder. Read findings, starting with Critical and anything found in production too (pre-merge+runtime). Give me the five things to fix first, each with why and whether there is a drop-in fix. Do not change any code."
			}},
		{Name: "why_failing", Title: "Why is this service failing?", Description: "Trace a production problem to its cause in code",
			Arguments: []mcp.PromptArg{{Name: "service", Description: "the service", Required: true}},
			Text: func(a map[string]string) string {
				return "Use Tomosu. Look at service " + a["service"] + " with the service tool: its signals, versions and evidence. Trace the main problem to the code with finding, and propose the fix. Do not change any code."
			}},
		{Name: "instrument", Title: "Instrument this service with OpenTelemetry", Description: "Set up OpenTelemetry the way Tomosu reads it",
			Arguments: []mcp.PromptArg{{Name: "service", Description: "service.name to use"}},
			Text: func(a map[string]string) string {
				return "Use Tomosu's otel_setup for service " + firstNonEmpty(a["service"], "in this folder") + ", detect the language from the code, show me the exact changes (service.name, service.version as the git commit, the exporter), and after I confirm, apply them. Then check with otel_verify."
			}},
		{Name: "review_change", Title: "Review my change before merge", Description: "Scan only what changed in this branch",
			Text: func(map[string]string) string {
				return "Use Tomosu to scan this folder with diff: origin/main. List each finding on my changed lines with its fix, most severe first."
			}},
		{Name: "incident_to_rule", Title: "Turn this incident into a rule", Description: "Write, test and contribute a rule from what went wrong",
			Arguments: []mcp.PromptArg{{Name: "incident", Description: "what happened", Required: true}},
			Text: func(a map[string]string) string {
				return "Use Tomosu's rule_write. Incident: " + a["incident"] + ". List the facts available, write a rule with a bad and a good example, test it, try it on this code, and show me the result. Ask me before creating or contributing it."
			}},
	}
}
