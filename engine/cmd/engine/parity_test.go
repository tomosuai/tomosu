// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// parity lists every feature with its command and its console page
// (docs/parity.md). Each feature must work in both: the command must be in
// the help, the page must load from a running engine, and the doc must list
// both.
var parity = []struct{ Feature, CLI, UI string }{
	{"Findings and reasoning", "explain <finding-id>", "/findings"},
	{"Pre-merge scan", "scan", "/findings?view=pre-merge"},
	{"Tomosu cloud on or off", "cloud off", "/settings"},
	{"Pre-Merge: scan a branch on GitHub", "scan --github", "/scan"},
	{"Scan a public repository", "--public", "/scan"},
	{"PDF report of a scan", "scan --pdf", "/scan"},
	{"PDF report of a service in production", "runtime --pdf", "/runtime"},
	{"Accept and Reject", "fix accept|reject", "/findings"},
	{"Fix pull request on Accept", "fix accept --pr", "/findings"},
	{"Fix pull requests and their status", "fix prs", "/dashboard"},
	{"Fix safety timeline", "fix timeline", "/dashboard"},
	{"Production Context Graph", "graph", "/graph"},
	{"AI-drafted fix with your own model", "fix draft", "/findings"},
	{"Dashboard numbers", "audit", "/dashboard"},
	{"Audit report", "audit", "/audit"},
	{"Agent work and weekly digest", "digest", "/agent"},
	{"Agent memory: what, why, how much", "memory stats", "/memory"},
	{"Delete agent memory", "memory reset", "/memory"},
	{"Delete stored data", "purge", "/indexes"},
	{"Rejected findings → your rules", "contrib queue", "/contributions"},
	{"Contribute a rejected finding", "rules contribute finding:<id>", "/contributions"},
	{"Contribute your own rule", "rules contribute <rule-id>", "/rules/catalog"},
	{"Rules catalogue", "rules stats", "/rules/catalog"},
	{"Write and test a rule", "rules new|test|try", "/rules/catalog"},
	{"Create a rule from a few answers", "rules create", "/rules/new"},
	{"Unlock the console for changes", "unlock-link", "/unlock"},
	{"Access keys for scripts, CI and installs", "keys create|list|revoke", "/settings/keys"},
	{"Install, check and roll back rule bundles", "rules import|status|rollback", "/rules"},
	{"Settings", "config init|check", "/settings"},
	{"Code hosts: comments and reports", "publish", "/integrations"},
	{"Code indexes", "index push|pull", "/indexes"},
	{"Setup health", "health", "/health"},
	{"Production services", "runtime", "/"},
	{"Connect GitHub", "connect github", "/connect/github"},
	{"Sign in with GitHub", "login github", "/connect/github"},
	{"Who is signed in", "auth status", "/connect/github"},
	{"Sign this terminal in to a running engine (acts as you)", "login github|gitlab|bitbucket --engine URL", "/integrations"},
	{"Connect GitLab or Bitbucket", "connect gitlab|bitbucket --client-id ID", "/connect/gitlab"},
	{"Test a code host's connection", "integrations test github|gitlab|bitbucket", "/integrations"},
	{"Findings list", "findings", "/findings"},
	{"Accept all and Reject all", "fix accept-all|reject-all --repo R", "/findings"},
	{"One pull or merge request for accepted fixes", "fix pr --repo R", "/findings"},
	{"Revert an accepted fix", "fix revert <finding-id>", "/dashboard"},
	{"Answer the CI/CD check", "fix gate apply <gate-id>", "/findings"},
	{"Auto Fix plan", "autofix plan --repo R|--service S", "/findings"},
	{"Auto Fix: show or apply a plan", "autofix show|apply <plan-id>", "/findings"},
	{"Pre-Merge: scan a branch on GitHub, GitLab or Bitbucket, on the engine", "scans start --github|--gitlab|--bitbucket", "/scan"},
	{"Scanned branches: list and remove", "scans list | scans forget", "/scan"},
	{"Read and change settings", "settings list|get KEY|set KEY=VALUE...", "/settings"},
	{"Load models for a provider", "settings models", "/settings"},
	{"Restart the engine", "settings restart", "/settings"},
	{"Test the code index storage", "settings test-index-store", "/settings"},
	{"Access keys on a running engine", "keys create|list|revoke --engine URL", "/settings/keys"},
	{"Community Rules: one rule on the engine", "rules catalog list|customize|test|save|rollback <rule-id>", "/rules/catalog"},
	{"Correct a rule from a rejected finding", "contrib correct <finding-id>", "/contributions"},
	{"Make a rule from an agent pattern", "contrib propose <pattern>", "/contributions"},
	{"Auto Contribute: plan and Apply plan", "contrib apply <plan-id>", "/contributions"},
	{"Sign up for Tomosu cloud (PRI)", "cloud login", "/pri"},
	{"PRI: update now and score past scans", "cloud backfill --repo R", "/pri"},
	{"Pro rules and Update now", "prorules update", "/prorules"},
	{"Plan and accounts", "profile", "/profile"},
	{"Dashboard headline numbers", "dashboard", "/dashboard"},
	{"Console work running in the background", "tasks", "/dashboard"},
}

