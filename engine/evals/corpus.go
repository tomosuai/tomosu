// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package evals

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/tomosuai/tomosu/engine/premerge"
	"github.com/tomosuai/tomosu/engine/rules"
)

// The corpus layer: every rule, judged as active, runs on pinned open-source
// repositories. It reports findings per thousand lines of the rule's
// languages, keeps a snapshot of counts per rule and repository so any change
// shows exactly what it adds or removes, and computes precision from hand
// labels: each finding labelled "real" or "false" with a reason.

// LabelSample is how many findings per rule must be labelled.
const LabelSample = 5

// MinPrecision is the share of a rule's labelled findings that must be real.
const MinPrecision = 0.8

// CorpusRepo is one repository of the corpus.
type CorpusRepo struct {
	Name      string   `yaml:"name"`
	URL       string   `yaml:"url"`
	Commit    string   `yaml:"commit"`
	Languages []string `yaml:"languages"`
}

// CorpusManifest is bench/evals/corpus.yaml.
type CorpusManifest struct {
	Repos []CorpusRepo `yaml:"repos"`
}

// Label is a person's verdict on one corpus finding.
type Label struct {
	Rule    string `yaml:"rule" json:"rule"`
	Repo    string `yaml:"repo" json:"repo"`
	File    string `yaml:"file" json:"file"`
	Line    int    `yaml:"line" json:"line"`
	Verdict string `yaml:"verdict" json:"verdict"` // real | false
	Why     string `yaml:"why" json:"why"`
}

func (l Label) key() string { return fmt.Sprintf("%s|%s|%s|%d", l.Rule, l.Repo, l.File, l.Line) }

// CorpusFinding is one finding on the corpus.
type CorpusFinding struct {
	Rule string `json:"rule"`
	Repo string `json:"repo"`
	File string `json:"file"`
	Line int    `json:"line"`
	Code string `json:"code"`
}

func (f CorpusFinding) key() string {
	return fmt.Sprintf("%s|%s|%s|%d", f.Rule, f.Repo, f.File, f.Line)
}

// RuleNoise is one rule's result on the corpus.
type RuleNoise struct {
	Rule     string         `json:"rule"`
	Findings int            `json:"findings"`
	ByRepo   map[string]int `json:"by_repo"`
	PerKLOC  float64        `json:"per_kloc"`
	Labelled int            `json:"labelled"`
	Real     int            `json:"real"`
	// Unlabelled are the sample findings still waiting for a verdict.
	Unlabelled []CorpusFinding `json:"unlabelled,omitempty"`
}

// Precision is the share of labelled findings that are real (1 when none
// are labelled).
func (n RuleNoise) Precision() float64 {
	if n.Labelled == 0 {
		return 1
	}
	return float64(n.Real) / float64(n.Labelled)
}

// CorpusReport is the corpus layer's result.
type CorpusReport struct {
	Repos    int             `json:"repos"`
	KLOC     map[string]int  `json:"kloc_by_language"`
	Rules    []RuleNoise     `json:"rules"`
	Findings []CorpusFinding `json:"-"`
	// Drift lists rule/repository counts that differ from the snapshot.
	Drift []string `json:"drift,omitempty"`
	// Missing lists corpus repositories not fetched yet.
	Missing []string `json:"missing,omitempty"`
	// Perf is this run's speed and memory; SlowerThan lists the measures more
	// than PerfTolerance worse than the stored baseline.
	Perf       Perf     `json:"performance"`
	SlowerThan []string `json:"slower_than_baseline,omitempty"`
}

// Imprecise lists rules whose labelled precision is under MinPrecision.
func (r *CorpusReport) Imprecise() []RuleNoise {
	var out []RuleNoise
	for _, n := range r.Rules {
		if n.Labelled > 0 && n.Precision() < MinPrecision {
			out = append(out, n)
		}
	}
	return out
}

