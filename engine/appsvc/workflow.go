// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/tomosuai/tomosu/engine/appcontract"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// The names the app uses in a repository. They follow branding.yaml, so a
// renamed build uses its own.
var (
	// WorkflowFile is the workflow the setup pull request adds, under
	// .github/workflows/; buttons and commands start it.
	WorkflowFile = appcontract.WorkflowFile
	// SetupBranch is the branch the setup pull request comes from. When it
	// already exists, a fresh SetupBranch-<commit> is made instead: the
	// service writes only to a setup branch it has just created.
	SetupBranch = brand.ProductName + "/setup"
)

// DefaultWorkflowRef is the tag of the reusable workflow a setup pull
// request pins when none is configured.
const DefaultWorkflowRef = "v0"

// workflowPath is the workflow file's path in a repository.
func workflowPath() string { return ".github/workflows/" + WorkflowFile }

var refPattern = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]*$`)

// validRef reports whether ref can follow "@" in a uses: line: a tag, a
// branch or a commit sha, with nothing YAML or the shell would read.
func validRef(ref string) bool {
	return len(ref) <= 200 && refPattern.MatchString(ref) && !strings.Contains(ref, "..")
}

// reusableWorkflow is the workflow the added file calls, in the engine's own
// repository (branding.yaml org and repo), pinned at ref.
func reusableWorkflow(ref string) string {
	return brand.Org + "/" + brand.Repo + "/.github/workflows/app.yml@" + ref
}

// yamlString quotes s as a YAML double-quoted scalar (JSON's string syntax,
// which YAML reads the same way), so any branch name stays one string.
func yamlString(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSpace(b.String())
}

// branchFilter is name as a push: branches: pattern that matches only that
// branch. GitHub reads branch filters as glob patterns, in which * ? + [ ]
// and a leading ! are special; each is escaped with a backslash, as GitHub's
// filter-pattern docs say, and so is a backslash itself. Git refuses most of
// these in branch names, but + ! and ] are allowed.
func branchFilter(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch r {
		case '*', '?', '+', '[', ']', '!', '\\':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// WorkflowYAML is the workflow file a setup pull request adds: it runs the
// reusable workflow on pull requests, on pushes to defaultBranch, and when
// the app starts it for a button or a command. The badge stays off until
// the repository's owner turns it on. defaultBranch is escaped for GitHub's
// branch filter (branchFilter), then quoted for YAML.
func WorkflowYAML(defaultBranch, ref string) string {
	if ref == "" {
		ref = DefaultWorkflowRef
	}
	var b strings.Builder
	b.WriteString("# .github/workflows/" + WorkflowFile + " — added by the " + brand.DisplayName + " GitHub App\n")
	b.WriteString("name: " + yamlString(brand.DisplayName) + "\n")
	b.WriteString(`on:
  pull_request:
  push:
    branches: [` + yamlString(branchFilter(defaultBranch)) + `]
  workflow_dispatch:
    inputs:
      ` + appcontract.InputCommand + `: { description: "` + appcontract.CommandRescan + ` | ` + appcontract.CommandFix + ` | ` + appcontract.CommandExplain + `", type: string, default: ` + appcontract.CommandRescan + ` }
      ` + appcontract.InputPR + `: { description: "pull request number", type: string, default: "" }
      ` + appcontract.InputFinding + `: { description: "finding id, or ` + appcontract.FindingAll + `", type: string, default: "" }
      ` + appcontract.InputRequestedBy + `: { description: "who asked", type: string, default: "" }
permissions:
  contents: read
  id-token: write        # GitHub vouches for this run to the app service (by default not given to forks' pull requests)
jobs:
  ` + brand.ProductName + `:
    uses: ` + reusableWorkflow(ref) + `
    with:
      publish-badge: false   # set true to publish your PRI badge (see the badge docs)
`)
	return b.String()
}
