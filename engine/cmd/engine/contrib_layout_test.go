package main

import (
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/ui"
)

func TestContributionsUseTheRulesFolderNames(t *testing.T) {
	if got := ruleFolder("23", "File handle leaks on error"); got != "23.file-handle-leaks-on-error" {
		t.Fatalf("folder: %s", got)
	}
	d := inRulesLayout(ui.ContributionDraft{Files: map[string]string{
		"contributions/23.proposed-file-handle-leaks-on-error/check.yaml":          "checks:\n  - id: 23.proposed-file-handle-leaks-on-error\n    name: File handle leaks on error\n",
		"contributions/23.proposed-file-handle-leaks-on-error/tests/negative/a.py": "x = 1\n",
	}}, "23.file-handle-leaks-on-error")
	check := d.Files["rules/v1/relpatterndetectors/23.file-handle-leaks-on-error/check.yaml"]
	if !strings.Contains(check, "id: 23.file-handle-leaks-on-error\n") || strings.Contains(check, "proposed") {
		t.Fatalf("the rule takes its folder's name as its id:\n%s", check)
	}
	if _, ok := d.Files["rules/v1/relpatterndetectors/23.file-handle-leaks-on-error/tests/negative/a.py"]; !ok {
		t.Fatalf("examples go under the rule's folder: %v", d.Files)
	}
}
