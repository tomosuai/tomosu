// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

type workflowDoc struct {
	Name string `yaml:"name"`
	On   struct {
		PullRequest      *struct{}                   `yaml:"pull_request"`
		Push             struct{ Branches []string } `yaml:"push"`
		WorkflowDispatch struct {
			Inputs map[string]struct {
				Description string `yaml:"description"`
				Type        string `yaml:"type"`
				Default     string `yaml:"default"`
			} `yaml:"inputs"`
		} `yaml:"workflow_dispatch"`
	} `yaml:"on"`
	Permissions map[string]string `yaml:"permissions"`
	Jobs        map[string]struct {
		Uses string         `yaml:"uses"`
		With map[string]any `yaml:"with"`
	} `yaml:"jobs"`
}

func parseWorkflow(t *testing.T, s string) workflowDoc {
	t.Helper()
	var raw map[string]any
	if err := yaml.Unmarshal([]byte(s), &raw); err != nil {
		t.Fatalf("the workflow is not YAML: %v\n%s", err, s)
	}
	for _, k := range []string{"name", "on", "permissions", "jobs"} {
		if _, ok := raw[k]; !ok {
			t.Fatalf("the workflow has no %q key (keys: %v)", k, raw)
		}
	}
	on := raw["on"].(map[string]any)
	if _, ok := on["pull_request"]; !ok {
		t.Fatalf("no pull_request trigger: %v", on)
	}
	var d workflowDoc
	if err := yaml.Unmarshal([]byte(s), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestWorkflowYAML(t *testing.T) {
	for _, branch := range []string{"main", "release/1.0", "1.0", "yes", "on", `we"ird #branch: x`, "null", "c++", "!x", `a\b`} {
		d := parseWorkflow(t, WorkflowYAML(branch, "v0"))
		if d.Name != brand.DisplayName {
			t.Errorf("name: %q", d.Name)
		}
		if !reflect.DeepEqual(d.On.Push.Branches, []string{branchFilter(branch)}) {
			t.Errorf("branch %q read back as %v", branch, d.On.Push.Branches)
		}
		inputs := d.On.WorkflowDispatch.Inputs
		if len(inputs) != 4 || inputs["command"].Default != "rescan" || inputs["pr"].Default != "" {
			t.Errorf("inputs: %+v", inputs)
		}
		for _, k := range []string{"command", "pr", "finding", "requested_by"} {
			if in, ok := inputs[k]; !ok {
				t.Errorf("no input %q", k)
			} else if in.Type != "string" {
				t.Errorf("input %q has type %q, want string", k, in.Type)
			}
		}
		if !reflect.DeepEqual(d.Permissions, map[string]string{"contents": "read", "id-token": "write"}) {
			t.Errorf("permissions: %v", d.Permissions)
		}
		job, ok := d.Jobs[brand.ProductName]
		if len(d.Jobs) != 1 || !ok {
			t.Fatalf("jobs: %+v", d.Jobs)
		}
		if job.Uses != brand.Org+"/"+brand.Repo+"/.github/workflows/app.yml@v0" {
			t.Errorf("uses: %q", job.Uses)
		}
		if job.With["publish-badge"] != false {
			t.Errorf("the badge must be off until the owner turns it on: %v", job.With)
		}
	}
	if !strings.Contains(WorkflowYAML("main", ""), "app.yml@"+DefaultWorkflowRef+"\n") {
		t.Error("an empty ref is not the default")
	}
}

// A default branch with glob characters in its name is escaped, so the push
// filter matches that branch only (GitHub: special characters "can be
// escaped with \").
func TestBranchFilterEscapesGlobs(t *testing.T) {
	for name, want := range map[string]string{
		"main":           "main",
		"release/1.0":    "release/1.0",
		"release+1":      `release\+1`,
		"c++":            `c\+\+`,
		"!important":     `\!important`,
		"v[1]":           `v\[1\]`,
		"a*b?c":          `a\*b\?c`,
		`back\slash`:     `back\\slash`,
		"feature/x-y_z.": "feature/x-y_z.",
	} {
		if got := branchFilter(name); got != want {
			t.Errorf("branchFilter(%q) = %q, want %q", name, got, want)
		}
	}
	d := parseWorkflow(t, WorkflowYAML("release+1", "v0"))
	if !reflect.DeepEqual(d.On.Push.Branches, []string{`release\+1`}) {
		t.Errorf("push branches %q", d.On.Push.Branches)
	}
}

func TestValidRef(t *testing.T) {
	for _, ok := range []string{"v0", "v1.2.3", "main", "release/v1", "0123456789abcdef0123456789abcdef01234567"} {
		if !validRef(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "v0 # x", "v0\nrun: evil", "-v0", "a..b", "@v0", "v0:", "${{ x }}", "/v0"} {
		if validRef(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