func TestEveryFeatureInTerminalAndConsole(t *testing.T) {
	help := usage()
	raw, err := os.ReadFile("../../../docs/parity.md")
	if err != nil {
		t.Fatal(err)
	}
	// Pipes inside a table's code are escaped (\|) so the table renders.
	doc := []byte(strings.ReplaceAll(string(raw), `\|`, "|"))
	for _, p := range parity {
		if strings.Contains(help, p.CLI) {
			// Written in the help exactly as here ("login github|gitlab|bitbucket").
			for _, want := range []string{p.Feature, "`" + p.CLI + "`", "`" + p.UI + "`"} {
				if !strings.Contains(string(doc), want) {
					t.Errorf("docs/parity.md lacks %q", want)
				}
			}
			continue
		}
		cmd := strings.Fields(strings.NewReplacer("<finding-id>", "", "<rule-id>", "", "finding:<id>", "").Replace(p.CLI))
		// "rules new|test|try" means rules new, rules test and rules try.
		for i, w := range cmd {
			if !strings.Contains(w, "|") {
				continue
			}
			for _, alt := range strings.Split(w, "|") {
				c := append(append(append([]string{}, cmd[:i]...), alt), cmd[i+1:]...)
				if !strings.Contains(help, strings.Join(c, " ")) {
					t.Errorf("%s: `%s` is not in the help", p.Feature, strings.Join(c, " "))
				}
			}
			cmd = nil
		}
		if cmd != nil && !strings.Contains(help, strings.Join(cmd, " ")) {
			t.Errorf("%s: `%s` is not in the help", p.Feature, p.CLI)
		}
		for _, want := range []string{p.Feature, "`" + p.CLI + "`", "`" + p.UI + "`"} {
			if !strings.Contains(string(doc), want) {
				t.Errorf("docs/parity.md lacks %q", want)
			}
		}
	}
	e := startConsole(t, "")
	for _, p := range parity {
		e.get(t, p.UI)
	}
}

