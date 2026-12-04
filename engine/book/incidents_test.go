// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package book_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/premerge"
	"github.com/tomosuai/tomosu/engine/rules"
)

// incident is one labelled production incident (bench/incidents).
type incident struct {
	Name   string `yaml:"name"`
	Family string `yaml:"family"`
	App    string `yaml:"app"`
	Signal struct {
		Check      string `yaml:"check"`
		Handler    string `yaml:"handler"`
		Dependency string `yaml:"dependency"`
	} `yaml:"signal"`
	Expect yaml.Node `yaml:"expect"`
	Reject []string  `yaml:"reject"`
}

type expectation struct {
	None     bool
	Checks   []string `yaml:"checks"`
	Function string   `yaml:"function"`
}

func (i incident) expected(t *testing.T) expectation {
	if i.Expect.Kind == yaml.ScalarNode && i.Expect.Value == "none" {
		return expectation{None: true}
	}
	var e expectation
	if err := i.Expect.Decode(&e); err != nil {
		t.Fatalf("%s: expect: %v", i.Name, err)
	}
	return e
}

type rulesSet struct{ s *rules.Set }

func (r rulesSet) Current() ([]*rules.Check, string) { return r.s.Sorted(), "test" }
func (r rulesSet) Categories() []rules.Category {
	var out []rules.Category
	for _, c := range r.s.Categories {
		out = append(out, c)
	}
	return out
}

// The runtime investigation names the right cause for labelled production
// incidents, with the real rules: at least 80% right in every family. A
// cause is right when the expected rule in the expected function takes the
// signal and no rejected rule does; "none" is right when no rule takes it.
func TestLabelledIncidents(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "bench", "incidents", "incidents.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Incidents []incident }
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	set, err := rules.LoadPaths(filepath.Join(root, "rules"))
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	type score struct{ right, total int }
	by := map[string]*score{}
	var report []string
	for _, in := range doc.Incidents {
		ok, got := runIncident(t, root, in, set, ev)
		s := by[in.Family]
		if s == nil {
			s = &score{}
			by[in.Family] = s
		}
		s.total++
		mark := "MISS"
		if ok {
			s.right++
			mark = "ok  "
		}
		report = append(report, fmt.Sprintf("%s %-9s %-55s -> %s", mark, in.Family, in.Name, got))
	}
	for _, l := range report {
		t.Log(l)
	}
	var fams []string
	for f := range by {
		fams = append(fams, f)
	}
	sort.Strings(fams)
	right, total := 0, 0
	for _, f := range fams {
		s := by[f]
		right, total = right+s.right, total+s.total
		p := float64(s.right) / float64(s.total)
		t.Logf("%-9s %d of %d right (%.0f%%)", f, s.right, s.total, p*100)
		if p < 0.8 {
			t.Errorf("cause precision for %s is %.0f%%, below 80%%", f, p*100)
		}
	}
	t.Logf("all       %d of %d right", right, total)
}

func runIncident(t *testing.T, root string, in incident, set *rules.Set, ev *rules.Evaluator) (bool, string) {
	t.Helper()
	exp := in.expected(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	os.MkdirAll(src, 0o755)
	code, err := os.ReadFile(filepath.Join(root, "bench", "incidents", "apps", in.App))
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(src, "app.py"), code, 0o644)
	idx, err := premerge.IndexRepo(context.Background(), src, premerge.IndexOptions{Repo: "acme/app", Commit: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(idx)
	os.MkdirAll(filepath.Join(dir, "idx"), 0o755)
	os.WriteFile(filepath.Join(dir, "idx", "app.json"), b, 0o644)
	cs := codestore.Open(filepath.Join(dir, "idx"), nil)
	if err := cs.Reload(); err != nil {
		t.Fatal(err)
	}
	st, err := graph.Open(filepath.Join(dir, "g.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	line := handlerLine(idx, in.Signal.Handler)
	if line == 0 {
		t.Fatalf("%s: no function %s in %s", in.Name, in.Signal.Handler, in.App)
	}
	c := set.Checks[in.Signal.Check]
	if c == nil {
		t.Fatalf("%s: no signal %s", in.Name, in.Signal.Check)
	}
	rt := finding.Finding{ID: "r-1", CheckID: c.ID, Category: c.Category, Origin: finding.OriginRuntime, Weight: c.Weight,
		Location: finding.Location{Repo: "acme/app", Commit: "c1", File: "app.py", StartLine: line, EndLine: line, Symbol: in.Signal.Handler},
		Evidence: []finding.Evidence{{SignalID: c.ID, Subject: in.Signal.Handler, Dependency: in.Signal.Dependency, Service: "test / app",
			Confidence: 0.9, LinkMethod: "http-route", Status: "active"}},
		Investigation: &finding.Investigation{Clues: []finding.Clue{{Kind: finding.ClueLinked, Repo: "acme/app", Commit: "c1", File: "app.py",
			Line: line, Symbol: in.Signal.Handler, Weight: 0.9, Detail: "where " + in.Signal.Handler + " is handled"}}}}
	bk := book.New(book.Config{Code: cs, Rules: rulesSet{set}, Eval: ev, Store: st,
		Runtime: func(status string) ([]finding.Finding, error) {
			if status == "active" {
				return []finding.Finding{rt}, nil
			}
			return nil, nil
		}, Now: func() time.Time { return time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC) }})
	items, err := bk.List(context.Background(), book.Filter{View: "open"})
	if err != nil {
		t.Fatal(err)
	}
	var takers []string
	for _, it := range items {
		if it.Origin == finding.OriginRuntime {
			continue
		}
		if carries(it.Finding, c.ID) {
			takers = append(takers, it.CheckID+"@"+it.Location.Symbol)
		}
	}
	sort.Strings(takers)
	got := "none"
	if len(takers) > 0 {
		got = strings.Join(takers, ", ")
	}
	for _, tk := range takers {
		for _, r := range in.Reject {
			if strings.HasPrefix(tk, r+"@") {
				return false, got
			}
		}
	}
	if exp.None {
		return len(takers) == 0, got
	}
	for _, tk := range takers {
		for _, want := range exp.Checks {
			if tk == want+"@"+exp.Function {
				return true, got
			}
		}
	}
	return false, got
}

func carries(f finding.Finding, signal string) bool {
	for _, e := range f.Evidence {
		if e.SignalID == signal {
			return true
		}
	}
	if f.Investigation != nil {
		for _, s := range f.Investigation.Signals {
			if s == signal {
				return true
			}
		}
	}
	return false
}

func handlerLine(idx *indexer.Index, name string) int {
	for _, f := range idx.Files {
		for _, s := range f.Sites {
			if s.Kind == indexer.SiteFunction && s.Symbol == name {
				return s.Line
			}
		}
	}
	return 0
}
