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