// consoleActions maps every change the console can make (each POST or
// DELETE route of engine/ui) to the command that makes it from the terminal.
// A new console action without a command fails the test below; so does a
// command here that is not in the help.
var consoleActions = map[string]string{
	"POST /api/memory/reset":                  "memory reset --engine URL",
	"POST /api/purge":                         "purge --runtime|--memory|--events|--all",
	"POST /unlock":                            "unlock-link",
	"POST /api/unlock-link":                   "unlock-link",
	"POST /setup":                             "unlock-link",
	"POST /connect/github/start":              "connect github",
	"POST /connect/github/disconnect":         "disconnect github",
	"POST /auth/logout":                       "logout --engine URL",
	"POST /api/findings/{id}/revert":          "fix revert <finding-id>",
	"POST /pri/start":                         "cloud login",
	"POST /pri/signout":                       "cloud logout",
	"POST /pri/backfill":                      "cloud backfill --repo R",
	"POST /pri/sync":                          "cloud sync",
	"POST /rules/new":                         "rules create",
	"POST /findings/accept-all":               "fix accept-all|reject-all --repo R",
	"POST /findings/reject-all":               "fix accept-all|reject-all --repo R",
	"POST /api/findings/accept-all":           "fix accept-all|reject-all --repo R",
	"POST /api/findings/reject-all":           "fix accept-all|reject-all --repo R",
	"POST /settings/keys":                     "keys create|list|revoke --engine URL",
	"POST /settings/keys/{id}/revoke":         "keys create|list|revoke --engine URL",
	"POST /api/keys":                          "keys create|list|revoke --engine URL",
	"DELETE /api/keys/{id}":                   "keys create|list|revoke --engine URL",
	"POST /api/findings/{id}/accept":          "fix accept --pr <finding-id> --engine URL",
	"POST /api/findings/{id}/reject":          "fix reject <finding-id>",
	"POST /api/findings/pr":                   "fix pr --repo R",
	"POST /api/rules/import":                  "rules import",
	"POST /api/rules/rollback":                "rules rollback",
	"POST /scan":                              "scans start --github|--gitlab|--bitbucket",
	"POST /scan/forget":                       "scans list | scans forget",
	"POST /api/findings/gate/{id}/apply":      "fix gate apply <gate-id>",
	"POST /api/findings/{id}/gate-fix":        "fix gate use <finding-id> corrected|original",
	"POST /api/fix-prs/refresh":               "fix prs",
	"POST /api/engine/restart":                "settings restart",
	"POST /prorules/refresh":                  "prorules update",
	"POST /api/settings":                      "settings list|get KEY|set KEY=VALUE...",
	"POST /api/findings/{id}/agent":           "agent ask <finding-id>",
	"POST /settings/index-store/test":         "settings test-index-store",
	"POST /api/settings/models":               "settings models",
	"POST /api/rules/catalog/{id}/customize":  "rules catalog list|customize|test|save|rollback <rule-id>",
	"POST /api/rules/catalog/{id}/test":       "rules catalog list|customize|test|save|rollback <rule-id>",
	"POST /api/rules/catalog/{id}/save":       "rules catalog list|customize|test|save|rollback <rule-id>",
	"POST /api/rules/catalog/{id}/rollback":   "rules catalog list|customize|test|save|rollback <rule-id>",
	"POST /api/integrations/{host}/test":      "integrations test github|gitlab|bitbucket",
	"POST /api/contributions/propose":         "contrib propose <pattern>",
	"POST /api/contributions/auto":            "rules contribute --all --engine URL",
	"POST /contribute/plan":                   "rules contribute --all --engine URL",
	"POST /api/contributions/auto/{id}/apply": "contrib apply <plan-id>",
	"POST /api/contributions/correct":         "contrib correct <finding-id>",
	"POST /api/contributions":                 "rules contribute <id>",
	"POST /findings/autofix":                  "autofix plan --repo R|--service S",
	"POST /api/findings/autofix":              "autofix plan --repo R|--service S",
	"POST /api/findings/autofix/{id}/apply":   "autofix show|apply <plan-id>",
	"POST /connect/{host}/save":               "connect gitlab|bitbucket --client-id ID",
	"POST /connect/{host}/disconnect":         "disconnect gitlab|bitbucket",
	// How a terminal signs in (login --engine); not a console button.
	"POST /api/cli/login/start": "login github|gitlab|bitbucket --engine URL",
	"POST /api/cli/login/poll":  "login github|gitlab|bitbucket --engine URL",
}

// machineRoutes are called by engines and Tomosu cloud, not by people.
var machineRoutes = map[string]bool{
	"POST /api/v1/auth/engine/exchange": true,
	"POST /api/v1/pri/measurements":     true,
}

func TestEveryConsoleActionHasACommand(t *testing.T) {
	help := usage()
	files, err := filepath.Glob("../../ui/*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no console sources: %v", err)
	}
	route := regexp.MustCompile(`HandleFunc\("((?:POST|DELETE) [^"]+)"`)
	seen := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range route.FindAllStringSubmatch(string(b), -1) {
			r := m[1]
			if machineRoutes[r] || seen[r] {
				continue
			}
			seen[r] = true
			cmd, ok := consoleActions[r]
			if !ok {
				t.Errorf("console action %s has no command: add one, list it in the help and in consoleActions", r)
				continue
			}
			if !strings.Contains(help, cmd) {
				t.Errorf("%s: `%s` is not in the help", r, cmd)
			}
		}
	}
	for r := range consoleActions {
		if !seen[r] {
			t.Errorf("consoleActions lists %s, which the console no longer has", r)
		}
	}
}