// NeedLabels lists rules with sample findings not yet labelled.
func (r *CorpusReport) NeedLabels() []RuleNoise {
	var out []RuleNoise
	for _, n := range r.Rules {
		if len(n.Unlabelled) > 0 {
			out = append(out, n)
		}
	}
	return out
}

// Failed reports whether the corpus gates failed: counts drifted from the
// snapshot, a rule is under the precision bar, or sample findings are not
// labelled.
func (r *CorpusReport) Failed() bool {
	return len(r.Drift) > 0 || len(r.Imprecise()) > 0 || len(r.NeedLabels()) > 0 || len(r.SlowerThan) > 0
}

// CorpusOptions configure RunCorpus.
type CorpusOptions struct {
	// Manifest is corpus.yaml; Cache holds the fetched repositories.
	Manifest, Cache string
	// Snapshot is the counts file; Labels the verdicts file.
	Snapshot, Labels string
	// Update rewrites the snapshot instead of comparing with it.
	Update bool
	// Perf is the performance baseline file ("" skips the performance check).
	Perf string
}

// RunCorpus runs every implemented pre-merge rule, as active, on the corpus.
func RunCorpus(ctx context.Context, ev *rules.Evaluator, set *rules.Set, o CorpusOptions) (*CorpusReport, error) {
	var m CorpusManifest
	b, err := os.ReadFile(o.Manifest)
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", o.Manifest, err)
	}
	var checks []*rules.Check
	for _, c := range set.Sorted() {
		if c.Kind != rules.KindPreMerge || !c.Implemented() || c.Status == rules.StatusRetired || c.Status == rules.StatusDeferred {
			continue
		}
		p := *c
		p.Status = rules.StatusActive
		checks = append(checks, &p)
	}
	rep := &CorpusReport{KLOC: map[string]int{}}
	lines := map[string]int{}
	byRule := map[string]*RuleNoise{}
	for _, c := range checks {
		byRule[c.ID] = &RuleNoise{Rule: c.ID, ByRepo: map[string]int{}}
	}
	for _, r := range m.Repos {
		root := filepath.Join(o.Cache, r.Name)
		if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
			rep.Missing = append(rep.Missing, r.Name)
			continue
		}
		rep.Repos++
		runtime.GC()
		heap := watchHeap()
		t0 := time.Now()
		idx, err := premerge.IndexRepo(ctx, root, premerge.IndexOptions{Repo: r.Name, Commit: r.Commit, SkipTests: true})
		if err != nil {
			heap.Stop()
			return nil, fmt.Errorf("%s: %w", r.Name, err)
		}
		rep.Perf.IndexSeconds += time.Since(t0).Seconds()
		for _, f := range idx.Files {
			lines[f.Language] += f.Lines
		}
		t1 := time.Now()
		res, err := premerge.Evaluate(ctx, ev, checks, idx, premerge.Options{NoFixes: true})
		rep.Perf.EvalSeconds += time.Since(t1).Seconds()
		if peak := heap.Stop(); peak > rep.Perf.PeakHeapMB {
			rep.Perf.PeakHeapMB = float64(int(peak + 0.5))
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.Name, err)
		}
		src := map[string][]byte{}
		for _, fd := range res.Findings {
			n := byRule[fd.CheckID]
			if n == nil {
				continue
			}
			n.Findings++
			n.ByRepo[r.Name]++
			if _, ok := src[fd.Location.File]; !ok {
				src[fd.Location.File], _ = os.ReadFile(filepath.Join(root, filepath.FromSlash(fd.Location.File)))
			}
			rep.Findings = append(rep.Findings, CorpusFinding{Rule: fd.CheckID, Repo: r.Name, File: fd.Location.File,
				Line: fd.Location.StartLine, Code: lineAt(src[fd.Location.File], fd.Location.StartLine)})
		}
	}
	total := 0
	for l, n := range lines {
		rep.KLOC[l] = (n + 500) / 1000
		total += n
	}
	rep.Perf.KLOC = (total + 500) / 1000
	sort.Slice(rep.Findings, func(i, j int) bool { return rep.Findings[i].key() < rep.Findings[j].key() })

	labels, err := readLabels(o.Labels)
	if err != nil {
		return nil, err
	}
	sample := map[string]int{}
	for _, f := range rep.Findings {
		n := byRule[f.Rule]
		if l, ok := labels[f.key()]; ok {
			n.Labelled++
			if l.Verdict == "real" {
				n.Real++
			}
			continue
		}
		if sample[f.Rule] < LabelSample-n.Labelled {
			n.Unlabelled = append(n.Unlabelled, f)
			sample[f.Rule]++
		}
	}
	for _, c := range checks {
		n := byRule[c.ID]
		// A rule's noise is counted against the lines of its own languages.
		kloc := 0.0
		for _, l := range scopeLangs(c) {
			kloc += float64(lines[l]) / 1000
		}
		if kloc > 0 {
			n.PerKLOC = float64(n.Findings) / kloc
		}
		// Unlabelled findings beyond the sample do not block: a rule needs
		// LabelSample verdicts, not one per finding.
		if n.Labelled >= LabelSample || n.Labelled >= n.Findings {
			n.Unlabelled = nil
		}
		rep.Rules = append(rep.Rules, *n)
	}
	sort.Slice(rep.Rules, func(i, j int) bool { return rep.Rules[i].Rule < rep.Rules[j].Rule })

	if len(rep.Missing) > 0 {
		return rep, nil // a partial corpus is not compared with the snapshot
	}
	counts := map[string]map[string]int{}
	for _, n := range rep.Rules {
		if n.Findings > 0 {
			counts[n.Rule] = n.ByRepo
		}
	}
	if o.Perf != "" {
		cal, err := calibrate()
		if err != nil {
			return nil, err
		}
		rep.Perf.finish(cal)
	}
	if o.Update {
		if o.Perf != "" {
			if err := writeJSON(o.Perf, rep.Perf); err != nil {
				return nil, err
			}
		}
		return rep, writeJSON(o.Snapshot, counts)
	}
	if o.Perf != "" {
		old, err := readPerf(o.Perf)
		if err != nil {
			return nil, err
		}
		if old != nil {
			rep.SlowerThan = rep.Perf.regressions(*old)
		}
	}
	var old map[string]map[string]int
	if b, err := os.ReadFile(o.Snapshot); err == nil {
		if err := json.Unmarshal(b, &old); err != nil {
			return nil, fmt.Errorf("%s: %w", o.Snapshot, err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	rep.Drift = drift(old, counts)
	return rep, nil
}

func scopeLangs(c *rules.Check) []string {
	if len(c.Scope.Languages) > 0 {
		return c.Scope.Languages
	}
	return rules.CoverageLanguages
}

func drift(old, now map[string]map[string]int) []string {
	keys := map[string]bool{}
	for r, by := range old {
		for repo := range by {
			keys[r+"\x00"+repo] = true
		}
	}
	for r, by := range now {
		for repo := range by {
			keys[r+"\x00"+repo] = true
		}
	}
	var out []string
	for k := range keys {
		p := strings.SplitN(k, "\x00", 2)
		a, b := old[p[0]][p[1]], now[p[0]][p[1]]
		if a != b {
			out = append(out, fmt.Sprintf("%s on %s: %d → %d", p[0], p[1], a, b))
		}
	}
	sort.Strings(out)
	return out
}

func readLabels(path string) (map[string]Label, error) {
	out := map[string]Label{}
	if path == "" {
		return out, nil
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	var doc struct {
		Labels []Label `yaml:"labels"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, l := range doc.Labels {
		if l.Verdict != "real" && l.Verdict != "false" {
			return nil, fmt.Errorf("%s: %s: verdict must be real or false, not %q", path, l.key(), l.Verdict)
		}
		if strings.TrimSpace(l.Why) == "" {
			return nil, fmt.Errorf("%s: %s: say why", path, l.key())
		}
		out[l.key()] = l
	}
	return out, nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}
