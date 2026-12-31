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

	"gopkg.in/yaml.v3"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// The reusable workflow the app's setup pull request calls
// (.github/workflows/app.yml): its input is the contract with every
// repository's tomosu.yml, and what it runs must be verified first.
func TestAppWorkflowContract(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", ".github", "workflows", "app.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		On struct {
			WorkflowCall struct {
				Inputs map[string]struct {
					Type        string `yaml:"type"`
					Default     any    `yaml:"default"`
					Description string `yaml:"description"`
				} `yaml:"inputs"`
			} `yaml:"workflow_call"`
		} `yaml:"on"`
		Permissions map[string]string `yaml:"permissions"`
		Jobs        map[string]struct {
			Permissions map[string]string `yaml:"permissions"`
			Steps       []struct {
				ID   string            `yaml:"id"`
				Uses string            `yaml:"uses"`
				With map[string]any    `yaml:"with"`
				Run  string            `yaml:"run"`
				If   string            `yaml:"if"`
				Env  map[string]string `yaml:"env"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatalf("app.yml does not parse: %v", err)
	}
	in, ok := wf.On.WorkflowCall.Inputs["publish-badge"]
	if !ok || in.Type != "boolean" || in.Default != false || len(wf.On.WorkflowCall.Inputs) != 2 {
		t.Errorf("workflow_call inputs: %+v", wf.On.WorkflowCall.Inputs)
	}
	// cloud: false is the opt-out docs/PRIVACY.md gives. A caller's env: does
	// not reach a reusable workflow, so it has to be an input.
	cloud, ok := wf.On.WorkflowCall.Inputs["cloud"]
	if !ok || cloud.Type != "boolean" || cloud.Default != true ||
		cloud.Description != "Send nameless PRI facts to "+brand.DisplayName+" cloud for 'PRI if merged' and the badge (docs/PRIVACY.md)" {
		t.Errorf("the cloud input: %+v", cloud)
	}
	cloudOff := `if [ "$CLOUD" = "false" ]; then export ` + brand.Env("CLOUD_ENABLED") + `=false; fi`
	if len(wf.Permissions) != 0 || len(wf.Jobs) != 1 {
		t.Errorf("top-level permissions %v, %d jobs", wf.Permissions, len(wf.Jobs))
	}
	pinned := regexp.MustCompile(`^[a-z0-9-]+/[a-z0-9-]+(/[a-z0-9-]+)?@[0-9a-f]{40}$`)
	for name, job := range wf.Jobs {
		if p := job.Permissions; len(p) != 2 || p["contents"] != "read" || p["id-token"] != "write" {
			t.Errorf("job %s permissions: %v", name, p)
		}
		var runs []string
		checkout, restore, save, scan := false, false, false, 0
		for _, s := range job.Steps {
			if s.Uses != "" && !pinned.MatchString(s.Uses) {
				t.Errorf("%s is not pinned by commit", s.Uses)
			}
			switch {
			case strings.HasPrefix(s.Uses, "actions/checkout@"):
				checkout = s.With["fetch-depth"] == 0 && s.With["persist-credentials"] == false
			case strings.HasPrefix(s.Uses, "actions/cache/restore@"):
				restore = s.If == "github.event_name != 'push'"
			case strings.HasPrefix(s.Uses, "actions/cache/save@"):
				save = strings.Contains(s.If, "github.event_name == 'push'")
			}
			if strings.Contains(s.Run, "app run") {
				scan++
				// The switch comes before the engine starts.
				if s.Env["CLOUD"] != "${{ inputs.cloud }}" || !strings.Contains(s.Run, cloudOff) ||
					strings.Index(s.Run, cloudOff) > strings.Index(s.Run, `"$BIN"`) {
					t.Errorf("the step that runs app run does not honour cloud: false (env %v):\n%s", s.Env, s.Run)
				}
			}
			if strings.Contains(s.Run, "${{") {
				t.Errorf("a run script expands an expression in place (pass it through env): %q", s.Run)
			}
			runs = append(runs, s.Run)
		}
		all := strings.Join(runs, "\n")
		verify := strings.Index(all, "gh attestation verify")
		for _, want := range []string{"sha256sum -c", "gh attestation verify", "app run", "--publish-badge"} {
			if !strings.Contains(all, want) {
				t.Errorf("job %s does not run %q", name, want)
			}
		}
		if verify < 0 || strings.Index(all, "tar -xzf") < verify || strings.Index(all, "sha256sum -c") > verify {
			t.Error("the release must be checked (sha256, then provenance) before it is unpacked")
		}
		if scan != 1 {
			t.Errorf("job %s runs app run in %d steps", name, scan)
		}
		if !checkout || !restore || !save {
			t.Errorf("checkout fetch-depth 0 %v, restore on non-push %v, save on push %v", checkout, restore, save)
		}
	}
}

// caseArm is the text of a shell case arm, the line that starts with
// "label)" up to its ";;".
func caseArm(t *testing.T, script, label string) string {
	t.Helper()
	lines := strings.Split(script, "\n")
	for i, l := range lines {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(l), label+")"); ok {
			arm := strings.Join(append([]string{rest}, lines[i+1:]...), "\n")
			if j := strings.Index(arm, ";;"); j >= 0 {
				arm = arm[:j]
			}
			return arm
		}
	}
	t.Fatalf("no case arm %s) in:\n%s", label, script)
	return ""
}

// Which build app.yml runs follows the ref the caller pinned: a full
// release tag must exist (no silent fallback to another release), a moving
// major tag takes the newest vN.x.y that is neither a draft nor a
// prerelease, a branch or a commit is a development build from source, and
// no ref (no OIDC token) is the latest release.
func TestAppWorkflowReleaseSelection(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", ".github", "workflows", "app.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				ID   string            `yaml:"id"`
				Name string            `yaml:"name"`
				If   string            `yaml:"if"`
				Run  string            `yaml:"run"`
				Env  map[string]string `yaml:"env"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	steps := map[string]struct {
		If, Run string
		Env     map[string]string
	}{}
	for _, job := range wf.Jobs {
		for _, s := range job.Steps {
			key := s.ID
			if key == "" {
				key = s.Name
			}
			steps[key] = struct {
				If, Run string
				Env     map[string]string
			}{s.If, s.Run, s.Env}
		}
	}
	which, release, fetch := steps["which"], steps["release"], steps["Fetch the source of a development build"]
	if which.Run == "" || release.Run == "" || fetch.Run == "" {
		t.Fatalf("steps which %v, release %v, fetch %v", which.Run != "", release.Run != "", fetch.Run != "")
	}

	// The ref is sorted into one of five kinds.
	for label, want := range map[string][]string{
		`""`:           {"kind=latest"},
		"refs/tags/*":  {`want="${ref#refs/tags/}"`, `[[ "$want" =~ ^v[0-9]+$ ]]`, "kind=major", "kind=exact"},
		"refs/heads/*": {"mode=source", "kind=branch", `want="${ref#refs/heads/}"`},
	} {
		arm := caseArm(t, which.Run, label)
		for _, w := range want {
			if !strings.Contains(arm, w) {
				t.Errorf("which: arm %s) lacks %q:\n%s", label, w, arm)
			}
		}
	}
	other := caseArm(t, which.Run, "*")
	for _, w := range []string{`[[ "$ref" =~ ^[0-9a-f]{40}$ ]]`, "mode=source", "kind=commit", "::error::", "exit 1"} {
		if !strings.Contains(other, w) {
			t.Errorf("which: a bare commit SHA (and nothing else) is a source build: lacks %q:\n%s", w, other)
		}
	}

	// The release step reads the kind through env, never in place.
	if release.If != "steps.which.outputs.mode == 'release'" || release.Env["KIND"] != "${{ steps.which.outputs.kind }}" ||
		release.Env["WANT"] != "${{ steps.which.outputs.want }}" {
		t.Errorf("release step: if %q env %v", release.If, release.Env)
	}
	exact := caseArm(t, release.Run, "exact")
	if !strings.Contains(exact, `gh release view "$tag" -R "$repo"`) || !strings.Contains(exact, "::error::") || !strings.Contains(exact, "exit 1") ||
		strings.Contains(exact, "gh release list") || strings.Contains(exact, `gh release view -R`) {
		t.Errorf("a full release tag must exist, with no fallback to another release:\n%s", exact)
	}
	major := caseArm(t, release.Run, "major")
	for _, w := range []string{"gh release list -R \"$repo\" --exclude-drafts --exclude-pre-releases", "isDraft", "isPrerelease",
		`startswith("v" + env.MAJOR + ".")`, `MAJOR="${WANT#v}"`, "::error::No $WANT release yet; pin a release tag, or a branch for a development build", "exit 1"} {
		if !strings.Contains(major, w) {
			t.Errorf("a major tag: lacks %q:\n%s", w, major)
		}
	}
	latest := caseArm(t, release.Run, "latest")
	if !strings.Contains(latest, `gh release view -R "$repo" --json tagName`) || !strings.Contains(latest, "::error::") || !strings.Contains(latest, "exit 1") {
		t.Errorf("no ref: the latest release, or a clear error:\n%s", latest)
	}
	if !strings.Contains(release.Run, `*) echo "::error::Unknown release selection`) {
		t.Error("release: an unknown kind must fail")
	}

	// A branch is cloned; a commit (which git clone --branch cannot take) is fetched alone.
	if fetch.If != "steps.which.outputs.mode == 'source'" || fetch.Env["KIND"] != "${{ steps.which.outputs.kind }}" {
		t.Errorf("fetch step: if %q env %v", fetch.If, fetch.Env)
	}
	if b := caseArm(t, fetch.Run, "branch"); !strings.Contains(b, `git clone --quiet --depth 1 --branch "$WANT"`) {
		t.Errorf("branch build:\n%s", b)
	}
	commit := caseArm(t, fetch.Run, "commit")
	for _, w := range []string{`[[ "$WANT" =~ ^[0-9a-f]{40}$ ]]`, `git init --quiet "$src"`, `fetch --quiet --depth 1 origin "$WANT"`, "checkout --quiet --detach FETCH_HEAD"} {
		if !strings.Contains(commit, w) {
			t.Errorf("commit build lacks %q:\n%s", w, commit)
		}
	}
	for _, l := range strings.Split(commit, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "git clone") {
			t.Errorf("commit build uses git clone: %s", l)
		}
	}
}
