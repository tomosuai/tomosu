// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package apprun

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/pri"
)

// BaselineVersion is the baseline file's format version.
const BaselineVersion = 1

// Baseline is the default branch's findings at one commit, written by a
// push run and restored (from the runner's cache, in the repository's own
// GitHub account) by pull request runs, so a pull request whose merge base
// is that commit needs no second scan. It stays in the runner and the
// repository's cache: it is never sent anywhere.
type Baseline struct {
	Version       int    `json:"version"`
	Repository    string `json:"repository"`
	Commit        string `json:"commit"`
	EngineVersion string `json:"engine_version"`
	RulesVersion  string `json:"rules_version"`
	// IndexRepo is the repository name the finding ids were made with (the
	// checkout's origin): another name gives other ids.
	IndexRepo string  `json:"index_repo"`
	ScannedAt string  `json:"scanned_at"`
	Findings  []Known `json:"findings"`
	// PRI is the commit's nameless PRI facts, the base side of "PRI if
	// merged". Nil when the scan had nothing to score.
	PRI *pri.TargetPayload `json:"pri,omitempty"`
}

// Known is one finding of a baseline.
type Known struct {
	ID       string `json:"id"`
	Check    string `json:"check"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
}

// KnownOf lists findings for a baseline; name gives a check's name.
func KnownOf(fs []finding.Finding, name func(checkID string) string) []Known {
	out := make([]Known, 0, len(fs))
	for _, f := range fs {
		out = append(out, Known{ID: f.ID, Check: f.CheckID, File: f.Location.File, Line: f.Location.StartLine,
			Severity: firstNonEmpty(f.Severity, finding.SeverityOf(f)), Title: firstNonEmpty(f.Title, name(f.CheckID), f.CheckID)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Matches says whether the baseline can stand in for a scan of commit with
// this engine, these rules and this repository name.
func (b *Baseline) Matches(commit, engineVersion, rulesVersion, indexRepo string) bool {
	return b != nil && b.Version == BaselineVersion && commit != "" && b.Commit == commit &&
		b.EngineVersion == engineVersion && b.RulesVersion == rulesVersion && b.IndexRepo == indexRepo
}

// ReadBaseline reads a baseline file; a missing file is (nil, nil).
func ReadBaseline(path string) (*Baseline, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var b Baseline
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, fmt.Errorf("the baseline %s is not understood: %w", path, err)
	}
	if b.Version != BaselineVersion {
		return nil, fmt.Errorf("the baseline %s has format version %d, not %d", path, b.Version, BaselineVersion)
	}
	return &b, nil
}

// Write writes the baseline atomically, creating its folder.
func (b *Baseline) Write(path string) error {
	b.Version = BaselineVersion
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".baseline-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Compare splits a pull request's findings against its base: new are in the
// head and not the base, fixed are in the base and not the head. Finding ids
// do not depend on line numbers, so a finding that only moved is neither.
func Compare(base []Known, head []finding.Finding) (added []finding.Finding, fixed []Known) {
	inBase := make(map[string]bool, len(base))
	for _, k := range base {
		inBase[k.ID] = true
	}
	inHead := make(map[string]bool, len(head))
	for _, f := range head {
		inHead[f.ID] = true
		if !inBase[f.ID] {
			added = append(added, f)
		}
	}
	for _, k := range base {
		if !inHead[k.ID] {
			fixed = append(fixed, k)
		}
	}
	return added, fixed
}

// Protected says whether a fix may never touch path: anything under
// .github/workflows (a workflow change would change what runs with the
// repository's rights), whatever its case or spelling.
func Protected(path string) bool {
	p := strings.ToLower(filepath.ToSlash(filepath.Clean(filepath.FromSlash(path))))
	p = strings.TrimPrefix(p, "./")
	return p == ".github/workflows" || strings.HasPrefix(p, ".github/workflows/")
}
