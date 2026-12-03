// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// Every prefixed variable the engine reads must be in .env.example (as a
// setting or in the directly-read sections), so users can find it there.
func TestEveryEnvVariableIsInTheEnvExample(t *testing.T) {
	documented := map[string]bool{}
	for _, v := range config.EnvVariables() {
		documented[v] = true
	}
	for _, v := range config.DirectEnvVariables() {
		documented[v] = true
	}
	// Named in the example's header and footer, not as entries of their own.
	for _, n := range []string{"ENV_FILE", "MODELS_PROVIDER", "MODELS_MODEL", "MODELS_BASE_URL", "MODELS_API_KEY", "SCAN_FORMAT", "RUN_INDEX_SOURCE"} {
		documented[brand.Env(n)] = true
	}
	use := regexp.MustCompile(`brand\.Env\("([A-Z0-9_]+)"\)`)
	root := filepath.Join("..", "..")
	missing := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "testdata" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range use.FindAllStringSubmatch(string(b), -1) {
			if v := brand.Env(m[1]); !documented[v] {
				missing[v] = p
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for v, p := range missing {
		t.Errorf("%s (read in %s) is not in .env.example: add it to config.directSections or make it a setting", v, p)
	}
	ex := config.EnvExample()
	for _, v := range config.DirectEnvVariables() {
		if !strings.Contains(ex, "# "+v+"=") {
			t.Errorf("%s is listed but not written to the example", v)
		}
	}
}
