// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package rules

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Category is a named group shared by pre-merge checks and runtime signals.
type Category struct {
	ID       string `yaml:"id" json:"id"`
	Name     string `yaml:"name" json:"name"`
	Tagline  string `yaml:"tagline,omitempty" json:"tagline,omitempty"`
	Agentic  bool   `yaml:"agentic,omitempty" json:"agentic,omitempty"`
	Prevents string `yaml:"prevents,omitempty" json:"prevents,omitempty"`
	Scope    string `yaml:"scope,omitempty" json:"scope,omitempty"`
	Notes    string `yaml:"notes,omitempty" json:"notes,omitempty"`
	// Investigates (runtime categories) lists the pre-merge categories whose
	// checks can explain a signal of this category; the runtime
	// investigation ranks their findings higher as its cause.
	Investigates []string `yaml:"investigates,omitempty" json:"investigates,omitempty"`
}

// Set is a loaded rules matrix: categories plus checks keyed by ID.
type Set struct {
	Categories map[string]Category
	Checks     map[string]*Check
}

// NewSet returns an empty set.
func NewSet() *Set { return &Set{Categories: map[string]Category{}, Checks: map[string]*Check{}} }

// Sorted returns checks ordered by ID.
func (s *Set) Sorted() []*Check {
	out := make([]*Check, 0, len(s.Checks))
	for _, c := range s.Checks {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// file is the superset of every supported YAML layout:
//   - catalogue files (rules/v1/*.yaml): top-level kind + defaults, entries under
//     signals / checks / codes with compact fields;
//   - full check files: entries under checks, each with its own kind and detect.
type file struct {
	SchemaVersion int            `yaml:"schema_version"`
	Kind          Kind           `yaml:"kind"`
	Defaults      fileDefaults   `yaml:"defaults"`
	Categories    []Category     `yaml:"categories"`
	Families      []Category     `yaml:"families"`
	Checks        []rawEntry     `yaml:"checks"`
	Signals       []rawEntry     `yaml:"signals"`
	Codes         []errorCodeRow `yaml:"codes"`
}

type fileDefaults struct {
	Tier      Tier     `yaml:"tier"`
	Status    Status   `yaml:"status"`
	Languages []string `yaml:"languages"`
}

// rawEntry accepts both the compact catalogue fields and the full check format.
type rawEntry struct {
	Check    `yaml:",inline"`
	Means    string   `yaml:"means"`
	Standing bool     `yaml:"standing"`
	Langs    []string `yaml:"languages"`
}

type errorCodeRow struct {
	ID       string   `yaml:"id"`
	Family   string   `yaml:"family"`
	Code     string   `yaml:"code"`
	PreMerge string   `yaml:"pre_merge"`
	Runtime  string   `yaml:"runtime"`
	Fix      string   `yaml:"fix"`
	Impact   string   `yaml:"impact"`
	Related  []string `yaml:"related"`
	// Investigates narrows the family's list for this code's runtime signal.
	Investigates []string `yaml:"investigates"`
	// Status lets a row say it is deferred (outside v1: another database,
	// broker or protocol); unset rows take the file's default.
	Status Status `yaml:"status"`
}

// Suffixes used when an error-code row expands into two checks.
const (
	ErrorCodePreMergeSuffix = ".pre-merge"
	ErrorCodeRuntimeSuffix  = ".runtime"
)

// LanguageVariantSuffixes name the language-specific variants of a catalogue
// check. Most checks describe one risk that is detectable the same way in
// every language, so one id carries every language in scope.languages. Where
// the detection genuinely differs — JavaScript takes named settings in an
// options object, and cannot catch by type — the variant ships as
// "<catalogue id><suffix>" and keeps the category, risk and pairings of the
// row it varies.
var LanguageVariantSuffixes = []string{".js", ".go", ".rs"}

// VariantBase returns the catalogue id a language variant varies, and whether
// the id is such a variant.
func VariantBase(id string) (string, bool) {
	for _, suffix := range LanguageVariantSuffixes {
		if base, ok := strings.CutSuffix(id, suffix); ok {
			return base, true
		}
	}
	return "", false
}

// LoadPaths loads every *.yaml / *.yml file under the given files or directories.
// Shallower files are applied first, then deeper ones, each level in lexical
// order. An entry whose ID already exists is merged over the earlier one, so
// implementation files (rules/v1/pre-merge/<language>/<id>/check.yaml and rules/v1/runtime/<id>/check.yaml) add detection
// to catalogue entries (rules/v1/*.yaml) without editing the catalogue.
func LoadPaths(paths ...string) (*Set, error) {
	var files []string
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			files = append(files, p)
			continue
		}
		err = filepath.WalkDir(p, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && (d.Name() == "tests" || d.Name() == "testdata") {
				return filepath.SkipDir
			}
			if !d.IsDir() && (strings.HasSuffix(path, ".yaml") || strings.HasSuffix(path, ".yml")) {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.SliceStable(files, func(i, j int) bool {
		di, dj := strings.Count(filepath.ToSlash(files[i]), "/"), strings.Count(filepath.ToSlash(files[j]), "/")
		if di != dj {
			return di < dj
		}
		return files[i] < files[j]
	})
	set := NewSet()
	for _, f := range files {
		if err := set.loadFile(f); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
	}
	return set, nil
}

// LoadSources loads rule YAML held in memory (name -> contents), the way LoadPaths loads a
// folder: shallower names first, then deeper ones, each level in lexical order, and
// tests/ and testdata/ folders skipped. It touches no file, which is how Pro rules
// are loaded: they are decrypted in memory and must never be written to disk.
func LoadSources(files map[string][]byte) (*Set, error) {
	var names []string
	for name := range files {
		n := "/" + filepath.ToSlash(name) + "/"
		if strings.Contains(n, "/tests/") || strings.Contains(n, "/testdata/") {
			continue
		}
		if strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml") {
			names = append(names, name)
		}
	}
	sort.SliceStable(names, func(i, j int) bool {
		di, dj := strings.Count(filepath.ToSlash(names[i]), "/"), strings.Count(filepath.ToSlash(names[j]), "/")
		if di != dj {
			return di < dj
		}
		return names[i] < names[j]
	})
	set := NewSet()
	for _, name := range names {
		if err := set.loadBytes(name, files[name]); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	return set, nil
}

func (s *Set) loadFile(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return s.loadBytes(path, b)
}

func (s *Set) loadBytes(path string, b []byte) error {
	var f file
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	if err := dec.Decode(&f); err != nil {
		return err
	}
	for _, c := range append(f.Categories, f.Families...) {
		if c.ID != "" {
			s.Categories[c.ID] = c
		}
	}
	add := func(c *Check) error {
		c.Source = path
		if prev, ok := s.Checks[c.ID]; ok {
			if prev.Source == path {
				return fmt.Errorf("duplicate check id %q", c.ID)
			}
			if err := s.mayOverlay(prev, c, path); err != nil {
				return err
			}
			srcs := append(prev.Sources, path)
			merge(prev, c)
			prev.Sources = srcs
			return nil
		}
		c.Sources = []string{path}
		s.Checks[c.ID] = c
		return nil
	}
	for _, e := range append(f.Checks, f.Signals...) {
		c := e.Check
		if c.Kind == "" {
			c.Kind = f.Kind
			if len(f.Signals) > 0 && len(f.Checks) == 0 {
				c.Kind = KindRuntime
			}
		}
		if c.Kind == KindErrorCode {
			return fmt.Errorf("check %q: kind error-code is only valid as a catalogue row", c.ID)
		}
		if c.Prevents == "" && e.Means != "" {
			c.Prevents = e.Means
		}
		if len(c.Scope.Languages) == 0 {
			c.Scope.Languages = firstNonEmpty(e.Langs, f.Defaults.Languages)
		}
		applyDefaults(&c, f.Defaults)
		if c.Kind == KindRuntime {
			c.Scope.Languages = nil // runtime signals are language-agnostic
		}
		if err := add(&c); err != nil {
			return err
		}
	}
	for _, r := range f.Codes {
		pm := &Check{
			ID: r.ID + ErrorCodePreMergeSuffix, Category: r.Family, Kind: KindPreMerge,
			Name: r.Code + ": missing handling", Risk: r.PreMerge, Prevents: r.Impact,
			Remediation: Remediation{Summary: r.Fix},
			PairsWith:   append([]string{r.ID + ErrorCodeRuntimeSuffix}, r.Related...),
			Scope:       Scope{Languages: f.Defaults.Languages},
		}
		rt := &Check{
			ID: r.ID + ErrorCodeRuntimeSuffix, Category: r.Family, Kind: KindRuntime,
			Name: r.Code + ": seen in production", Risk: r.Runtime, Prevents: r.Impact,
			Remediation: Remediation{Summary: r.Fix}, Investigates: r.Investigates,
		}
		for _, c := range []*Check{pm, rt} {
			c.Status = r.Status
			applyDefaults(c, f.Defaults)
			if err := add(c); err != nil {
				return err
			}
		}
	}
	return nil
}

func applyDefaults(c *Check, d fileDefaults) {
	if c.Tier == "" {
		c.Tier = d.Tier
	}
	if c.Tier == "" {
		c.Tier = TierUnassigned
	}
	if c.Status == "" {
		c.Status = d.Status
	}
	if c.Status == "" {
		c.Status = StatusCandidate
	}
	if c.Version == 0 {
		c.Version = 1
	}
}

// statusRank orders statuses from least to most in use.
var statusRank = map[Status]int{StatusRetired: 0, StatusCandidate: 1, StatusShadow: 2, StatusActive: 3, StatusTrusted: 4}

// mayOverlay decides whether src, from file path, may be applied over dst,
// a check with the same id loaded from an earlier file (review R2). Only
// the check's own file (<id>/check.yaml) or one marked overrides: true may
// set its detection, fix, weight, inputs, pairings or kind, or raise its
// status. Other files (the catalogue, retired lists, another rule's folder)
// may change descriptions and notes, or lower its status. Rules from
// different sources (shipped, Pro, your own) are never merged this way:
// see Overrides.
func (s *Set) mayOverlay(dst, src *Check, path string) error {
	if src.Overrides || filepath.Base(filepath.Dir(filepath.FromSlash(path))) == src.ID {
		return nil
	}
	var changed []string
	if src.Detect != nil {
		changed = append(changed, "detection")
	}
	if src.Remediation.Fix != nil || (src.Remediation.Template != "" && src.Remediation.Template != dst.Remediation.Template) {
		changed = append(changed, "fix")
	}
	if src.Weight != 0 && src.Weight != dst.Weight {
		changed = append(changed, "weight")
	}
	if len(src.Inputs) > 0 {
		changed = append(changed, "inputs")
	}
	if len(src.PairsWith) > 0 && strings.Join(src.PairsWith, ",") != strings.Join(dst.PairsWith, ",") {
		changed = append(changed, "pairs_with")
	}
	if src.Kind != "" && src.Kind != dst.Kind {
		changed = append(changed, "kind")
	}
	if src.ProOnly && !dst.ProOnly {
		changed = append(changed, "pro_only")
	}
	if src.Status != "" && statusRank[src.Status] > statusRank[dst.Status] {
		changed = append(changed, "status "+string(dst.Status)+" → "+string(src.Status))
	}
	if len(changed) > 0 {
		return fmt.Errorf("%s may not change %s of check %q (defined in %s): only the check's own folder (%s/check.yaml) may, or add overrides: true",
			path, strings.Join(changed, ", "), src.ID, dst.Source, src.ID)
	}
	return nil
}

// merge overlays non-zero fields of src onto dst.
func merge(dst, src *Check) {
	if src.Name != "" {
		dst.Name = src.Name
	}
	if src.Category != "" {
		dst.Category = src.Category
	}
	if src.Kind != "" {
		dst.Kind = src.Kind
	}
	if src.Version != 0 {
		dst.Version = src.Version
	}
	if src.Tier != "" && src.Tier != TierUnassigned {
		dst.Tier = src.Tier
	}
	if src.Status != "" {
		dst.Status = src.Status
	}
	if src.ProOnly {
		dst.ProOnly = true
	}
	if len(src.Investigates) > 0 {
		dst.Investigates = src.Investigates
	}
	if src.Fallback {
		dst.Fallback = true
	}
	if src.Contributor != "" {
		dst.Contributor = src.Contributor
	}
	if len(src.PairsWith) > 0 {
		dst.PairsWith = src.PairsWith
	}
	if len(src.Scope.Languages) > 0 {
		dst.Scope.Languages = src.Scope.Languages
	}
	if len(src.Scope.Frameworks) > 0 {
		dst.Scope.Frameworks = src.Scope.Frameworks
	}
	if src.Detect != nil {
		dst.Detect = src.Detect
	}
	if src.Risk != "" {
		dst.Risk = src.Risk
	}
	if src.Prevents != "" {
		dst.Prevents = src.Prevents
	}
	if src.Remediation.Summary != "" {
		dst.Remediation.Summary = src.Remediation.Summary
	}
	if src.Remediation.Template != "" {
		dst.Remediation.Template = src.Remediation.Template
	}
	if src.Remediation.Fix != nil {
		dst.Remediation.Fix = src.Remediation.Fix
	}
	if src.Remediation.BehaviorNote != "" {
		dst.Remediation.BehaviorNote = src.Remediation.BehaviorNote
	}
	if src.Weight != 0 {
		dst.Weight = src.Weight
	}
	if len(src.Inputs) > 0 {
		dst.Inputs = src.Inputs
	}
	if src.Notes != "" {
		dst.Notes = src.Notes
	}
	dst.Source = src.Source
}

func firstNonEmpty(a, b []string) []string {
	if len(a) > 0 {
		return a
	}
	return b
}
