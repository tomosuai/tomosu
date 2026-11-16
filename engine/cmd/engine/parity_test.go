package main

import (
	"os"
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
}

func TestEveryFeatureInTerminalAndConsole(t *testing.T) {
	help := usage()
	doc, err := os.ReadFile("../../../docs/parity.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range parity {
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
